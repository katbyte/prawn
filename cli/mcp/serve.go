package mcp

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"os/signal"
	"strings"
	"syscall"

	"github.com/modelcontextprotocol/go-sdk/auth"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/modelcontextprotocol/go-sdk/oauthex"

	"github.com/katbyte/go-kt/cout"
	"github.com/katbyte/go-kt/httpd"
	"github.com/katbyte/prawn/cli"
)

// minSecret is the shortest PRAWN_MCP_SECRET prawn accepts: it is all that stands between a forged token and the data.
const minSecret = 32

// httpSettings checks what serving over HTTP needs before anything listens, and says what is missing in the env's own words.
func httpSettings(f *cli.FlagData) (*url.URL, []string, error) {
	m := f.Cmd.MCP
	var missing []string
	for _, s := range []struct{ v, env string }{{m.URL, "PRAWN_MCP_URL"}, {m.ClientID, "PRAWN_MCP_GITHUB_CLIENT_ID"}, {m.ClientSecret, "PRAWN_MCP_GITHUB_CLIENT_SECRET"}, {m.Secret, "PRAWN_MCP_SECRET"}} {
		if s.v == "" {
			missing = append(missing, s.env)
		}
	}
	if len(missing) > 0 {
		return nil, nil, fmt.Errorf("serving over HTTP needs %s: see prawn mcp --help", strings.Join(missing, ", "))
	}
	if len(m.Secret) < minSecret {
		return nil, nil, fmt.Errorf("PRAWN_MCP_SECRET is %d characters: use at least %d, from openssl rand -hex 32", len(m.Secret), minSecret)
	}

	base, err := url.Parse(strings.TrimRight(m.URL, "/"))
	if err != nil || base.Host == "" || (base.Scheme != "https" && base.Hostname() != "localhost" && base.Hostname() != "127.0.0.1") {
		return nil, nil, fmt.Errorf("PRAWN_MCP_URL %q is not an https address (plain http is for localhost only)", m.URL)
	}

	maintainers := cli.LoadGroups().Maintainers()
	if len(maintainers) == 0 {
		return nil, nil, fmt.Errorf("prawn mcp over HTTP lets in the %s group, and it is empty: set PRAWN_GROUP_%s", cli.MaintainersGroup(), strings.ToUpper(cli.MaintainersGroup()))
	}
	return base, maintainers, nil
}

// serveHTTP serves MCP at /mcp to people signed in with GitHub, until the context ends or the process is told to stop.
func serveHTTP(ctx context.Context, srv *sdk.Server, f *cli.FlagData, base *url.URL, maintainers []string) error {
	si := newSignin(base.String(), cli.MaintainersGroup(), maintainers, f.Cmd.MCP.ClientID, f.Cmd.MCP.ClientSecret, []byte(f.Cmd.MCP.Secret))

	ctx, stop := signal.NotifyContext(ctx, syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	ln, err := httpd.Listen(ctx, listenAddr(f.Cmd.MCP.Listen))
	if err != nil {
		return err
	}
	cout.Printf("serving MCP at <cyan>%s/mcp</> (listening on %s) to the <yellow>%s</> group, who sign in with github\n", base, ln.Addr(), cli.MaintainersGroup())

	return httpd.Serve(ctx, ln, handler(srv, si))
}

// handler is every route: MCP at /mcp for whoever signed in, what a refused client needs to sign in, the sign-in itself, and a health check
// outside it all. It keeps no session between requests, as go-kt's own servers do: the protocol from 2026-07-28 has none, and the SDK serves that
// version only to a server that keeps none.
func handler(srv *sdk.Server, si *signin) http.Handler {
	resourceMeta := si.base + "/.well-known/oauth-protected-resource"

	mux := http.NewServeMux()
	stream := sdk.NewStreamableHTTPHandler(func(*http.Request) *sdk.Server { return srv }, &sdk.StreamableHTTPOptions{Stateless: true})
	mux.Handle("/mcp", auth.RequireBearerToken(si.verify, &auth.RequireBearerTokenOptions{ResourceMetadataURL: resourceMeta})(stream))

	// where a client refused at /mcp finds out how to sign in; the second path is the one the spec has a client try first
	meta := auth.ProtectedResourceMetadataHandler(&oauthex.ProtectedResourceMetadata{Resource: si.base + "/mcp", AuthorizationServers: []string{si.base}, BearerMethodsSupported: []string{"header"}, ResourceName: serverName})
	mux.Handle("/.well-known/oauth-protected-resource", meta)
	mux.Handle("/.well-known/oauth-protected-resource/mcp", meta)
	si.routes(mux)
	httpd.Health(mux)

	return mux
}

// listenAddr reads --listen as explore's --serve does: a bare port listens on every address.
func listenAddr(listen string) string {
	if !strings.Contains(listen, ":") {
		return ":" + listen
	}

	return listen
}
