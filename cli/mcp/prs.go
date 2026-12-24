package mcp

import (
	"cmp"
	"context"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	mcpregistry "github.com/katbyte/go-kt/mcp/registry"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	lib "github.com/katbyte/prawn/lib/explore"
)

// filterIn is how a tool picks PRs, as the page's filter bar does. pr_list and pr_stats share it.
type filterIn struct {
	State     []string `json:"state,omitempty"           jsonschema:"open, merged or closed; pr_list looks at open PRs unless told otherwise, pr_stats at every state"`
	Number    []int    `json:"number,omitempty"          jsonschema:"these PRs only"`
	Text      string   `json:"text,omitempty"            jsonschema:"words in the title, or part of an author's login"`
	Author    []string `json:"author,omitempty"          jsonschema:"github logins; a prefix matches"`
	Group     string   `json:"group,omitempty"           jsonschema:"the author's group as prawn is configured: the maintainers group, partners, or community"`
	Service   []string `json:"service,omitempty"         jsonschema:"provider services (internal/services/<name>), e.g. network or containers; a prefix matches"`
	Resource  []string `json:"resource,omitempty"        jsonschema:"resources or data sources the PR changes, with or without azurerm_; a prefix matches"`
	Property  string   `json:"property,omitempty"        jsonschema:"a schema property the PR's diff adds or changes, e.g. zones (open PRs only)"`
	Label     []string `json:"label,omitempty"           jsonschema:"github labels; a prefix matches"`
	Court     string   `json:"court,omitempty"           jsonschema:"whose move an open PR waits on: maintainer or author"`
	Status    []string `json:"status,omitempty"          jsonschema:"an open PR's state today: draft, awaiting (a maintainer's look), waiting (on the author), approved, blocked"`
	Kind      string   `json:"kind,omitempty"            jsonschema:"what sort of change, read from the diff: e.g. 1 property added, resources added, api version upgrade, test fix, documentation"`
	Check     string   `json:"check,omitempty"           jsonschema:"a close check that lists it as a candidate: resolved, duplicate, deprecated, stale"`
	CI        string   `json:"ci,omitempty"              jsonschema:"the head commit's checks: passing, failing, running, approval (held for a maintainer), expired, none"`
	Tests     string   `json:"tests,omitempty"           jsonschema:"teamcity's acceptance tests: passing, failing, running, cancelled, none"`
	Draft     *bool    `json:"draft,omitempty"           jsonschema:"true for drafts only, false to leave them out"`
	Approved  *bool    `json:"approved,omitempty"        jsonschema:"approved by a maintainer and not yet merged"`
	IdleOver  float64  `json:"idle_over_days,omitempty"  jsonschema:"nobody has done anything on it for more than this many days"`
	IdleUnder float64  `json:"idle_under_days,omitempty" jsonschema:"somebody did something on it within this many days"`
	AgeOver   float64  `json:"age_over_days,omitempty"   jsonschema:"opened more than this many days ago"`
	AgeUnder  float64  `json:"age_under_days,omitempty"  jsonschema:"opened within this many days"`
	EffortMin int      `json:"effort_min,omitempty"      jsonschema:"review effort at least this: 1 (trivial) to 5 (a day's review), from the size and shape of the diff"`
	EffortMax int      `json:"effort_max,omitempty"      jsonschema:"review effort at most this, 1 to 5"`
	SameAs    string   `json:"same_as,omitempty"         jsonschema:"only PRs where another open PR changes the same: files, resources, properties (of the same resource), or service"`
}

func (in filterIn) filter() lib.Filter {
	return lib.Filter{
		States: in.State, Numbers: in.Number, Text: in.Text, Authors: in.Author, Group: in.Group, Services: in.Service, Resources: in.Resource, Property: in.Property,
		Labels: in.Label, Court: in.Court, Status: in.Status, Kind: in.Kind, Check: in.Check, CI: in.CI, Tests: in.Tests, Draft: in.Draft, Approved: in.Approved,
		IdleOver: in.IdleOver, IdleUnder: in.IdleUnder, AgeOver: in.AgeOver, AgeUnder: in.AgeUnder, EffortMin: in.EffortMin, EffortMax: in.EffortMax, SameAs: in.SameAs,
	}
}

type listIn struct {
	filterIn
	Sort string `json:"sort,omitempty" jsonschema:"updated (the default), created, oldest, idle (longest idle first), court (longest in its court first), effort, easiest, size, thumbs, same_files, same_resources, same_properties, same_service"`
	mcpregistry.PageIn
}

type listOut struct {
	PRs  []prRow `json:"prs"`
	Data string  `json:"data" jsonschema:"when the database last synced with GitHub, which is how current the answer is"`
	mcpregistry.PageOut
}

// prRow is a PR in a list: enough to choose which to look at.
type prRow struct {
	Number    int            `json:"number"`
	Title     string         `json:"title"`
	Author    string         `json:"author"               jsonschema:"the github login that opened it"`
	Group     string         `json:"group"                jsonschema:"the author's group: the maintainers group, partners, or community"`
	Status    string         `json:"status"               jsonschema:"draft, awaiting (a maintainer's look), waiting (on the author), approved or blocked while open; merged or closed after"`
	Court     string         `json:"court,omitempty"      jsonschema:"whose move it waits on: maintainer or author"`
	CourtDays float64        `json:"court_days,omitempty" jsonschema:"days it has been in that court"`
	AgeDays   float64        `json:"age_days"             jsonschema:"days since it was opened"`
	IdleDays  float64        `json:"idle_days"            jsonschema:"days since anyone but a bot did anything on it"`
	Effort    int            `json:"effort"               jsonschema:"review effort, 1 (trivial) to 5 (a day's review)"`
	Kind      string         `json:"kind,omitempty"       jsonschema:"what sort of change the diff is, open PRs only"`
	Services  []string       `json:"services,omitempty"   jsonschema:"the provider services it changes"`
	Resources []string       `json:"resources,omitempty"  jsonschema:"the resources it changes"`
	Labels    []string       `json:"labels,omitempty"`
	CI        string         `json:"ci,omitempty"         jsonschema:"the head commit's checks: passing, failing, running, approval or expired"`
	Tests     string         `json:"tests,omitempty"      jsonschema:"the acceptance tests: passing, failing, running or cancelled"`
	Same      map[string]int `json:"same,omitempty"       jsonschema:"how many other open PRs change the same files, resources, properties or service"`
	Checks    []string       `json:"checks,omitempty"     jsonschema:"the close checks that list it as a candidate"`
	URL       string         `json:"url"`
}

func registerPRTools(r *registry) {
	add(r, mcpregistry.Read, &sdk.Tool{
		Name:        "pr_list",
		Description: "List the PRs that match, the way the explore page's filter bar picks them: open ones unless asked, the most recently updated first. Each comes with whose court it is in, its age, review effort, ci and tests, and how many other open PRs change the same files, resources, properties or service.",
	}, r.list)

	add(r, mcpregistry.Read, &sdk.Tool{
		Name:        "pr_get",
		Description: "One PR in full: its review, ci, acceptance tests and mergeability, the close checks' evidence on it, the other open PRs working on the same files, resources, properties and service, and its latest events. pr_events and pr_same_work page through what it cuts short.",
	}, r.get)

	add(r, mcpregistry.Read, &sdk.Tool{
		Name:        "pr_events",
		Description: "Every event on one PR, the latest first: reviews, comments, pushes, labels, state changes, each with when and who.",
	}, r.events)

	add(r, mcpregistry.Read, &sdk.Tool{
		Name:        "pr_same_work",
		Description: "The other open PRs working on the same thing as one PR: the same files, resources, properties of the same resource, or service, the most shared first, each with what it shares.",
	}, r.sameWork)

	add(r, mcpregistry.Read, &sdk.Tool{
		Name:        "pr_stats",
		Description: "Counts over a period: what is open now (by state and court, median age and idle time, never answered), what opened, merged and closed in the period with the median times to a first response and to merge, month by month, and split by service, author, label, court or kind when asked.",
	}, r.stats)
}

func (r *registry) list(ctx context.Context, _ *sdk.CallToolRequest, in listIn) (*sdk.CallToolResult, listOut, error) {
	snap, err := r.store.get(ctx)
	if err != nil {
		return nil, listOut{}, err
	}

	f := in.filter()
	if len(f.States) == 0 {
		f.States = []string{stateOpen}
	}
	if in.Sort != "" && lib.Sorts[in.Sort] == nil {
		return nil, listOut{}, fmt.Errorf("no sort %q: %s", in.Sort, strings.Join(sortNames(), ", "))
	}

	prs, page := mcpregistry.Page(lib.Search(snap.data, snap.same, snap.checks, f, in.Sort), in.PageIn)
	out := listOut{PRs: make([]prRow, 0, len(prs)), Data: freshness(snap), PageOut: page}
	for _, p := range prs {
		out.PRs = append(out.PRs, row(snap, p))
	}

	return nil, out, nil
}

func row(snap *snapshot, p *lib.PR) prRow {
	now := snap.data.Now
	r := prRow{
		Number: p.Number, Title: p.Title, Author: p.Author, Group: p.Group, Status: p.Status(), Court: p.Court, CourtDays: days(p.CourtDays(now)),
		AgeDays: days(p.AgeDays(now)), IdleDays: days(p.IdleDays(now)), Effort: p.Effort, Kind: p.Change, Services: p.Services, Resources: p.Resources,
		Labels: p.Labels, CI: p.CI, Checks: snap.checks[p.Number], URL: p.URL,
	}
	if p.Tests != nil {
		r.Tests = p.Tests.Status
	}

	for _, kind := range lib.SameKinds {
		if n := snap.same.Count(p, kind); n > 0 {
			if r.Same == nil {
				r.Same = map[string]int{}
			}
			r.Same[kind] = n
		}
	}

	return r
}

type numberIn struct {
	Number int `json:"number" jsonschema:"the PR's number"`
}

// prDetail is one PR in full, as its detail on the page shows it.
type prDetail struct {
	prRow
	Created     string             `json:"created"                    jsonschema:"when it was opened, UTC"`
	Closed      string             `json:"closed,omitempty"           jsonschema:"when it was merged or closed, UTC"`
	MergedBy    string             `json:"merged_by,omitempty"`
	Draft       bool               `json:"draft,omitempty"`
	Association string             `json:"author_association"         jsonschema:"the author's standing on the repo as GitHub says it: member, collaborator, contributor, first time contributor or none"`
	Milestone   string             `json:"milestone,omitempty"`
	Size        string             `json:"size"                       jsonschema:"lines added and removed, and over how many files"`
	DataSources []string           `json:"data_sources,omitempty"     jsonschema:"the data sources it changes"`
	Properties  []string           `json:"properties,omitempty"       jsonschema:"the schema properties its diff adds or changes, each with what it is on"`
	Review      reviewDetail       `json:"review"`
	Merge       mergeDetail        `json:"merge,omitzero"`
	CIDetail    *ciDetail          `json:"ci_detail,omitempty"`
	TestsDetail *testsDetail       `json:"tests_detail,omitempty"`
	Waiting     string             `json:"waiting_response,omitempty" jsonschema:"how long it has spent under the waiting-response label, and over how many cycles"`
	Closes      []int              `json:"closes_issues,omitempty"    jsonschema:"the issues it says it closes"`
	Evidence    []checkEvidence    `json:"close_checks,omitempty"     jsonschema:"the close checks that list it, each with its evidence"`
	AI          map[string]float64 `json:"ai_scores,omitempty"        jsonschema:"a close check, and how sure an AI was, 0 to 1, that the PR should close for it"`
	SameWork    map[string]sameOut `json:"same_work,omitempty"        jsonschema:"by what is shared (files, resources, properties, service): the other open PRs working on it, the most shared first"`
	Events      []string           `json:"recent_events"              jsonschema:"its latest events, the latest last, each with when and who"`
	EventsTotal int                `json:"events_total"               jsonschema:"how many events it has in all: pr_events pages through them"`
}

type reviewDetail struct {
	Approved          bool     `json:"approved_by_a_maintainer"`
	Decision          string   `json:"github_decision,omitempty"                jsonschema:"GitHub's own review decision, which flips on any collaborator's approval"`
	Approvals         int      `json:"approvals"`
	Rounds            int      `json:"rounds_of_changes_requested"              jsonschema:"how many times a maintainer asked for changes"`
	Reviewers         []string `json:"maintainers_engaged,omitempty"            jsonschema:"the maintainers who reviewed or commented, the most active first"`
	ApprovedBy        []string `json:"approved_by,omitempty"`
	FirstResponseDays *float64 `json:"first_maintainer_response_days,omitempty" jsonschema:"days from opening to the first maintainer response; absent when there has been none"`
	FirstResponder    string   `json:"first_responder,omitempty"`
}

type mergeDetail struct {
	Mergeable   string `json:"mergeable,omitempty"           jsonschema:"mergeable, conflicting, or unknown"`
	Behind      *int   `json:"commits_behind_base,omitempty"`
	BehindSince string `json:"last_caught_up,omitempty"      jsonschema:"when the branch last caught up with its base, while it is behind"`
}

type ciDetail struct {
	State   string   `json:"state"                    jsonschema:"passing, failing, running, approval (held for a maintainer) or expired"`
	Failing []string `json:"failing_checks,omitempty"`
	Since   string   `json:"failing_since,omitempty"  jsonschema:"when the checks started failing"`
	Ran     string   `json:"ran,omitempty"            jsonschema:"when they last ran"`
}

type testsDetail struct {
	Status       string   `json:"status"                         jsonschema:"the worst of the latest builds: failing, running, passing or cancelled"`
	Passed       int      `json:"passed"`
	Failed       int      `json:"failed"`
	FailedTests  []string `json:"failed_tests,omitempty"`
	Ran          string   `json:"ran,omitempty"                  jsonschema:"when the latest of them finished"`
	CommitsSince *int     `json:"commits_pushed_since,omitempty" jsonschema:"commits pushed after they ran"`
}

type checkEvidence struct {
	Check    string   `json:"check"              jsonschema:"resolved, duplicate, deprecated or stale"`
	Evidence []string `json:"evidence"           jsonschema:"what the check saw, a line each"`
	AIScore  string   `json:"ai_score,omitempty" jsonschema:"how sure prawn's own judge was that it should close, when it has judged it"`
}

type sameOut struct {
	Count int         `json:"count" jsonschema:"how many open PRs share it, of which the most shared are listed"`
	PRs   []sharedRow `json:"prs"`
}

type sharedRow struct {
	Number int      `json:"number"`
	Title  string   `json:"title"`
	Author string   `json:"author"`
	Status string   `json:"status"`
	Shares []string `json:"shares" jsonschema:"what the two have in common: files, resources, properties with what they are on, or the service"`
}

const (
	sameShown   = 15 // of each kind of same work, the most shared
	eventsShown = 25 // the latest events
)

func (r *registry) get(ctx context.Context, _ *sdk.CallToolRequest, in numberIn) (*sdk.CallToolResult, prDetail, error) {
	snap, err := r.store.get(ctx)
	if err != nil {
		return nil, prDetail{}, err
	}
	p, err := snap.pr(in.Number)
	if err != nil {
		return nil, prDetail{}, err
	}

	return nil, detail(snap, p), nil
}

func (snap *snapshot) pr(n int) (*lib.PR, error) {
	p := snap.byNumber[n]
	if p == nil {
		return nil, fmt.Errorf("prawn has no PR #%d: it holds the PRs of %s open at any point since %s; pr_list finds one by its title", n, snap.data.Repo, snap.data.Since)
	}

	return p, nil
}

func detail(snap *snapshot, p *lib.PR) prDetail {
	d := prDetail{
		prRow: row(snap, p), Created: when(p.Created), Closed: when(p.Closed), MergedBy: p.MergedBy, Draft: p.Draft, Association: strings.ToLower(strings.ReplaceAll(p.Assoc, "_", " ")),
		Milestone: p.Milestone, Size: fmt.Sprintf("+%d −%d in %d files", p.Adds, p.Dels, p.Files), DataSources: p.DataSrcs, Closes: p.LinkedIssues, AI: p.AI,
		Review: reviewDetail{
			Approved: p.Approved(), Decision: strings.ReplaceAll(p.Decision, "_", " "), Approvals: p.Approvals, Rounds: p.Rounds, Reviewers: p.Reviewers,
			ApprovedBy: p.ApprovedBy, FirstResponder: p.FirstResponder,
		},
		Merge:       mergeDetail{Mergeable: p.Mergeable, Behind: p.Behind, BehindSince: when(p.BehindSince)},
		SameWork:    map[string]sameOut{},
		EventsTotal: len(p.Events),
	}
	if p.FirstResponseDays >= 0 {
		fr := days(p.FirstResponseDays)
		d.Review.FirstResponseDays = &fr
	}
	for _, pp := range p.PropsOn {
		d.Properties = append(d.Properties, pp.Name+" on "+pp.On)
	}
	if p.CI != "" {
		d.CIDetail = &ciDetail{State: p.CI, Failing: p.CIFailing, Since: when(p.CIFailingSince), Ran: when(p.CIRan)}
	}
	if t := p.Tests; t != nil {
		d.TestsDetail = &testsDetail{Status: t.Status, Passed: t.Passed, Failed: t.Failed, FailedTests: t.Failing, Ran: when(t.Ran), CommitsSince: t.Since}
	}
	if p.WaitingCycles > 0 {
		d.Waiting = fmt.Sprintf("%.0f days under waiting-response over %d cycles", p.WaitingDays, p.WaitingCycles)
	}

	for _, c := range snap.data.Checks {
		if c.Number == p.Number {
			d.Evidence = append(d.Evidence, checkEvidence{Check: c.Check, Evidence: evidence(c), AIScore: c.Score})
		}
	}

	for _, kind := range lib.SameKinds {
		shared := snap.same.Of(p, kind)
		if len(shared) == 0 {
			continue
		}

		so := sameOut{Count: len(shared)}
		for _, x := range shared[:min(len(shared), sameShown)] {
			so.PRs = append(so.PRs, sharedOf(x))
		}
		d.SameWork[kind] = so
	}

	d.Events = []string{}
	for _, e := range p.Events[max(0, len(p.Events)-eventsShown):] {
		d.Events = append(d.Events, eventLine(e))
	}

	return d
}

func sharedOf(x lib.Shared) sharedRow {
	return sharedRow{Number: x.PR.Number, Title: x.PR.Title, Author: x.PR.Author, Status: x.PR.Status(), Shares: x.On}
}

func eventLine(e lib.Event) string {
	line := when(e.At) + " " + cmp.Or(e.Who, "someone") + " " + e.Kind
	if e.What != "" {
		line += ": " + e.What
	}

	return line
}

// evidence is a check's lines about one candidate, as text.
func evidence(c lib.CheckItem) []string {
	out := make([]string, 0, len(c.Evidence))
	for _, line := range c.Evidence {
		parts := make([]string, 0, len(line))
		for _, b := range line {
			parts = append(parts, b.Text)
		}
		out = append(out, strings.Join(parts, " "))
	}

	return out
}

type eventsIn struct {
	numberIn
	mcpregistry.PageIn
}

type eventsOut struct {
	Number int      `json:"number"`
	Events []string `json:"events" jsonschema:"the latest first, each with when, who and what"`
	mcpregistry.PageOut
}

func (r *registry) events(ctx context.Context, _ *sdk.CallToolRequest, in eventsIn) (*sdk.CallToolResult, eventsOut, error) {
	snap, err := r.store.get(ctx)
	if err != nil {
		return nil, eventsOut{}, err
	}
	p, err := snap.pr(in.Number)
	if err != nil {
		return nil, eventsOut{}, err
	}

	all := make([]string, 0, len(p.Events))
	for _, v := range slices.Backward(p.Events) {
		all = append(all, eventLine(v))
	}
	shown, page := mcpregistry.Page(all, in.PageIn)

	return nil, eventsOut{Number: p.Number, Events: shown, PageOut: page}, nil
}

type sameWorkIn struct {
	numberIn
	Kind string `json:"kind,omitempty" jsonschema:"what is shared: files, resources, properties or service; leave out for all four"`
	mcpregistry.PageIn
}

type sameWorkRow struct {
	sharedRow
	Kind string `json:"kind" jsonschema:"what is shared: files, resources, properties or service"`
}

type sameWorkOut struct {
	Number int           `json:"number"`
	PRs    []sameWorkRow `json:"prs"    jsonschema:"each open PR sharing work with it, once for each kind it shares, the most shared first"`
	mcpregistry.PageOut
}

func (r *registry) sameWork(ctx context.Context, _ *sdk.CallToolRequest, in sameWorkIn) (*sdk.CallToolResult, sameWorkOut, error) {
	snap, err := r.store.get(ctx)
	if err != nil {
		return nil, sameWorkOut{}, err
	}
	p, err := snap.pr(in.Number)
	if err != nil {
		return nil, sameWorkOut{}, err
	}
	if in.Kind != "" && !slices.Contains(lib.SameKinds, in.Kind) {
		return nil, sameWorkOut{}, fmt.Errorf("no kind %q: %s", in.Kind, strings.Join(lib.SameKinds, ", "))
	}

	var all []sameWorkRow
	for _, kind := range lib.SameKinds {
		if in.Kind != "" && kind != in.Kind {
			continue
		}
		for _, x := range snap.same.Of(p, kind) {
			all = append(all, sameWorkRow{sharedRow: sharedOf(x), Kind: kind})
		}
	}
	shown, page := mcpregistry.Page(all, in.PageIn)

	return nil, sameWorkOut{Number: p.Number, PRs: shown, PageOut: page}, nil
}

type statsIn struct {
	filterIn
	From string `json:"from,omitempty" jsonschema:"the period's start, yyyy-mm-dd; 90 days ago unless asked"`
	To   string `json:"to,omitempty"   jsonschema:"the period's end, yyyy-mm-dd; today unless asked"`
	By   string `json:"by,omitempty"   jsonschema:"split the counts by: service, resource, label, author, group, court, kind, or status"`
}

const statsPeriod = 90 * 24 * time.Hour

func (r *registry) stats(ctx context.Context, _ *sdk.CallToolRequest, in statsIn) (*sdk.CallToolResult, lib.Stats, error) {
	snap, err := r.store.get(ctx)
	if err != nil {
		return nil, lib.Stats{}, err
	}
	if in.By != "" && lib.GroupBys[in.By] == nil {
		return nil, lib.Stats{}, fmt.Errorf("no split %q: service, resource, label, author, group, court, kind, or status", in.By)
	}

	now := time.Unix(snap.data.Now, 0).UTC()
	from, err := day(in.From, now.Add(-statsPeriod))
	if err != nil {
		return nil, lib.Stats{}, err
	}
	to, err := day(in.To, now)
	if err != nil {
		return nil, lib.Stats{}, err
	}

	prs := lib.Search(snap.data, snap.same, snap.checks, in.filter(), "")

	return nil, lib.ComputeStats(prs, from.Unix(), to.Add(24*time.Hour-time.Second).Unix(), snap.data.Now, in.By), nil
}

// day reads a yyyy-mm-dd date, or gives the default when there is none.
func day(s string, def time.Time) (time.Time, error) {
	if s == "" {
		return time.Date(def.Year(), def.Month(), def.Day(), 0, 0, 0, 0, time.UTC), nil
	}
	t, err := time.Parse(time.DateOnly, s)
	if err != nil {
		return time.Time{}, fmt.Errorf("%q is not a yyyy-mm-dd date", s)
	}

	return t, nil
}

// freshness says when the data was last synced from github, so an answer can say how current it is.
func freshness(snap *snapshot) string {
	if snap.data.Synced == 0 {
		return "the database has never synced with github"
	}

	return "synced with github " + when(snap.data.Synced) + " UTC"
}

// when is a unix time as a person reads it, "" for none.
func when(t int64) string {
	if t <= 0 {
		return ""
	}

	return time.Unix(t, 0).UTC().Format("2006-01-02 15:04")
}

// days to a tenth, which is all a person reads.
func days(d float64) float64 { return math.Round(d*10) / 10 }

func sortNames() []string {
	names := make([]string, 0, len(lib.Sorts))
	for n := range lib.Sorts {
		names = append(names, n)
	}
	slices.Sort(names)

	return names
}
