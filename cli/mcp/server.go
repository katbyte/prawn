package mcp

import (
	"cmp"
	"context"
	"fmt"
	"strings"
	"time"

	mcpregistry "github.com/katbyte/go-kt/mcp/registry"
	"github.com/katbyte/go-kt/mcp/server"
	"github.com/katbyte/go-kt/version"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

// serverName is what prawn calls itself to a client, and serverTitle what a person is shown, where --ask's question starts with it.
const (
	serverName  = "prawn"
	serverTitle = "prawn: PR queue"
)

// newServer is the MCP server with the tools the options pick, telling a client what go-kt says of every server and then prawn's own words for the
// tools it loaded. Its tools never change while it runs, which building their schemas on first call needs.
func newServer(st *store, repo string, opts Options) (*sdk.Server, []string, error) {
	listed, err := Describe(opts)
	if err != nil {
		return nil, nil, err
	}
	names := make([]string, 0, len(listed))
	for _, t := range listed {
		names = append(names, t.Name)
	}

	srv := sdk.NewServer(&sdk.Implementation{Name: serverName, Title: serverTitle, Version: version.Version}, &sdk.ServerOptions{Instructions: server.Instructions(instructions(repo, names)...), Capabilities: server.FixedTools()})
	registered, err := RegisterAll(srv, st, opts)
	if err != nil {
		return nil, nil, err
	}

	return srv, registered, nil
}

// caller is who a call comes from: the GitHub login signed in over HTTP, or whoever runs prawn on stdio.
func (r *registry) caller(req *sdk.CallToolRequest) string {
	if req != nil && req.Extra != nil && req.Extra.TokenInfo != nil && req.Extra.TokenInfo.UserID != "" {
		return req.Extra.TokenInfo.UserID
	}

	return cmp.Or(r.opts.As, "local")
}

// staleSync is how long since the last sync before server_info and audit_data say the answers are going out of date.
const staleSync = 24 * time.Hour

type prCounts struct {
	Open   int `json:"open"`
	Merged int `json:"merged"`
	Closed int `json:"closed"`
	Total  int `json:"total"  jsonschema:"every PR held: open at any point since the period's start"`
}

type serverInfoOut struct {
	Version     string   `json:"prawn_version"              jsonschema:"the build of prawn answering, e.g. v0.9.1+4@g8909c7c: the tag, the commits since it, and the commit"`
	Repo        string   `json:"repo"                       jsonschema:"the repository whose pull requests prawn holds"`
	Since       string   `json:"since"                      jsonschema:"the period's start, yyyy-mm-dd: prawn holds every PR open at any point since"`
	Synced      string   `json:"synced,omitempty"           jsonschema:"when the database last synced with GitHub, UTC; absent when it never has"`
	SyncedHours *float64 `json:"synced_hours_ago,omitempty" jsonschema:"how many hours ago that was"`
	PRs         prCounts `json:"prs"                        jsonschema:"how many PRs prawn holds, by state"`
	Checks      string   `json:"checks"                     jsonschema:"the close checks: done, running (ask again in a minute or two), or failed"`
	ChecksNote  string   `json:"checks_note,omitempty"      jsonschema:"what the checks could not do, such as the deprecated check with no provider checkout"`
	Caller      string   `json:"caller"                     jsonschema:"who is asking: the GitHub login signed in over HTTP, or whoever runs prawn on stdio"`
	Writes      bool     `json:"writes"                     jsonschema:"whether the verdict tools that write to prawn's database are loaded"`
	Asks        bool     `json:"asks"                       jsonschema:"whether each write waits for the person's yes first"`
	Tools       []string `json:"tools"                      jsonschema:"the tools this session has"`
	Note        string   `json:"note,omitempty"             jsonschema:"what to know before going further, when there is something"`
}

func registerServerTools(r *registry) {
	add(r, mcpregistry.Read, &sdk.Tool{
		Name:        "server_info",
		Description: "Say what prawn holds and how fresh it is: the repository and period, when it last synced with GitHub, how many PRs by state, whether the close checks have run, who is asking, and which tools are loaded. Also names prawn's own build. Start here.",
	}, func(ctx context.Context, req *sdk.CallToolRequest, _ any) (*sdk.CallToolResult, serverInfoOut, error) {
		snap, err := r.store.get(ctx)
		if err != nil {
			return nil, serverInfoOut{}, err
		}

		out := serverInfoOut{Version: version.Version, Repo: snap.data.Repo, Since: snap.data.Since, Caller: r.caller(req), Writes: r.opts.EnableWrite, Asks: r.opts.Ask, Tools: r.loaded}
		for i := range snap.data.PRs {
			switch snap.data.PRs[i].State {
			case stateOpen:
				out.PRs.Open++
			case "merged":
				out.PRs.Merged++
			default:
				out.PRs.Closed++
			}
		}
		out.PRs.Total = len(snap.data.PRs)

		out.Checks, out.ChecksNote = checksState(snap)
		if snap.data.Synced > 0 {
			ago := time.Since(time.Unix(snap.data.Synced, 0))
			hours := float64(ago.Round(6*time.Minute)) / float64(time.Hour)
			out.Synced, out.SyncedHours = when(snap.data.Synced), &hours
			if ago > staleSync {
				out.Note = fmt.Sprintf("the database last synced %.0f hours ago, so the answers are that old: prawn fetch, or the explore server's refresh, syncs it", hours)
			}
		} else {
			out.Note = "the database has never synced with GitHub: run prawn fetch"
		}

		return nil, out, nil
	})
}

// checksState is how the close checks stand for a snapshot, and what they could not do.
func checksState(snap *snapshot) (state, note string) {
	switch {
	case !snap.checked:
		return running, ""
	case strings.HasPrefix(snap.data.ChecksNote, "the checks failed"):
		return "failed", snap.data.ChecksNote
	}

	return "done", snap.data.ChecksNote
}
