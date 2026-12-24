package mcp

import (
	"context"
	"fmt"
	"time"

	mcpregistry "github.com/katbyte/go-kt/mcp/registry"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

// unreadShown is how many of the PRs whose diff was never read a finding names.
const unreadShown = 50

type dataAuditIn struct {
	mcpregistry.PageIn
}

func registerDataAudit(r *registry) {
	add(r, mcpregistry.Read, &sdk.Tool{
		Name:        "audit_data",
		Description: "What is wrong with prawn's own data, which every other answer rests on: a sync with GitHub that is old or never ran, close checks that failed, are still running or had no provider checkout, and open PRs whose diff was never read.",
	}, func(ctx context.Context, _ *sdk.CallToolRequest, in dataAuditIn) (*sdk.CallToolResult, auditOut, error) {
		snap, err := r.store.get(ctx)
		if err != nil {
			return nil, auditOut{}, err
		}

		return nil, dataAudit(snap).answer(snap, in.PageIn), nil
	})
}

func dataAudit(snap *snapshot) *findings {
	f := &findings{checked: len(snap.data.PRs)}

	switch ago := time.Since(time.Unix(snap.data.Synced, 0)); {
	case snap.data.Synced == 0:
		f.add(critical, "never_synced", nil, "the database has never synced with GitHub, so nothing prawn says is current", "run prawn fetch")
	case ago > 7*staleSync:
		f.add(critical, "sync_stale", nil, fmt.Sprintf("the database last synced %.0f days ago, so every answer is that old", ago.Hours()/24), "run prawn fetch, or the explore server's refresh")
	case ago > staleSync:
		f.add(warning, "sync_stale", nil, fmt.Sprintf("the database last synced %.0f hours ago, so every answer is that old", ago.Hours()), "run prawn fetch, or the explore server's refresh")
	}

	switch state, note := checksState(snap); state {
	case running:
		f.add(notice, "checks_running", nil, "the close checks are still running, so audit_close has nothing yet", "ask again in a minute or two")
	case "failed":
		f.add(warning, "checks_failed", nil, note, "prawn close report shows why")
	}
	if !snap.source {
		f.add(notice, "no_checkout", nil, "there is no provider checkout, so the deprecated check and resolved's landed class did not run", "set --src-dir or PRAWN_SRC_DIR to a checkout")
	}

	var unread []int
	for i := range snap.data.PRs {
		if p := &snap.data.PRs[i]; p.IsOpen() && p.Change == "" {
			unread = append(unread, p.Number)
		}
	}
	if len(unread) > 0 {
		found := f.add(notice, "diff_unread", nil, fmt.Sprintf("%d open PRs have no diff read, so their kind, resources and properties are not known", len(unread)), "run prawn fetch")
		found.Others = unread[:min(len(unread), unreadShown)]
	}

	return f
}
