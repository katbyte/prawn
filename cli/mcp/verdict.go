package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	mcpregistry "github.com/katbyte/go-kt/mcp/registry"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/katbyte/prawn/lib/db"
	"github.com/katbyte/prawn/lib/pr"
)

// the checks a verdict can be on: the judge's passes, which are the checks' names
var verdictChecks = []string{"resolved", "duplicate", "deprecated", "stale"}

// mcpJudge starts the model of a verdict given through prawn mcp, by whoever's AI, so prawn's own judge never takes it for one of its own.
const mcpJudge = "mcp/"

// byMCP and byJudge are who gave a verdict, as verdict_list picks them: through prawn mcp, or prawn's own judge.
const (
	byMCP   = "mcp"
	byJudge = "judge"
)

type verdictRow struct {
	Number     int     `json:"number"`
	Check      string  `json:"check"            jsonschema:"the close check it judges the PR against"`
	Confidence float64 `json:"confidence"       jsonschema:"how sure, 0 to 1, that the PR should close for the check's reason"`
	Reason     string  `json:"reason,omitempty"`
	By         string  `json:"by"               jsonschema:"who judged: prawn's own judge's model, or mcp/<login> for one given through prawn mcp"`
	Given      string  `json:"given,omitempty"  jsonschema:"when, UTC"`
}

func verdictOf(v db.VerdictRow) verdictRow {
	out := verdictRow{Number: v.PRNumber, Check: v.Pass, Confidence: v.Confidence, By: v.Model}
	if !v.Created.IsZero() {
		out.Given = when(v.Created.Unix())
	}
	var said pr.Verdict
	if json.Unmarshal([]byte(v.Verdict.Verdict), &said) == nil {
		out.Reason = said.Reason
	}

	return out
}

type verdictIn struct {
	Number     int     `json:"number"            jsonschema:"the PR's number"`
	Check      string  `json:"check"             jsonschema:"the close check the PR is a candidate of: resolved, duplicate, deprecated or stale"`
	Confidence float64 `json:"confidence"        jsonschema:"how sure you are, from 0 to 1, that the PR should be closed for this check's reason, judged against the check's criteria (pr_steps action=close gives them)"`
	Reason     string  `json:"reason"            jsonschema:"one sentence: why, in terms of the evidence"`
	DryRun     bool    `json:"dry_run,omitempty" jsonschema:"say what would be recorded and what it would replace, and record nothing"`
}

type verdictOut struct {
	Recorded verdictRow  `json:"recorded"           jsonschema:"the verdict as it now stands, read back from the database; on a dry run, as it would"`
	Replaced *verdictRow `json:"replaced,omitempty" jsonschema:"the verdict it replaced, or would"`
	DryRun   bool        `json:"dry_run,omitempty"  jsonschema:"nothing was recorded"`
	Note     string      `json:"note"`
}

type verdictListIn struct {
	Number int    `json:"number,omitempty" jsonschema:"one PR's verdicts only"`
	Check  string `json:"check,omitempty"  jsonschema:"one check's only: resolved, duplicate, deprecated or stale"`
	By     string `json:"by,omitempty"     jsonschema:"mcp for those given through prawn mcp, judge for prawn's own judge's"`
	mcpregistry.PageIn
}

type verdictListOut struct {
	Verdicts []verdictRow `json:"verdicts" jsonschema:"the most recent first"`
	mcpregistry.PageOut
}

type verdictDeleteIn struct {
	Number  int    `json:"number"            jsonschema:"the PR's number"`
	Check   string `json:"check"             jsonschema:"the check whose verdict to remove: resolved, duplicate, deprecated or stale"`
	Confirm bool   `json:"confirm,omitempty" jsonschema:"true to remove it; without it the answer says what would go, and nothing does"`
}

type verdictDeleteOut struct {
	WouldGo *verdictRow `json:"would_go,omitempty" jsonschema:"the verdict removing it takes away; absent once it is removed"`
	Removed bool        `json:"removed"            jsonschema:"whether it was removed: without confirm nothing is"`
	Note    string      `json:"note"`
}

func registerVerdictTools(r *registry) {
	add(r, mcpregistry.Read, &sdk.Tool{
		Name:        "verdict_list",
		Description: "List the AI verdicts on close candidates that prawn keeps: prawn's own judge's and those given through prawn mcp, each with how sure it was, why, who gave it and when.",
	}, r.verdictList)

	add(r, mcpregistry.Write, &sdk.Tool{
		Name:        "verdict_record",
		Description: "Record your judgement of a close candidate, how sure you are it should close for its check's reason, where prawn keeps its own judge's, so the explore page shows it as the PR's AI score. It writes to prawn's database only, never to GitHub, and replaces any earlier verdict on that PR and check. dry_run says what it would replace.",
	}, r.verdictRecord)

	add(r, mcpregistry.Write, &sdk.Tool{
		Name:        "verdict_delete",
		Description: "Remove the verdict on one PR and check from prawn's database, such as one that no longer holds. Without confirm it says what would go and removes nothing.",
	}, r.verdictDelete)
}

func (r *registry) verdictRecord(ctx context.Context, req *sdk.CallToolRequest, in verdictIn) (*sdk.CallToolResult, verdictOut, error) {
	snap, err := r.store.get(ctx)
	if err != nil {
		return nil, verdictOut{}, err
	}
	p, err := snap.pr(in.Number)
	if err != nil {
		return nil, verdictOut{}, err
	}

	switch {
	case !slices.Contains(verdictChecks, in.Check):
		return nil, verdictOut{}, fmt.Errorf("no check %q: resolved, duplicate, deprecated or stale", in.Check)
	case in.Confidence < 0 || in.Confidence > 1:
		return nil, verdictOut{}, fmt.Errorf("confidence %g is not between 0 and 1", in.Confidence)
	case strings.TrimSpace(in.Reason) == "":
		return nil, verdictOut{}, errors.New("a verdict needs its reason: one sentence on why, in terms of the evidence")
	case !p.IsOpen():
		return nil, verdictOut{}, fmt.Errorf("#%d is %s: the checks judge open PRs only", p.Number, p.State)
	case snap.checked && !slices.Contains(snap.checks[p.Number], in.Check):
		return nil, verdictOut{}, fmt.Errorf("#%d is not a candidate of the %s check: audit_close names its candidates", p.Number, in.Check)
	}

	d, err := r.store.f.OpenDB()
	if err != nil {
		return nil, verdictOut{}, err
	}
	defer func() { _ = d.Close() }()

	out := verdictOut{DryRun: in.DryRun}
	if old, err := findVerdict(d, p.Number, in.Check); err != nil {
		return nil, verdictOut{}, err
	} else if old != nil {
		v := verdictOf(*old)
		out.Replaced = &v
	}

	raw, err := json.Marshal(pr.Verdict{Number: p.Number, Confidence: in.Confidence, Reason: in.Reason})
	if err != nil {
		return nil, verdictOut{}, err
	}
	// who judged: a person's AI, not prawn's judge, so the judge's cache never mistakes it for one of its own
	v := db.Verdict{PRNumber: p.Number, Pass: in.Check, PromptHash: byMCP, Model: mcpJudge + r.caller(req), Verdict: string(raw), Confidence: in.Confidence}

	if in.DryRun {
		out.Recorded = verdictOf(db.VerdictRow{Verdict: v})
		out.Note = "nothing was recorded: call again without dry_run to record it"

		return nil, out, nil
	}

	if err := d.SaveVerdict(&v); err != nil {
		return nil, verdictOut{}, err
	}
	saved, err := findVerdict(d, p.Number, in.Check)
	if err != nil || saved == nil {
		return nil, verdictOut{}, fmt.Errorf("the verdict on #%d %s was saved and could not be read back: %w", p.Number, in.Check, err)
	}
	out.Recorded = verdictOf(*saved)
	out.Note = "it shows as the PR's AI score once the explore page is next built; a run of prawn's own judge (--with-ai) judges it again and replaces it"

	return nil, out, nil
}

// findVerdict is the verdict on a PR and check, nil when there is none.
func findVerdict(d *db.DB, number int, check string) (*db.VerdictRow, error) {
	all, err := d.ListVerdicts()
	if err != nil {
		return nil, err
	}
	for i := range all {
		if all[i].PRNumber == number && all[i].Pass == check {
			return &all[i], nil
		}
	}

	return nil, nil
}

func (r *registry) verdictList(_ context.Context, _ *sdk.CallToolRequest, in verdictListIn) (*sdk.CallToolResult, verdictListOut, error) {
	if in.Check != "" && !slices.Contains(verdictChecks, in.Check) {
		return nil, verdictListOut{}, fmt.Errorf("no check %q: resolved, duplicate, deprecated or stale", in.Check)
	}
	if in.By != "" && in.By != byMCP && in.By != byJudge {
		return nil, verdictListOut{}, fmt.Errorf("by %q is neither mcp nor judge", in.By)
	}

	d, err := r.store.f.OpenDB()
	if err != nil {
		return nil, verdictListOut{}, err
	}
	defer func() { _ = d.Close() }()

	all, err := d.ListVerdicts()
	if err != nil {
		return nil, verdictListOut{}, err
	}

	var rows []verdictRow
	for _, v := range all {
		mcp := strings.HasPrefix(v.Model, mcpJudge)
		switch {
		case in.Number != 0 && v.PRNumber != in.Number, in.Check != "" && v.Pass != in.Check, in.By == byMCP && !mcp, in.By == byJudge && mcp:
			continue
		}
		rows = append(rows, verdictOf(v))
	}
	shown, page := mcpregistry.Page(rows, in.PageIn)

	return nil, verdictListOut{Verdicts: shown, PageOut: page}, nil
}

func (r *registry) verdictDelete(_ context.Context, _ *sdk.CallToolRequest, in verdictDeleteIn) (*sdk.CallToolResult, verdictDeleteOut, error) {
	if !slices.Contains(verdictChecks, in.Check) {
		return nil, verdictDeleteOut{}, fmt.Errorf("no check %q: resolved, duplicate, deprecated or stale", in.Check)
	}

	d, err := r.store.f.OpenDB()
	if err != nil {
		return nil, verdictDeleteOut{}, err
	}
	defer func() { _ = d.Close() }()

	old, err := findVerdict(d, in.Number, in.Check)
	if err != nil {
		return nil, verdictDeleteOut{}, err
	}
	if old == nil {
		return nil, verdictDeleteOut{Note: fmt.Sprintf("there is no verdict on #%d %s, so nothing needed removing: verdict_list lists them", in.Number, in.Check)}, nil
	}

	v := verdictOf(*old)
	if !in.Confirm {
		return nil, verdictDeleteOut{WouldGo: &v, Note: "nothing was removed: call again with confirm true to remove it"}, nil
	}

	if _, err := d.DeleteVerdict(in.Number, in.Check); err != nil {
		return nil, verdictDeleteOut{}, err
	}

	return nil, verdictDeleteOut{Removed: true, Note: fmt.Sprintf("the verdict on #%d %s is gone; verdict_record can give one again", in.Number, in.Check)}, nil
}
