package mcp

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	lib "github.com/katbyte/prawn/lib/explore"
)

// TestSignin walks a client through signing in, as Claude Code or Claude Desktop does, with a stand-in for GitHub, then uses the token.
func TestSignin(t *testing.T) {
	t.Parallel()
	srv := testServer(t, []lib.PR{{Number: 7, Title: "a PR", Author: "someone", State: "open", URL: "https://github.com/owner/repo/pull/7"}})

	var h http.Handler
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { h.ServeHTTP(w, r) }))
	defer ts.Close()
	si := newSignin(ts.URL, "members", []string{"KT"}, "github-app", "github-secret", []byte(strings.Repeat("k", 32)))
	si.who = func(_ context.Context, code string) (string, error) {
		switch code {
		case "kt":
			return "kt", nil
		case "stranger":
			return "stranger", nil
		}
		return "", errors.New("github does not know that code")
	}
	h = handler(srv, si)

	jar, _ := cookiejar.New(nil)
	browser := &http.Client{Jar: jar, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

	// refused, the client is told where to find out how to sign in
	refused := do(t, browser, http.MethodGet, ts.URL+"/mcp", nil)
	if refused.status != http.StatusUnauthorized || !strings.Contains(refused.header.Get("WWW-Authenticate"), "/.well-known/oauth-protected-resource") {
		t.Fatalf("an unsigned request got %d %q", refused.status, refused.header.Get("WWW-Authenticate"))
	}
	var meta map[string]any
	decode(t, do(t, browser, http.MethodGet, ts.URL+"/.well-known/oauth-authorization-server", nil), &meta)
	if meta["registration_endpoint"] != ts.URL+"/oauth/register" {
		t.Fatalf("metadata = %v", meta)
	}

	var reg map[string]any
	decode(t, do(t, browser, http.MethodPost, ts.URL+"/oauth/register", strings.NewReader(`{"client_name":"Claude Code","redirect_uris":["http://localhost:4567/callback"]}`)), &reg)
	clientID := str(t, reg, "client_id")
	if a := do(t, browser, http.MethodPost, ts.URL+"/oauth/register", strings.NewReader(`{"redirect_uris":["http://evil.example.com/cb"]}`)); a.status != http.StatusBadRequest {
		t.Errorf("a plain-http redirect to another machine registered: %d", a.status)
	}

	signIn := func(githubCode string) (answer, string) {
		verifier := randomString() + randomString()
		sum := sha256.Sum256([]byte(verifier))
		q := url.Values{"response_type": {"code"}, "client_id": {clientID}, "redirect_uri": {"http://localhost:4567/callback"}, "state": {"st"}, "code_challenge": {base64.RawURLEncoding.EncodeToString(sum[:])}, "code_challenge_method": {"S256"}}
		page := do(t, browser, http.MethodGet, ts.URL+"/oauth/authorize?"+q.Encode(), nil)
		if !strings.Contains(page.body, "Allow Claude Code to use prawn as you?") {
			t.Fatalf("the allow page = %d %s", page.status, page.body)
		}

		form := url.Values{"pending": {field(t, page.body, "pending")}, "csrf": {field(t, page.body, "csrf")}, "allow": {"yes"}}
		toGitHub := do(t, browser, http.MethodPost, ts.URL+"/oauth/authorize", strings.NewReader(form.Encode()))
		loc, err := url.Parse(toGitHub.header.Get("Location"))
		if err != nil || toGitHub.status != http.StatusFound || loc.Host != "github.com" || loc.Query().Get("client_id") != "github-app" {
			t.Fatalf("allowing went to %d %s", toGitHub.status, loc)
		}
		return do(t, browser, http.MethodGet, ts.URL+"/oauth/callback?"+url.Values{"code": {githubCode}, "state": {loc.Query().Get("state")}}.Encode(), nil), verifier
	}

	// someone outside the group gets a page saying so, and the client nothing
	if a, _ := signIn("stranger"); a.status != http.StatusForbidden {
		t.Errorf("a stranger's sign-in got %d", a.status)
	}

	back, verifier := signIn("kt")
	loc, err := url.Parse(back.header.Get("Location"))
	if err != nil || back.status != http.StatusFound || loc.Host != "localhost:4567" || loc.Query().Get("state") != "st" || loc.Query().Get("code") == "" {
		t.Fatalf("signing in sent the client %d %s", back.status, loc)
	}

	trade := url.Values{"grant_type": {"authorization_code"}, "code": {loc.Query().Get("code")}, "client_id": {clientID}, "redirect_uri": {"http://localhost:4567/callback"}, "code_verifier": {verifier}}
	if a := do(t, browser, http.MethodPost, ts.URL+"/oauth/token", strings.NewReader(url.Values{"grant_type": {"authorization_code"}, "code": {loc.Query().Get("code")}, "code_verifier": {"not-it"}}.Encode())); a.status != http.StatusBadRequest {
		t.Errorf("the wrong code_verifier got %d", a.status)
	}
	var tok map[string]any
	decode(t, do(t, browser, http.MethodPost, ts.URL+"/oauth/token", strings.NewReader(trade.Encode())), &tok)
	access := str(t, tok, "access_token")
	if a := do(t, browser, http.MethodPost, ts.URL+"/oauth/token", strings.NewReader(trade.Encode())); a.status != http.StatusBadRequest {
		t.Errorf("a code traded twice got %d", a.status)
	}
	var again map[string]any
	decode(t, do(t, browser, http.MethodPost, ts.URL+"/oauth/token", strings.NewReader(url.Values{"grant_type": {"refresh_token"}, "refresh_token": {str(t, tok, "refresh_token")}}.Encode())), &again)
	if again["access_token"] == nil {
		t.Errorf("refreshing = %v", again)
	}

	// the token gets the client in, and a tool answers
	signed := &http.Client{Transport: bearer{token: access}}
	sess, err := sdk.NewClient(&sdk.Implementation{Name: "test", Version: "0"}, nil).Connect(t.Context(), &sdk.StreamableClientTransport{Endpoint: ts.URL + "/mcp", HTTPClient: signed}, nil)
	if err != nil {
		t.Fatalf("connecting with the token: %v", err)
	}
	defer func() { _ = sess.Close() }()
	res, err := sess.CallTool(t.Context(), &sdk.CallToolParams{Name: "pr_get", Arguments: map[string]any{"number": 7}})
	if err != nil || res.IsError {
		t.Fatalf("pr_get: %v %v", err, res)
	}
	if text, ok := res.Content[0].(*sdk.TextContent); !ok || !strings.Contains(text.Text, `"title":"a PR"`) {
		t.Errorf("pr_get = %v", res.Content[0])
	}
}

// a page from somewhere else cannot post the allow form for someone
func TestSigninAllowNeedsThePage(t *testing.T) {
	t.Parallel()
	si := newSignin("https://prawn.example.com", "members", []string{"kt"}, "id", "secret", []byte(strings.Repeat("k", 32)))
	p, err := si.seal.seal("pending", pending{Redirect: "http://localhost:1/cb", Challenge: "x"}, pendingTTL)
	if err != nil {
		t.Fatal(err)
	}

	w := httptest.NewRecorder()
	r := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/oauth/authorize", strings.NewReader(url.Values{"pending": {p}, "csrf": {"guess"}, "allow": {"yes"}}.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	si.authorize(w, r)
	if w.Code != http.StatusForbidden {
		t.Errorf("an allow without the page's cookie got %d", w.Code)
	}
}

func TestSealer(t *testing.T) {
	t.Parallel()
	s := sealer{key: []byte(strings.Repeat("k", 32))}
	tok, _ := s.seal("access", grant{Login: "kt"}, time.Hour)

	var g grant
	if err := s.open("access", tok, &g); err != nil || g.Login != "kt" {
		t.Errorf("opening an access token: %v %v", err, g)
	}
	if err := s.open("refresh", tok, &g); err == nil {
		t.Error("an access token opened as a refresh token")
	}
	if err := (sealer{key: []byte(strings.Repeat("x", 32))}).open("access", tok, &g); err == nil {
		t.Error("a token opened with another secret")
	}
	old, _ := s.seal("access", grant{Login: "kt"}, -time.Second)
	if err := s.open("access", old, &g); err == nil {
		t.Error("an expired token opened")
	}
}

type bearer struct{ token string }

func (b bearer) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+b.token)
	return http.DefaultTransport.RoundTrip(r)
}

// answer is a response with its body read, so no test leaves one open.
type answer struct {
	status int
	header http.Header
	body   string
	url    string
}

func do(t *testing.T, c *http.Client, method, u string, body *strings.Reader) answer {
	t.Helper()
	var req *http.Request
	var err error
	if body == nil {
		req, err = http.NewRequestWithContext(t.Context(), method, u, http.NoBody)
	} else {
		req, err = http.NewRequestWithContext(t.Context(), method, u, body)
	}
	if err != nil {
		t.Fatal(err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		if strings.HasSuffix(u, "/register") {
			req.Header.Set("Content-Type", "application/json")
		}
	}

	resp, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return answer{status: resp.StatusCode, header: resp.Header, body: string(b), url: u}
}

func decode(t *testing.T, a answer, v any) {
	t.Helper()
	if err := json.Unmarshal([]byte(a.body), v); err != nil {
		t.Fatalf("%s: %v in %s", a.url, err, a.body)
	}
}

func field(t *testing.T, html, name string) string {
	t.Helper()
	m := regexp.MustCompile(`name="` + name + `" value="([^"]*)"`).FindStringSubmatch(html)
	if m == nil {
		t.Fatalf("no %s field in the page", name)
	}
	return m[1]
}

// str is a string from a json answer, failing the test when it is not one.
func str(t *testing.T, m map[string]any, key string) string {
	t.Helper()
	v, ok := m[key].(string)
	if !ok || v == "" {
		t.Fatalf("no %s in %v", key, m)
	}
	return v
}
