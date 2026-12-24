package mcp

import (
	"cmp"
	"context"
	"slices"

	mcpregistry "github.com/katbyte/go-kt/mcp/registry"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	lib "github.com/katbyte/prawn/lib/explore"
)

// Severities of what an audit finds, the gravest first: critical is the data itself going wrong, warning what a maintainer should act on now,
// notice what is worth knowing.
// what the data says of a PR and of the checks' run, as the audits read it
const (
	stateOpen   = "open"
	passing     = "passing"
	failing     = "failing"
	conflicting = "conflicting"
	running     = "running"
)

const (
	critical = "critical"
	warning  = "warning"
	notice   = "notice"
)

var severities = []string{critical, warning, notice}

// finding is one thing an audit found.
type finding struct {
	Audit    string   `json:"audit,omitempty"    jsonschema:"the audit that found it, in audit_all's answer"`
	Severity string   `json:"severity"           jsonschema:"critical: the data itself is going wrong; warning: a maintainer should act on it now; notice: worth knowing"`
	Check    string   `json:"check"              jsonschema:"what was found, as one word that by_check counts"`
	Number   int      `json:"number,omitempty"   jsonschema:"the PR it is about; absent for a finding about the data"`
	Title    string   `json:"title,omitempty"`
	Author   string   `json:"author,omitempty"`
	Others   []int    `json:"others,omitempty"   jsonschema:"the other PRs it is about, for a finding about several"`
	Detail   string   `json:"detail"             jsonschema:"the same in a sentence, with what it means"`
	Evidence []string `json:"evidence,omitempty" jsonschema:"what a close check saw, a line each"`
	Next     string   `json:"next,omitempty"     jsonschema:"the tool to call next, with its arguments, or what to run"`
}

// scopeIn narrows an audit to some of the open PRs, as pr_list's filter does.
type scopeIn struct {
	Service  []string `json:"service,omitempty"  jsonschema:"provider services, e.g. network; a prefix matches"`
	Resource []string `json:"resource,omitempty" jsonschema:"resources or data sources the PR changes; a prefix matches"`
	Author   []string `json:"author,omitempty"   jsonschema:"github logins; a prefix matches"`
	Group    string   `json:"group,omitempty"    jsonschema:"the author's group: the maintainers group, partners, or community"`
	Label    []string `json:"label,omitempty"    jsonschema:"github labels; a prefix matches"`
}

// auditIn is what every audit of the PRs takes beside its own limits: which PRs, and which page of the findings.
type auditIn struct {
	scopeIn
	mcpregistry.PageIn
}

func (in auditIn) base() auditIn { return in }

// auditOut is what every audit answers: what it found, the gravest first, counted by check, and how many PRs it looked at.
type auditOut struct {
	Findings []finding      `json:"findings"`
	ByCheck  map[string]int `json:"by_check"       jsonschema:"how many findings there are of each check, on this page or not"`
	Checked  int            `json:"checked"        jsonschema:"how many PRs the audit looked at: no findings beside none checked says there was nothing to look at, not that all is well"`
	Data     string         `json:"data"           jsonschema:"when the database last synced with GitHub, which is how current the answer is"`
	Note     string         `json:"note,omitempty" jsonschema:"what the audit could not look at, when there is something"`
	mcpregistry.PageOut
}

// findings collects what an audit finds.
type findings struct {
	all     []finding
	checked int
	note    string
}

func (f *findings) add(severity, check string, p *lib.PR, detail, next string) *finding {
	found := finding{Severity: severity, Check: check, Detail: detail, Next: next}
	if p != nil {
		found.Number, found.Title, found.Author = p.Number, p.Title, p.Author
	}
	f.all = append(f.all, found)

	return &f.all[len(f.all)-1]
}

// answer is one page of what was found, the gravest first, in the order the audit found it within a severity.
func (f *findings) answer(snap *snapshot, in mcpregistry.PageIn) auditOut {
	slices.SortStableFunc(f.all, func(a, b finding) int {
		return cmp.Compare(slices.Index(severities, a.Severity), slices.Index(severities, b.Severity))
	})

	out := auditOut{ByCheck: map[string]int{}, Checked: f.checked, Data: freshness(snap), Note: f.note}
	for _, found := range f.all {
		out.ByCheck[found.Check]++
	}
	out.Findings, out.PageOut = mcpregistry.Page(f.all, in)

	return out
}

// scoped is the open PRs an audit looks at.
func scoped(snap *snapshot, in scopeIn) []*lib.PR {
	f := lib.Filter{States: []string{stateOpen}, Services: in.Service, Resources: in.Resource, Authors: in.Author, Group: in.Group, Labels: in.Label}

	return lib.Search(snap.data, snap.same, snap.checks, f, "oldest")
}

// prAudit is one audit of the PRs, as audit_all runs it: at its usual limits, over the PRs in scope.
type prAudit struct {
	name string
	run  func(*snapshot, []*lib.PR) *findings
}

// addAudit queues one audit of the PRs as a tool, and for audit_all at its usual limits, which a zero In gives.
func addAudit[In interface{ base() auditIn }](r *registry, name, description string, run func(In, *snapshot, []*lib.PR) *findings) {
	var usual In
	r.audits = append(r.audits, prAudit{name: name, run: func(snap *snapshot, prs []*lib.PR) *findings { return run(usual, snap, prs) }})

	add(r, mcpregistry.Read, &sdk.Tool{Name: name, Description: description}, func(ctx context.Context, _ *sdk.CallToolRequest, in In) (*sdk.CallToolResult, auditOut, error) {
		snap, err := r.store.get(ctx)
		if err != nil {
			return nil, auditOut{}, err
		}

		if c, ok := any(in).(interface{ check() error }); ok {
			if err := c.check(); err != nil {
				return nil, auditOut{}, err
			}
		}

		base := in.base()
		prs := scoped(snap, base.scopeIn)
		found := run(in, snap, prs)
		found.checked = len(prs)

		return nil, found.answer(snap, base.PageIn), nil
	})
}

type auditCount struct {
	Audit    string         `json:"audit"`
	Critical int            `json:"critical"`
	Warning  int            `json:"warning"`
	Notice   int            `json:"notice"`
	ByCheck  map[string]int `json:"by_check" jsonschema:"how many of each check it found"`
}

type auditAllOut struct {
	Audits   []auditCount `json:"audits"   jsonschema:"each audit with how many findings of each severity it has: call the audit for its findings, at its own limits"`
	Critical int          `json:"critical" jsonschema:"how many critical findings there are in all"`
	Warning  int          `json:"warning"  jsonschema:"how many warnings there are in all"`
	Notice   int          `json:"notice"   jsonschema:"how many notices there are in all"`
	Checked  int          `json:"checked"  jsonschema:"how many open PRs the audits looked at"`
	Data     string       `json:"data"     jsonschema:"when the database last synced with GitHub"`
}

func registerAudits(r *registry) {
	add(r, mcpregistry.Read, &sdk.Tool{
		Name:        "audit_all",
		Description: "Run every audit at its usual limits and count what each found, by severity: what a maintainer should act on now, and what is worth knowing. Narrow it by service, author, group or label. Start here, then call an audit for its findings.",
	}, func(ctx context.Context, _ *sdk.CallToolRequest, in scopeIn) (*sdk.CallToolResult, auditAllOut, error) {
		snap, err := r.store.get(ctx)
		if err != nil {
			return nil, auditAllOut{}, err
		}

		prs := scoped(snap, in)
		out := auditAllOut{Checked: len(prs), Data: freshness(snap)}
		runs := append([]prAudit{{name: "audit_data", run: func(snap *snapshot, _ []*lib.PR) *findings { return dataAudit(snap) }}}, r.audits...)
		for _, a := range runs {
			count := auditCount{Audit: a.name, ByCheck: map[string]int{}}
			for _, f := range a.run(snap, prs).all {
				count.ByCheck[f.Check]++
				switch f.Severity {
				case critical:
					count.Critical++
				case warning:
					count.Warning++
				default:
					count.Notice++
				}
			}
			out.Critical, out.Warning, out.Notice = out.Critical+count.Critical, out.Warning+count.Warning, out.Notice+count.Notice
			out.Audits = append(out.Audits, count)
		}

		return nil, out, nil
	})

	registerCloseAudit(r)
	registerQueueAudits(r)
	registerDataAudit(r)
}
