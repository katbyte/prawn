package mcp

import (
	"errors"
	"slices"
	"strings"

	mcpregistry "github.com/katbyte/go-kt/mcp/registry"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

// Options says which tools a session gets and what they answer from.
type Options struct {
	// Toolsets, Allow and Deny pick the tools by set, name or pattern (see Toolsets); none of them is every tool.
	Toolsets []string
	Allow    []string
	Deny     []string
	// EnableWrite lets in the tools that write verdicts to prawn's database, and Ask has each call of one wait for the person's yes.
	EnableWrite bool
	Ask         bool
	// As is who is asking on stdio, where nobody signs in.
	As string
}

// Toolsets group the tools by the job at hand. --toolsets also takes a family, pr or audit, which is every tool named with it; every tool is in
// exactly one set (TestEveryToolIsInExactlyOneToolset).
var Toolsets = map[string][]string{
	// find PRs, read one, count them, and get the steps to act on one
	mcpregistry.Core: {"server_info", "pr_list", "pr_get", "pr_stats", "pr_steps"},
	// the parts of a PR that pr_get cuts short
	"prs": {"pr_events", "pr_same_work"},
	// what needs doing across the queue, worked out
	"audits": {"audit_all", "audit_close", "audit_unanswered", "audit_maintainer_court", "audit_author_court", "audit_approved", "audit_ci", "audit_conflicts", "audit_labels", "audit_same_work", "audit_stale_drafts", "audit_data"},
	// AI judgements of the close candidates, kept in prawn's own database
	"verdicts": {"verdict_list", "verdict_record", "verdict_delete"},
}

// ToolsetOrder is how a listing shows the sets.
var ToolsetOrder = []string{mcpregistry.Core, "prs", "audits", "verdicts"}

// EssentialTools is what --allow-tools essential loads: enough to see what needs doing and read a PR.
var EssentialTools = []string{"server_info", "pr_list", "pr_get", "audit_all"}

// toolHints are what each write tool tells a client of itself, beyond being a write.
var toolHints = map[string]mcpregistry.Hints{
	"verdict_record": {Idempotent: true, Risk: "It replaces any earlier verdict on that PR and check."},
	"verdict_delete": {Idempotent: true, Risk: "It can be recorded again."},
}

// answerLength is the most of any one piece of text an answer carries: text from GitHub is cleaned of what does not show and cut to it.
const answerLength = 16 << 10

// handles are the answer fields a later call hands back, or a person types into a filter: they go back exactly as they came, so the registry
// leaves them uncleaned.
var handles = []string{"author", "url", "services", "resources", "labels", "check", "checks", "login", "add_labels", "on", "kind", "action"}

// registry is prawn's tools and what they answer from.
type registry struct {
	store *store
	opts  Options
	tools *mcpregistry.Registry
	// loaded are the tools this session registered, for server_info to say, and audits every audit of the PRs, in the order audit_all lists them
	loaded []string
	audits []prAudit
}

// queued is every tool queued so far, in go-kt's registry, made when the first tool is.
func (r *registry) queued() *mcpregistry.Registry {
	if r.tools == nil {
		r.tools = mcpregistry.New(mcpregistry.Config{
			Toolsets:           Toolsets,
			Essential:          EssentialTools,
			Hints:              toolHints,
			CleanAnswers:       answerLength,
			LeaveAsIs:          handles,
			SchemasOnFirstCall: true,
			DryRun:             "dry_run",
			Confirm:            "confirm",
		})
	}

	return r.tools
}

func add[In, Out any](r *registry, kind mcpregistry.Kind, t *sdk.Tool, h sdk.ToolHandlerFor[In, Out]) {
	mcpregistry.Add(r.queued(), kind, t, h)
}

// queueTools queues every tool, before any is picked.
func queueTools(r *registry) {
	registerServerTools(r)
	registerPRTools(r)
	registerStepTools(r)
	registerVerdictTools(r)
	registerAudits(r)
}

func (o Options) check() error {
	if o.Ask && !o.EnableWrite {
		return errors.New("--ask has nothing to ask about, as only tools that read are loaded: add --enable-write (PRAWN_MCP_ENABLE_WRITE=true) to load the verdict tools, each asking first")
	}

	return nil
}

func (o Options) selection() mcpregistry.Selection {
	return mcpregistry.Selection{EnableWrite: o.EnableWrite, Toolsets: o.Toolsets, Allow: o.Allow, Deny: o.Deny, Ask: o.Ask}
}

// RegisterAll adds the tools the options pick to the server, and the prompts, and returns the tools' names. A set or pattern that names no tool is
// refused, so a typo cannot quietly hide one.
func RegisterAll(server *sdk.Server, st *store, opts Options) ([]string, error) {
	if err := opts.check(); err != nil {
		return nil, err
	}

	r := &registry{store: st, opts: opts}
	queueTools(r)
	names, err := r.queued().Register(server, opts.selection())
	if err != nil {
		return nil, err
	}

	r.loaded = names
	addPrompts(server, st)

	return names, nil
}

// ToolInfo describes a tool without a server to register it on.
type ToolInfo = mcpregistry.Info

func described() *mcpregistry.Registry {
	r := &registry{}
	queueTools(r)

	return r.queued()
}

// Describe lists the tools the options would register, by the same choice RegisterAll makes, with no database behind them.
func Describe(opts Options) ([]ToolInfo, error) {
	if err := opts.check(); err != nil {
		return nil, err
	}

	return described().Describe(opts.selection())
}

// ToolsetNames are the curated sets, and FamilyNames the families --toolsets also takes.
func ToolsetNames() []string {
	return mcpregistry.New(mcpregistry.Config{Toolsets: Toolsets}).ToolsetNames()
}
func FamilyNames() []string { return described().FamilyNames() }

// instructions is what a client is told on connecting, after what go-kt tells it of every server: what holds across the tools it loaded.
func instructions(repo string, loaded []string) []string {
	has := func(name string) bool { return slices.Contains(loaded, name) }

	out := []string{"prawn holds the pull requests of " + repo + " that were open at any point in its period, synced from GitHub; each answer says when it last synced. server_info says what it holds; start there."}

	var reads []string
	for _, name := range []string{"pr_list", "pr_get", "pr_stats", "audit_all"} {
		if has(name) {
			reads = append(reads, name)
		}
	}
	if len(reads) > 0 {
		out = append(out, strings.Join(reads, ", ")+" read the PRs. Every list takes limit and offset, and answers total and next_offset while there is more.")
	}

	if has("pr_steps") {
		out = append(out, "pr_steps returns what you need to review, merge, close, label or nudge one PR. Carry it out with the user's own GitHub access (gh, or GitHub tools you have): prawn itself changes nothing on GitHub. Before any change on GitHub, show the user exactly what you will do and wait for their yes.")
	}
	if has("verdict_record") {
		out = append(out, "verdict_record and verdict_delete write to prawn's own database only, never to GitHub.")
	}

	return out
}
