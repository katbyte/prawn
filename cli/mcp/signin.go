package mcp

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/auth"
	"golang.org/x/oauth2"

	"github.com/katbyte/go-kt/clog"
	"github.com/katbyte/go-kt/cout"
)

// How long each thing prawn hands out lasts. A client asks for a new access token with its refresh token, so a person signs in again
// only when they have not used it for a month.
const (
	pendingTTL = 10 * time.Minute // from the client sending them to sign in to GitHub sending them back
	codeTTL    = 2 * time.Minute  // for the client to trade its code for tokens
	accessTTL  = 8 * time.Hour
	refreshTTL = 30 * 24 * time.Hour
)

// the words of the sign-in exchange this side of it uses: a code is the response type and the parameter it travels in
const (
	oauthCode    = "code"
	grantCode    = "authorization_code"
	grantRefresh = "refresh_token"
	authNone     = "none" // a client proves itself with PKCE, not a secret of its own
)

var githubEndpoint = oauth2.Endpoint{ //nolint:gosec // github's addresses, not a credential
	AuthURL: "https://github.com/login/oauth/authorize", TokenURL: "https://github.com/login/oauth/access_token",
}

// signin is how a person gets an MCP client into prawn over HTTP: the client registers itself, the person allows it on prawn's page,
// signs in to GitHub, and prawn lets them in when their login is in the maintainers group. GitHub only says who they are: its token
// is dropped once it has, and the client holds prawn's own tokens. Prawn keeps nothing but the codes already used, as everything it
// hands out is sealed: signed so it can read it back.
type signin struct {
	base    string // where clients reach prawn, with no trailing slash
	group   string // the maintainers group's name, for the messages
	allowed map[string]bool
	github  oauth2.Config
	seal    sealer
	who     func(ctx context.Context, githubCode string) (string, error) // asks github who signed in; a test stands in for github

	mu   sync.Mutex
	used map[string]time.Time // codes traded for tokens, until they expire, so none is traded twice
}

func newSignin(base, group string, maintainers []string, clientID, clientSecret string, secret []byte) *signin {
	s := &signin{
		base: strings.TrimRight(base, "/"), group: group, allowed: map[string]bool{}, seal: sealer{key: secret}, used: map[string]time.Time{},
		github: oauth2.Config{ClientID: clientID, ClientSecret: clientSecret, Endpoint: githubEndpoint, RedirectURL: strings.TrimRight(base, "/") + "/oauth/callback"},
	}
	for _, l := range maintainers {
		s.allowed[strings.ToLower(l)] = true
	}
	s.who = s.askGitHub
	return s
}

// what each sealed thing carries
type (
	client struct {
		Name      string   `json:"n,omitempty"`
		Redirects []string `json:"r"`
	}
	pending struct {
		Client    string `json:"c"`
		Redirect  string `json:"r"`
		State     string `json:"s,omitempty"`
		Challenge string `json:"x"`
	}
	code struct {
		Login     string `json:"l"`
		Client    string `json:"c"`
		Redirect  string `json:"r"`
		Challenge string `json:"x"`
		Nonce     string `json:"o"`
	}
	grant struct {
		Login  string `json:"l"`
		Client string `json:"c"`
	}
)

func (s *signin) routes(mux *http.ServeMux) {
	mux.HandleFunc("/.well-known/oauth-authorization-server", s.metadata)
	mux.HandleFunc("/oauth/register", s.register)
	mux.HandleFunc("/oauth/authorize", s.authorize)
	mux.HandleFunc("/oauth/callback", s.callback)
	mux.HandleFunc("/oauth/token", s.token)
}

// metadata tells a client where to register, send the person, and trade codes for tokens.
func (s *signin) metadata(w http.ResponseWriter, r *http.Request) {
	if cors(w, r) {
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"issuer":                                s.base,
		"authorization_endpoint":                s.base + "/oauth/authorize",
		"token_endpoint":                        s.base + "/oauth/token",
		"registration_endpoint":                 s.base + "/oauth/register",
		"response_types_supported":              []string{oauthCode},
		"grant_types_supported":                 []string{grantCode, grantRefresh},
		"code_challenge_methods_supported":      []string{"S256"},
		"token_endpoint_auth_methods_supported": []string{authNone},
	})
}

// register gives a client its id: its name and where it may be sent back to, sealed, so prawn need not keep a list of clients.
func (s *signin) register(w http.ResponseWriter, r *http.Request) {
	if cors(w, r) {
		return
	}
	if r.Method != http.MethodPost {
		oauthError(w, http.StatusMethodNotAllowed, "invalid_request", "register with a POST")
		return
	}

	var in struct {
		Name      string   `json:"client_name"`
		Redirects []string `json:"redirect_uris"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&in); err != nil {
		oauthError(w, http.StatusBadRequest, "invalid_client_metadata", "the registration is not json")
		return
	}
	if len(in.Redirects) == 0 {
		oauthError(w, http.StatusBadRequest, "invalid_redirect_uri", "a client needs at least one redirect_uri")
		return
	}
	for _, u := range in.Redirects {
		if err := redirectAllowed(u); err != nil {
			oauthError(w, http.StatusBadRequest, "invalid_redirect_uri", err.Error())
			return
		}
	}

	id, err := s.seal.seal("client", client{Name: truncate(in.Name, 80), Redirects: in.Redirects}, 0)
	if err != nil {
		oauthError(w, http.StatusInternalServerError, "server_error", err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"client_id": id, "client_id_issued_at": time.Now().Unix(), "client_name": in.Name, "redirect_uris": in.Redirects,
		"token_endpoint_auth_method": authNone, "grant_types": []string{grantCode, grantRefresh}, "response_types": []string{oauthCode},
	})
}

// redirectAllowed is where a code may be sent: https, a loopback address for a client on the person's own machine, or an app's own
// scheme. Plain http elsewhere would put the code on the wire.
func redirectAllowed(raw string) error {
	u, err := url.Parse(raw)
	switch {
	case err != nil || u.Scheme == "":
		return fmt.Errorf("%q is not a url", raw)
	case u.Fragment != "":
		return fmt.Errorf("%q has a fragment", raw)
	case u.Scheme == "https":
		return nil
	case u.Scheme == "http":
		if h := u.Hostname(); h == "localhost" || h == "127.0.0.1" || h == "::1" {
			return nil
		}
		return fmt.Errorf("%q is plain http to another machine: use https", raw)
	case u.Scheme == "javascript" || u.Scheme == "data" || u.Scheme == "file":
		return fmt.Errorf("%q cannot be sent back to", raw)
	}
	return nil
}

// authorize asks the person to allow the client, then sends them to GitHub to sign in. The page is what stops a link from someone
// else's client signing a maintainer in on its behalf, when GitHub would let them through without asking.
func (s *signin) authorize(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodPost {
		s.allow(w, r)
		return
	}

	q := r.URL.Query()
	var c client
	if err := s.seal.open("client", q.Get("client_id"), &c); err != nil {
		page(w, http.StatusBadRequest, "This sign-in link is not one prawn gave out", "The client should register with prawn again. Remove prawn from it and add it back.")
		return
	}
	redirect := q.Get("redirect_uri")
	if redirect == "" && len(c.Redirects) == 1 {
		redirect = c.Redirects[0]
	}
	if !slices.Contains(c.Redirects, redirect) {
		page(w, http.StatusBadRequest, "This sign-in link sends you somewhere its client did not register", "Nothing was signed in. Try adding prawn to the client again.")
		return
	}

	// from here a problem goes back to the client, which can show it
	switch {
	case q.Get("response_type") != oauthCode:
		backWithError(w, r, redirect, q.Get("state"), "unsupported_response_type", "prawn only gives codes")
		return
	case q.Get("code_challenge") == "" || q.Get("code_challenge_method") != "S256":
		backWithError(w, r, redirect, q.Get("state"), "invalid_request", "an S256 code_challenge is required")
		return
	}

	p, err := s.seal.seal("pending", pending{Client: q.Get("client_id"), Redirect: redirect, State: q.Get("state"), Challenge: q.Get("code_challenge")}, pendingTTL)
	if err != nil {
		page(w, http.StatusInternalServerError, "prawn could not start the sign-in", err.Error())
		return
	}
	csrf := randomString()
	// secure whenever prawn is served over https; a run on localhost is plain http, where a secure cookie would never come back
	http.SetCookie(w, &http.Cookie{Name: "prawn_allow", Value: csrf, Path: "/oauth/authorize", HttpOnly: true, Secure: strings.HasPrefix(s.base, "https"), SameSite: http.SameSiteLaxMode, MaxAge: int(pendingTTL.Seconds())}) //nolint:gosec // see above

	host := redirect
	if u, err := url.Parse(redirect); err == nil && u.Host != "" {
		host = u.Host
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("X-Frame-Options", "DENY")
	_ = allowPage.Execute(w, map[string]string{"Client": cmpOr(c.Name, "An MCP client"), "Host": host, "Group": s.group, "Pending": p, "CSRF": csrf})
}

// allow is the person saying yes (or no) on the page: on to GitHub, or back to the client refused.
func (s *signin) allow(w http.ResponseWriter, r *http.Request) {
	var p pending
	if err := s.seal.open("pending", r.FormValue("pending"), &p); err != nil {
		page(w, http.StatusBadRequest, "This sign-in has expired", "Start it again from the client.")
		return
	}
	cookie, err := r.Cookie("prawn_allow")
	if err != nil || subtle.ConstantTimeCompare([]byte(cookie.Value), []byte(r.FormValue("csrf"))) != 1 {
		page(w, http.StatusForbidden, "This page did not come from prawn", "Nothing was signed in. Start again from the client.")
		return
	}
	if r.FormValue("allow") != "yes" {
		backWithError(w, r, p.Redirect, p.State, "access_denied", "the person did not allow it")
		return
	}

	state, err := s.seal.seal("pending", p, pendingTTL)
	if err != nil {
		page(w, http.StatusInternalServerError, "prawn could not start the sign-in", err.Error())
		return
	}
	http.Redirect(w, r, s.github.AuthCodeURL(state, oauth2.SetAuthURLParam("allow_signup", "false")), http.StatusFound)
}

// callback is GitHub sending the person back: prawn asks GitHub who they are, and gives the client a code when they may come in.
func (s *signin) callback(w http.ResponseWriter, r *http.Request) {
	var p pending
	if err := s.seal.open("pending", r.FormValue("state"), &p); err != nil {
		page(w, http.StatusBadRequest, "This sign-in has expired", "Start it again from the client.")
		return
	}
	if e := r.FormValue("error"); e != "" {
		backWithError(w, r, p.Redirect, p.State, "access_denied", "github: "+cmpOr(r.FormValue("error_description"), e))
		return
	}

	login, err := s.who(r.Context(), r.FormValue(oauthCode))
	if err != nil {
		clog.Log.Warnf("sign-in: asking github who signed in: %v", err)
		page(w, http.StatusBadGateway, "GitHub did not say who you are", "Try again in a moment. If it keeps happening, the prawn server's log says why.")
		return
	}
	if !s.allowed[strings.ToLower(login)] {
		clog.Log.Warnf("sign-in: refused %s, who is not in the %s group", login, s.group)
		page(w, http.StatusForbidden, "Signed in as "+login+", who is not let in", "prawn lets in the "+s.group+" group only. Ask whoever runs it to add you.")
		return
	}

	c, err := s.seal.seal("code", code{Login: login, Client: p.Client, Redirect: p.Redirect, Challenge: p.Challenge, Nonce: randomString()}, codeTTL)
	if err != nil {
		page(w, http.StatusInternalServerError, "prawn could not finish the sign-in", err.Error())
		return
	}
	cout.Printf("signed in: <yellow>%s</>\n", login)
	back(w, r, p.Redirect, url.Values{oauthCode: {c}, "state": {p.State}, "iss": {s.base}})
}

// askGitHub trades GitHub's code for a token and asks GitHub whose it is. The token goes no further.
func (s *signin) askGitHub(ctx context.Context, githubCode string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()

	tok, err := s.github.Exchange(ctx, githubCode)
	if err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://api.github.com/user", http.NoBody)
	if err != nil {
		return "", err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	tok.SetAuthHeader(req)

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("github answered %s", resp.Status)
	}

	var u struct {
		Login string `json:"login"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&u); err != nil || u.Login == "" {
		return "", errors.New("github's answer named nobody")
	}
	return u.Login, nil
}

// token trades a code, or a refresh token, for an access token.
func (s *signin) token(w http.ResponseWriter, r *http.Request) {
	if cors(w, r) {
		return
	}
	if r.Method != http.MethodPost {
		oauthError(w, http.StatusMethodNotAllowed, "invalid_request", "ask for a token with a POST")
		return
	}

	var g grant
	switch r.FormValue("grant_type") {
	case grantCode:
		var c code
		if err := s.seal.open("code", r.FormValue(oauthCode), &c); err != nil {
			oauthError(w, http.StatusBadRequest, "invalid_grant", "the code is not one prawn gave, or it has expired")
			return
		}
		switch {
		case r.FormValue("client_id") != "" && r.FormValue("client_id") != c.Client:
			oauthError(w, http.StatusBadRequest, "invalid_grant", "the code was given to another client")
			return
		case r.FormValue("redirect_uri") != "" && r.FormValue("redirect_uri") != c.Redirect:
			oauthError(w, http.StatusBadRequest, "invalid_grant", "the redirect_uri is not the one the code was sent to")
			return
		case !challengeMet(c.Challenge, r.FormValue("code_verifier")):
			oauthError(w, http.StatusBadRequest, "invalid_grant", "the code_verifier does not match the code_challenge")
			return
		case !s.firstUse(c.Nonce):
			oauthError(w, http.StatusBadRequest, "invalid_grant", "the code has been used already")
			return
		}
		g = grant{Login: c.Login, Client: c.Client}

	case grantRefresh:
		if err := s.seal.open("refresh", r.FormValue(grantRefresh), &g); err != nil {
			oauthError(w, http.StatusBadRequest, "invalid_grant", "the refresh token is not one prawn gave, or it has expired: sign in again")
			return
		}
		// someone taken out of the group since gets no new token
		if !s.allowed[strings.ToLower(g.Login)] {
			oauthError(w, http.StatusBadRequest, "invalid_grant", g.Login+" is no longer let in")
			return
		}

	default:
		oauthError(w, http.StatusBadRequest, "unsupported_grant_type", "prawn gives tokens for an authorization_code or a refresh_token")
		return
	}

	access, err := s.seal.seal("access", g, accessTTL)
	if err != nil {
		oauthError(w, http.StatusInternalServerError, "server_error", err.Error())
		return
	}
	refresh, err := s.seal.seal("refresh", g, refreshTTL)
	if err != nil {
		oauthError(w, http.StatusInternalServerError, "server_error", err.Error())
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, map[string]any{"access_token": access, "token_type": "Bearer", "expires_in": int(accessTTL.Seconds()), "refresh_token": refresh})
}

// verify is the check on every MCP request: an access token prawn gave, unexpired, to someone still let in.
func (s *signin) verify(_ context.Context, token string, _ *http.Request) (*auth.TokenInfo, error) {
	var g grant
	exp, err := s.seal.openExp("access", token, &g)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", auth.ErrInvalidToken, err)
	}
	if !s.allowed[strings.ToLower(g.Login)] {
		return nil, fmt.Errorf("%w: %s is no longer let in", auth.ErrInvalidToken, g.Login)
	}
	return &auth.TokenInfo{UserID: g.Login, Expiration: exp}, nil
}

// firstUse marks a code used, and says whether it was the first time; codes past their expiry are forgotten, as they fail anyway.
func (s *signin) firstUse(nonce string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	for n, exp := range s.used {
		if now.After(exp) {
			delete(s.used, n)
		}
	}
	if _, seen := s.used[nonce]; seen {
		return false
	}
	s.used[nonce] = now.Add(codeTTL)
	return true
}

// challengeMet is PKCE: the client that asked for the code is the one trading it, as only it knows the verifier.
func challengeMet(challenge, verifier string) bool {
	if verifier == "" {
		return false
	}
	sum := sha256.Sum256([]byte(verifier))
	return subtle.ConstantTimeCompare([]byte(base64.RawURLEncoding.EncodeToString(sum[:])), []byte(challenge)) == 1
}

// sealer signs what prawn hands out so it can read it back unchanged: the value and its expiry, then a signature over both and what
// kind of thing it is, so a token for one use is never taken for another.
type sealer struct{ key []byte }

type sealed struct {
	V   json.RawMessage `json:"v"`
	Exp int64           `json:"e,omitempty"`
}

func (s sealer) seal(kind string, v any, ttl time.Duration) (string, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return "", err
	}
	in := sealed{V: raw}
	if ttl != 0 { // none for 0: a client's registration lasts
		in.Exp = time.Now().Add(ttl).Unix()
	}
	body, err := json.Marshal(in)
	if err != nil {
		return "", err
	}
	payload := base64.RawURLEncoding.EncodeToString(body)
	return payload + "." + s.sign(kind, payload), nil
}

func (s sealer) open(kind, token string, v any) error {
	_, err := s.openExp(kind, token, v)
	return err
}

func (s sealer) openExp(kind, token string, v any) (time.Time, error) {
	payload, sig, ok := strings.Cut(token, ".")
	if !ok || !hmac.Equal([]byte(sig), []byte(s.sign(kind, payload))) {
		return time.Time{}, errors.New("not signed by prawn")
	}
	body, err := base64.RawURLEncoding.DecodeString(payload)
	if err != nil {
		return time.Time{}, err
	}
	var in sealed
	if err := json.Unmarshal(body, &in); err != nil {
		return time.Time{}, err
	}
	var exp time.Time
	if in.Exp > 0 {
		if exp = time.Unix(in.Exp, 0); time.Now().After(exp) {
			return time.Time{}, errors.New("expired")
		}
	}
	return exp, json.Unmarshal(in.V, v)
}

func (s sealer) sign(kind, payload string) string {
	m := hmac.New(sha256.New, s.key)
	m.Write([]byte(kind + "." + payload))
	return base64.RawURLEncoding.EncodeToString(m.Sum(nil))
}

func randomString() string {
	b := make([]byte, 24)
	_, _ = rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

// back sends the person to the client's redirect with these values.
func back(w http.ResponseWriter, r *http.Request, redirect string, values url.Values) {
	u, err := url.Parse(redirect)
	if err != nil {
		page(w, http.StatusBadRequest, "The client's address is not a url", redirect)
		return
	}
	q := u.Query()
	for k, vs := range values {
		if len(vs) > 0 && vs[0] != "" {
			q.Set(k, vs[0])
		}
	}
	u.RawQuery = q.Encode()
	http.Redirect(w, r, u.String(), http.StatusFound) //nolint:gosec // only ever an address the client registered, checked before it gets here
}

func backWithError(w http.ResponseWriter, r *http.Request, redirect, state, code, desc string) {
	back(w, r, redirect, url.Values{"error": {code}, "error_description": {desc}, "state": {state}})
}

func oauthError(w http.ResponseWriter, status int, code, desc string) {
	writeJSON(w, status, map[string]string{"error": code, "error_description": desc})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// cors lets a client running in a browser read the sign-in endpoints, and answers its preflight; true when that was all it asked.
func cors(w http.ResponseWriter, r *http.Request) bool {
	w.Header().Set("Access-Control-Allow-Origin", "*")
	w.Header().Set("Access-Control-Allow-Methods", "GET, POST, OPTIONS")
	w.Header().Set("Access-Control-Allow-Headers", "Content-Type, Authorization, Mcp-Protocol-Version")
	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusNoContent)
		return true
	}
	return false
}

func truncate(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n])
	}
	return s
}

func cmpOr(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// page is a short message for the person in their browser.
func page(w http.ResponseWriter, status int, title, body string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	_ = messagePage.Execute(w, map[string]string{"Title": title, "Body": body})
}

const pageStyle = `<meta name="viewport" content="width=device-width, initial-scale=1"><style>
:root { --page: #f6f6f4; --surface: #fff; --ink: #1b1b1a; --muted: #6b6b66; --border: #d9d9d4; --accent: #2563eb; }
@media (prefers-color-scheme: dark) { :root { --page: #0d0d0c; --surface: #171716; --ink: #ecece8; --muted: #9a9a94; --border: #2c2c2a; --accent: #6b9bff; } }
body { background: var(--page); color: var(--ink); font: 15px/1.5 system-ui, sans-serif; margin: 0; padding: 12vh 16px; }
main { max-width: 440px; margin: 0 auto; background: var(--surface); border: 1px solid var(--border); border-radius: 10px; padding: 22px 24px; }
h1 { font-size: 18px; margin: 0 0 8px; } p { margin: 8px 0; color: var(--muted); } b { color: var(--ink); }
.row { display: flex; gap: 10px; margin-top: 18px; } button { font: inherit; padding: 7px 16px; border-radius: 6px; border: 1px solid var(--border); background: var(--surface); color: var(--ink); cursor: pointer; }
button.on { background: var(--accent); border-color: var(--accent); color: #fff; }
</style>`

var messagePage = template.Must(template.New("message").Parse(`<!doctype html><html lang="en"><head><meta charset="utf-8"><title>prawn</title>` + pageStyle + `</head>
<body><main><h1>{{.Title}}</h1><p>{{.Body}}</p></main></body></html>`))

var allowPage = template.Must(template.New("allow").Parse(`<!doctype html><html lang="en"><head><meta charset="utf-8"><title>prawn · allow {{.Client}}</title>` + pageStyle + `</head>
<body><main><h1>Allow {{.Client}} to use prawn as you?</h1>
<p>It will be able to search the pull requests, read the close checks, and record verdicts on them in prawn. It cannot change anything on GitHub through prawn.</p>
<p>You sign in with GitHub next; prawn lets in the <b>{{.Group}}</b> group only. Afterwards you go back to <b>{{.Host}}</b>.</p>
<form method="post" action="/oauth/authorize"><input type="hidden" name="pending" value="{{.Pending}}"><input type="hidden" name="csrf" value="{{.CSRF}}">
<div class="row"><button class="on" name="allow" value="yes">Allow</button><button name="allow" value="no">Cancel</button></div></form>
</main></body></html>`))
