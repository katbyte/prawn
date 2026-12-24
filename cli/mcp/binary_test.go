package mcp

import (
	"bufio"
	"context"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/katbyte/go-kt/mcp/acctest"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/katbyte/prawn/lib/db"
)

// built is prawn built once for the tests that run it as a client would, with an empty database beside it.
func built(t *testing.T) (bin, dbPath string) {
	t.Helper()

	if testing.Short() {
		t.Skip("builds prawn")
	}

	dir := t.TempDir()
	bin = filepath.Join(dir, "prawn")
	if out, err := exec.CommandContext(t.Context(), "go", "build", "-o", bin, "../..").CombinedOutput(); err != nil { //nolint:gosec // into the test's own directory
		t.Fatalf("building prawn: %v\n%s", err, out)
	}

	dbPath = filepath.Join(dir, "prs.db")
	d, err := db.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	_ = d.Close()

	return bin, dbPath
}

// prawnCmd is prawn mcp with nothing from the person running the tests: no settings file, no PRAWN_ variables.
func prawnCmd(ctx context.Context, bin, dbPath string, env []string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, bin, append([]string{"mcp", "--db", dbPath, "--since", "2026-01-01", "--repo", "owner/repo"}, args...)...) //nolint:gosec // the prawn the test just built
	cmd.Dir = filepath.Dir(dbPath)
	cmd.Env = append([]string{"HOME=" + filepath.Dir(dbPath), "PATH=" + os.Getenv("PATH")}, env...)

	return cmd
}

func TestTheBinaryOverStdio(t *testing.T) {
	t.Parallel()

	bin, dbPath := built(t)
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()

	session, err := sdk.NewClient(&sdk.Implementation{Name: "test", Version: "0"}, nil).Connect(ctx, &sdk.CommandTransport{Command: prawnCmd(ctx, bin, dbPath, nil)}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = session.Close() }()
	s := acctest.Over(ctx, session)

	info := s.Call(t, "server_info", nil)
	if info["repo"] != "owner/repo" || !acctest.IsBool(info["writes"], false) || acctest.NumOr0(acctest.Object(t, info["prs"], "prs")["total"]) != 0 {
		t.Errorf("server_info = %v", info)
	}
	if tools := s.ToolNames(t); slices.Contains(tools, "verdict_record") || len(tools) != len(register(t, Options{})) {
		t.Errorf("with no settings the binary loads %v", tools)
	}
	if got := found(t, s.Call(t, "audit_data", nil)); !slices.Contains(got, "never_synced:0") {
		t.Errorf("audit_data on a database never synced found %v", got)
	}
	if msg := s.CallErr(t, "pr_get", map[string]any{"number": 1}); !strings.Contains(msg, "pr_list") {
		t.Errorf("pr_get of a PR prawn lacks said %q", msg)
	}
}

func TestTheBinaryOverHTTP(t *testing.T) {
	t.Parallel()

	bin, dbPath := built(t)
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()

	env := []string{"PRAWN_MCP_URL=http://localhost:1", "PRAWN_MCP_GITHUB_CLIENT_ID=app", "PRAWN_MCP_GITHUB_CLIENT_SECRET=app-secret", "PRAWN_MCP_SECRET=" + strings.Repeat("s", 40), "PRAWN_GROUP_MEMBERS=kt"}
	cmd := prawnCmd(ctx, bin, dbPath, env, "--listen", "127.0.0.1:0")
	stderr, err := cmd.StderrPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cmd.Process.Kill(); _ = cmd.Wait() }()

	// where it listens is in what it says on starting
	listening := regexp.MustCompile(`listening on (\S+)\)`)
	var addr string
	lines := bufio.NewScanner(stderr)
	for addr == "" && lines.Scan() {
		if m := listening.FindStringSubmatch(lines.Text()); m != nil {
			addr = m[1]
		}
	}
	if addr == "" {
		t.Fatal("prawn mcp --listen never said where it listens")
	}
	go func() { _, _ = io.Copy(io.Discard, stderr) }()

	get := func(path string) (status int, header http.Header, body string) {
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+addr+path, http.NoBody)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = res.Body.Close() }()
		raw, _ := io.ReadAll(res.Body)

		return res.StatusCode, res.Header, string(raw)
	}

	if status, _, body := get("/healthz"); status != http.StatusOK || body != "ok\n" {
		t.Errorf("/healthz = %d %q", status, body)
	}
	if status, header, _ := get("/mcp"); status != http.StatusUnauthorized || !strings.Contains(header.Get("WWW-Authenticate"), "oauth-protected-resource") {
		t.Errorf("/mcp with no token = %d %q", status, header.Get("WWW-Authenticate"))
	}
}
