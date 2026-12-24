package mcp

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"text/template"

	mcpregistry "github.com/katbyte/go-kt/mcp/registry"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/katbyte/prawn/assets"
	lib "github.com/katbyte/prawn/lib/explore"
)

// pr_steps is what an AI needs to do one thing to one PR with the person's own GitHub access: prawn's facts about the PR and the steps, ending in
// the person's yes. The AI calls it mid-task; a person picks the same as an MCP prompt (review, merge, close, label, nudge), a slash command in
// most clients.
type action struct {
	name  string
	desc  string
	check bool // takes a close check
}

var actions = []action{
	{name: "review", desc: "how to review one PR as a maintainer: prawn's facts about it, what to look for, and posting the review once the user agrees"},
	{name: "merge", desc: "how to merge one PR: how it stands against what a merge needs, checking that again on GitHub, and merging once the user agrees"},
	{name: "close", desc: "how to judge and close one PR: the close check's evidence and criteria, recording a verdict, and closing with the check's comment once the user agrees", check: true},
	{name: "label", desc: "how to find and add the labels one PR is missing (its kind, its services), once the user agrees; labels are only ever added"},
	{name: "nudge", desc: "how to move a stalled PR along: a friendly ping to an author who owes a reply, or, when it waits on the maintainers, saying so"},
}

type stepsIn struct {
	Action string `json:"action"          jsonschema:"what to do: review, merge, close, label or nudge"`
	Number int    `json:"number"          jsonschema:"the PR's number"`
	Check  string `json:"check,omitempty" jsonschema:"close only: the close check whose reason to close it for (resolved, duplicate, deprecated, stale); leave out to use the one that lists it"`
}

type stepsOut struct {
	Action string `json:"action"`
	Number int    `json:"number"`
	Steps  string `json:"steps"  jsonschema:"prawn's facts about the PR and the steps to follow, as markdown"`
}

// actionData is what an action's template fills in.
type actionData struct {
	Repo     string
	Number   int
	Context  string
	Author   string
	Court    string
	Status   string
	Sat      string   // nudge: how long it has sat
	Ready    []string // merge: how it stands against what a merge needs
	Check    string   // close: the check, and its evidence, criteria and comment template
	Evidence []string
	Criteria string
	Comment  string
}

func registerStepTools(r *registry) {
	names := make([]string, 0, len(actions))
	for _, a := range actions {
		names = append(names, a.name)
	}

	add(r, mcpregistry.Read, &sdk.Tool{
		Name:        "pr_steps",
		Description: "Return what you need to " + strings.Join(names[:len(names)-1], ", ") + " or " + names[len(names)-1] + " one PR: prawn's facts about it and the steps, each ending in the user's yes. Follow them with the user's own GitHub access (gh, or GitHub tools you have): prawn itself changes nothing on GitHub.",
	}, func(ctx context.Context, _ *sdk.CallToolRequest, in stepsIn) (*sdk.CallToolResult, stepsOut, error) {
		i := slices.IndexFunc(actions, func(a action) bool { return a.name == in.Action })
		if i < 0 {
			return nil, stepsOut{}, fmt.Errorf("no action %q: %s", in.Action, strings.Join(names, ", "))
		}
		if in.Check != "" && !actions[i].check {
			return nil, stepsOut{}, fmt.Errorf("check is for the close action only, not %s", in.Action)
		}

		text, err := render(ctx, r.store, actions[i], in.Number, in.Check)
		if err != nil {
			return nil, stepsOut{}, err
		}

		return nil, stepsOut{Action: in.Action, Number: in.Number, Steps: text}, nil
	})
}

// addPrompts adds the same steps as MCP prompts, one for each action, which a person picks rather than the AI calling them.
func addPrompts(server *sdk.Server, st *store) {
	for _, a := range actions {
		args := []*sdk.PromptArgument{{Name: "pr", Description: "the PR's number", Required: true}}
		if a.check {
			args = append(args, &sdk.PromptArgument{Name: "check", Description: "the close check to close it for: resolved, duplicate, deprecated or stale"})
		}

		server.AddPrompt(&sdk.Prompt{Name: a.name, Description: strings.ToUpper(a.desc[:1]) + a.desc[1:], Arguments: args}, func(ctx context.Context, req *sdk.GetPromptRequest) (*sdk.GetPromptResult, error) {
			n, err := strconv.Atoi(strings.TrimPrefix(strings.TrimSpace(req.Params.Arguments["pr"]), "#"))
			if err != nil {
				return nil, fmt.Errorf("pr %q is not a PR number", req.Params.Arguments["pr"])
			}
			text, err := render(ctx, st, a, n, req.Params.Arguments["check"])
			if err != nil {
				return nil, err
			}

			return &sdk.GetPromptResult{
				Description: fmt.Sprintf("%s #%d", a.name, n),
				Messages:    []*sdk.PromptMessage{{Role: "user", Content: &sdk.TextContent{Text: text}}},
			}, nil
		})
	}
}

func render(ctx context.Context, st *store, a action, number int, check string) (string, error) {
	snap, err := st.get(ctx)
	if err != nil {
		return "", err
	}
	p, err := snap.pr(number)
	if err != nil {
		return "", err
	}

	d := actionData{Repo: snap.data.Repo, Number: p.Number, Context: summary(snap, p), Author: p.Author, Court: p.Court, Status: p.Status()}
	switch a.name {
	case "merge":
		d.Ready = readiness(snap, p)
	case "nudge":
		d.Sat = fmt.Sprintf("idle for %.0f days", p.IdleDays(snap.data.Now))
		if p.Court != "" {
			d.Sat = fmt.Sprintf("in the %s's court for %.0f days", p.Court, p.CourtDays(snap.data.Now))
		}
	case "close":
		if err := closing(snap, p, check, &d); err != nil {
			return "", err
		}
	}

	src, err := assets.Prompt("act-" + a.name)
	if err != nil {
		return "", err
	}
	t, err := template.New(a.name).Parse(src)
	if err != nil {
		return "", fmt.Errorf("the %s prompt: %w", a.name, err)
	}
	var b strings.Builder
	if err := t.Execute(&b, d); err != nil {
		return "", fmt.Errorf("the %s prompt: %w", a.name, err)
	}
	return b.String(), nil
}

// closing fills in the check a PR is closed for: its evidence, the criteria prawn's judge scores it by, and the comment it closes with.
// A PR no check lists gets the plain prompt.
func closing(snap *snapshot, p *lib.PR, check string, d *actionData) error {
	listed := snap.checks[p.Number]
	switch {
	case check == "" && len(listed) > 0:
		check = listed[0]
	case check != "" && !slices.Contains(listed, check):
		if !snap.checked {
			return fmt.Errorf("the close checks are still running, so whether #%d is a %s candidate is not known yet: ask again in a minute or two", p.Number, check)
		}
		if len(listed) == 0 {
			return fmt.Errorf("no close check lists #%d: leave out check for the plain close prompt", p.Number)
		}
		return fmt.Errorf("the %s check does not list #%d: %s does", check, p.Number, strings.Join(listed, " and "))
	}
	if check == "" {
		return nil
	}

	d.Check = check
	for _, c := range snap.data.Checks {
		if c.Number == p.Number && c.Check == check {
			d.Evidence = evidence(c)
		}
	}

	criteria, err := assets.Prompt("pr-" + check + "-close")
	if err != nil {
		return err
	}
	// the judge's prompt ends asking for its answer as json, which is the judge's business, not this prompt's
	criteria, _, _ = strings.Cut(criteria, "Respond with ONLY")
	d.Criteria = strings.TrimSpace(criteria)

	comment, err := assets.CommentTemplate(check + "-close")
	if err != nil {
		return err
	}
	d.Comment = strings.TrimSpace(comment)
	return nil
}

// readiness is how a PR stands against what a merge needs, a line each, ✔ ready, ✘ not, ? not known.
func readiness(snap *snapshot, p *lib.PR) []string {
	now := snap.data.Now
	mark := func(ok bool) string {
		if ok {
			return "✔"
		}
		return "✘"
	}

	var out []string
	if !p.IsOpen() {
		return []string{"✘ it is " + p.State}
	}
	if p.Draft {
		out = append(out, "✘ it is a draft")
	}
	if p.Status() == lib.StateNames[lib.StateBlocked] {
		out = append(out, "✘ it is in the blocked milestone")
	}

	approved := "not approved by a maintainer"
	if p.Approved() {
		approved = "approved by a maintainer (" + strings.Join(p.ApprovedBy, ", ") + ")"
	}
	out = append(out, mark(p.Approved())+" "+approved)

	switch p.CI {
	case passing:
		out = append(out, "✔ ci passing")
	case "":
		out = append(out, "? no ci results on the head commit")
	default:
		out = append(out, "✘ "+ciWords(p))
	}

	switch t := p.Tests; t {
	case nil:
		out = append(out, "? no acceptance test runs on record")
	default:
		line := fmt.Sprintf("%s acceptance tests %s (%d passed, %d failed), ran %.0f days ago", mark(t.Status == passing), t.Status, t.Passed, t.Failed, float64(now-t.Ran)/(24*60*60))
		if t.Since != nil && *t.Since > 0 {
			line = fmt.Sprintf("✘ acceptance tests %s, but %d commits were pushed after they ran", t.Status, *t.Since)
		}
		out = append(out, line)
	}

	switch p.Mergeable {
	case conflicting:
		out = append(out, "✘ it conflicts with its base")
	case "mergeable":
		out = append(out, "✔ no conflicts")
	default:
		out = append(out, "? whether it conflicts is not known")
	}
	if p.Behind != nil && *p.Behind > 0 {
		out = append(out, fmt.Sprintf("  %d commits behind its base", *p.Behind))
	}
	return out
}

// ciWords is the head commit's checks in plain words.
func ciWords(p *lib.PR) string {
	switch p.CI {
	case "approval":
		return "ci held for a maintainer to approve the run"
	case "expired":
		return "ci results expired (github keeps them 400 days)"
	}
	return "ci " + p.CI + failingList(p.CIFailing)
}

func failingList(checks []string) string {
	if len(checks) == 0 {
		return ""
	}
	return ": " + strings.Join(checks, ", ")
}

// propsShown is how many of a PR's properties its summary names.
const propsShown = 10

// summary is prawn's facts about a PR as a few lines of text, the top of every action prompt.
func summary(snap *snapshot, p *lib.PR) string {
	now := snap.data.Now
	var b strings.Builder
	line := func(format string, args ...any) { fmt.Fprintf(&b, format+"\n", args...) }

	line("#%d %s", p.Number, p.Title)
	line("%s", p.URL)
	court := ""
	if p.Court != "" {
		court = fmt.Sprintf(" · in the %s's court for %.0f days", p.Court, p.CourtDays(now))
	}
	line("by %s (%s, %s) · %s · opened %.0f days ago · idle %.0f days%s", p.Author, strings.ToLower(strings.ReplaceAll(p.Assoc, "_", " ")), p.Group, p.Status(), p.AgeDays(now), p.IdleDays(now), court)
	line("%s+%d −%d in %d files · review effort %d/5", prefixed("kind: ", p.Change, " · "), p.Adds, p.Dels, p.Files, p.Effort)
	if len(p.Services)+len(p.Resources)+len(p.DataSrcs) > 0 {
		line("services: %s · resources: %s%s", list(p.Services), list(p.Resources), prefixed(" · data sources: ", strings.Join(p.DataSrcs, ", "), ""))
	}
	if len(p.PropsOn) > 0 {
		// a whole new resource changes every property it has: the first few say what it is about
		props := make([]string, 0, min(len(p.PropsOn), propsShown))
		for _, pp := range p.PropsOn[:min(len(p.PropsOn), propsShown)] {
			props = append(props, pp.Name+" on "+pp.On)
		}
		if more := len(p.PropsOn) - len(props); more > 0 {
			props = append(props, fmt.Sprintf("and %d more", more))
		}
		line("properties it changes: %s", strings.Join(props, ", "))
	}
	line("labels: %s%s", list(p.Labels), prefixed(" · milestone: ", p.Milestone, ""))

	first := "no maintainer response yet"
	if p.FirstResponseDays >= 0 {
		first = fmt.Sprintf("first maintainer response after %.0f days", p.FirstResponseDays)
	}
	line("review: %s · %d approvals · %d rounds of changes requested · %s%s", map[bool]string{true: "approved by a maintainer", false: "not approved"}[p.Approved()], p.Approvals, p.Rounds, first, prefixed(" · maintainers engaged: ", strings.Join(p.Reviewers, ", "), ""))
	if p.IsOpen() {
		ci := "no ci results"
		if p.CI != "" {
			ci = ciWords(p)
		}
		tests := "no acceptance test runs"
		if t := p.Tests; t != nil {
			tests = fmt.Sprintf("acceptance tests %s (%d failed, %d passed)", t.Status, t.Failed, t.Passed)
		}
		line("%s · %s · %s", ci, tests, prefixed("", p.Mergeable, ""))
	}

	for _, c := range snap.data.Checks {
		if c.Number == p.Number {
			line("close check %s: %s", c.Check, strings.Join(evidence(c), " / "))
		}
	}
	for _, kind := range lib.SameKinds {
		shared := snap.same.Of(p, kind)
		if len(shared) == 0 {
			continue
		}

		nums := make([]string, 0, min(len(shared), 8))
		for _, x := range shared[:min(len(shared), 8)] {
			nums = append(nums, "#"+strconv.Itoa(x.PR.Number))
		}
		more := ""
		if len(shared) > 8 {
			more = fmt.Sprintf(" and %d more", len(shared)-8)
		}
		line("other open PRs changing the same %s: %s%s", kind, strings.Join(nums, " "), more)
	}
	return strings.TrimSpace(b.String())
}

func list(xs []string) string {
	if len(xs) == 0 {
		return "none"
	}
	return strings.Join(xs, ", ")
}

func prefixed(prefix, s, suffix string) string {
	if s == "" {
		return ""
	}
	return prefix + s + suffix
}
