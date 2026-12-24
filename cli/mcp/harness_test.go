package mcp

import (
	"context"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/katbyte/go-kt/mcp/acctest"
	mcpregistry "github.com/katbyte/go-kt/mcp/registry"
	"github.com/katbyte/go-kt/mcp/server"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/katbyte/prawn/cli"
	lib "github.com/katbyte/prawn/lib/explore"
)

// The tools end to end over an in-memory client, against PRs held in memory: what each tool answers of them, with no GitHub and, but for the
// verdicts, no database.

// everything is the options that load every tool.
var everything = Options{EnableWrite: true, Toolsets: []string{mcpregistry.All}}

// preloaded is a store already holding a build of the data, with a fresh database beside it for the verdicts.
func preloaded(t *testing.T, data *lib.Data, checked, source bool) *store {
	t.Helper()

	f := &cli.FlagData{DBPath: filepath.Join(t.TempDir(), "prs.db")}
	f.GH.Repo = data.Repo
	d, err := f.OpenDB()
	if err != nil {
		t.Fatal(err)
	}
	_ = d.Close()

	st := &store{f: f, ready: make(chan struct{}), cur: newSnapshot(data, checked, source)}
	close(st.ready)

	return st
}

// testServer is prawn mcp over a few PRs held in memory.
func testServer(t *testing.T, prs []lib.PR) *sdk.Server {
	t.Helper()

	data := &lib.Data{Repo: "owner/repo", Since: "2026-01-01", Now: time.Now().Unix(), Synced: time.Now().Unix(), PRs: prs}
	srv, _, err := newServer(preloaded(t, data, true, true), data.Repo, everything)
	if err != nil {
		t.Fatal(err)
	}

	return srv
}

// session is a client connected to a server over the store, with the options given, closed when the test ends.
func session(t *testing.T, st *store, opts Options) *acctest.Suite {
	t.Helper()

	srv, _, err := newServer(st, "owner/repo", opts)
	if err != nil {
		t.Fatal(err)
	}

	return connect(t, srv)
}

func connect(t *testing.T, srv *sdk.Server) *acctest.Suite {
	t.Helper()

	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)

	suite, err := acctest.Connect(ctx, srv)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = suite.Session.Close() })

	return suite
}

// register is the names RegisterAll registers for the options.
func register(t *testing.T, opts Options) []string {
	t.Helper()

	names, err := RegisterAll(sdk.NewServer(&sdk.Implementation{Name: "t", Version: "0"}, &sdk.ServerOptions{Capabilities: server.FixedTools()}), nil, opts)
	if err != nil {
		t.Fatal(err)
	}

	return names
}

// refused is what RegisterAll refuses the options with.
func refused(t *testing.T, opts Options) string {
	t.Helper()

	_, err := RegisterAll(sdk.NewServer(&sdk.Implementation{Name: "t", Version: "0"}, &sdk.ServerOptions{Capabilities: server.FixedTools()}), nil, opts)
	if err == nil {
		t.Errorf("%+v was accepted", opts)

		return ""
	}

	return err.Error()
}

// The planted queue: every thing an audit finds, planted once, beside one that looks like it and is fine. A test fails when a plant is missed or
// something unplanted is found (TestEveryAuditFindsWhatWasPlantedAndNothingElse).

const plantedNow = int64(1_796_000_000) // 2026-11-30, the queue's today

func ago(days float64) int64 { return plantedNow - int64(days*daySeconds) }

func approvedFor(days float64) []lib.Interval {
	return []lib.Interval{{Start: ago(days), State: lib.StateApproved}}
}

// plantedPR is an open PR that no audit has anything to say about, changed by the plant.
//
//go:fix inline
func plantedPR(n int, plant func(*lib.PR)) lib.PR {
	p := lib.PR{
		Number: n, Title: "a PR", Author: "someone", Group: "community", Assoc: "CONTRIBUTOR", State: "open", Created: ago(10), Updated: ago(1),
		LastActivity: ago(1), FirstResponseDays: 1, Court: "maintainer", CourtSince: ago(2), CI: "passing", Mergeable: "mergeable", Effort: 2,
		URL: "https://github.com/owner/repo/pull/" + strconv.Itoa(n),
	}
	if plant != nil {
		plant(&p)
	}

	return p
}

// planted is the queue with every plant and look-alike in it, and the findings each audit is meant to make of it, as check:number.
func planted() (data *lib.Data, want map[string][]string) {
	prs := []lib.PR{
		// unanswered for 40 days; one only 3 days old, and a maintainer's own
		plantedPR(101, func(p *lib.PR) { p.Created, p.FirstResponseDays, p.CourtSince = ago(40), -1, ago(40) }),
		plantedPR(102, func(p *lib.PR) { p.Created, p.FirstResponseDays = ago(3), -1 }),
		plantedPR(103, func(p *lib.PR) { p.Created, p.FirstResponseDays, p.Group = ago(40), -1, "members" }),

		// waiting on the maintainers 20 days since they last answered; one only 5
		plantedPR(110, func(p *lib.PR) { p.CourtSince = ago(20) }),
		plantedPR(111, func(p *lib.PR) { p.CourtSince = ago(5) }),

		// waiting on its author, untouched 45 days and a stale candidate; one untouched 10
		plantedPR(120, func(p *lib.PR) { p.Court, p.CourtSince, p.LastActivity = "author", ago(45), ago(45) }),
		plantedPR(121, func(p *lib.PR) { p.Court, p.CourtSince, p.LastActivity = "author", ago(10), ago(10) }),

		// approved 5 days and ready; approved 5 days and held by failing ci; approved only a day
		plantedPR(130, func(p *lib.PR) {
			p.Intervals, p.ApprovedBy, p.Tests = approvedFor(5), []string{"kt"}, &lib.Tests{Status: "passing", Passed: 3, Since: new(0)}
		}),
		plantedPR(131, func(p *lib.PR) {
			p.Intervals, p.ApprovedBy, p.CI, p.Tests = approvedFor(5), []string{"kt"}, "failing", &lib.Tests{Status: "passing", Passed: 3, Since: new(0)}
		}),
		plantedPR(132, func(p *lib.PR) {
			p.Intervals, p.ApprovedBy, p.Tests = approvedFor(1), []string{"kt"}, &lib.Tests{Status: "passing", Passed: 3, Since: new(0)}
		}),

		// ci failing 10 days, held for approval, expired; tests failing; approved with tests run before its last pushes; ci failing only 2 days;
		// approved with no tests run
		plantedPR(140, func(p *lib.PR) { p.CI, p.CIFailingSince, p.CIFailing = "failing", ago(10), []string{"lint"} }),
		plantedPR(141, func(p *lib.PR) { p.CI = "approval" }),
		plantedPR(142, func(p *lib.PR) { p.CI = "expired" }),
		plantedPR(143, func(p *lib.PR) { p.Tests = &lib.Tests{Status: "failing", Failed: 2, Passed: 5} }),
		plantedPR(144, func(p *lib.PR) {
			p.Intervals, p.ApprovedBy, p.Tests = approvedFor(1), []string{"kt"}, &lib.Tests{Status: "passing", Passed: 3, Since: new(3)}
		}),
		plantedPR(145, func(p *lib.PR) { p.CI, p.CIFailingSince = "failing", ago(2) }),
		plantedPR(146, func(p *lib.PR) { p.Intervals, p.ApprovedBy = approvedFor(1), []string{"kt"} }),

		// conflicting; 500 commits behind; only 50 behind
		plantedPR(150, func(p *lib.PR) { p.Mergeable = "conflicting" }),
		plantedPR(151, func(p *lib.PR) { p.Behind = new(500) }),
		plantedPR(152, func(p *lib.PR) { p.Behind = new(50) }),

		// a property added with no kind label and no service label; a test fix with its service label
		plantedPR(160, func(p *lib.PR) { p.Change, p.Services = lib.KindPropAdded, []string{"network"} }),
		plantedPR(161, func(p *lib.PR) {
			p.Change, p.Services, p.Labels = lib.KindTestFix, []string{"network"}, []string{"service/network"}
		}),

		// two PRs changing zones on one resource; one changing zones on another
		plantedPR(170, func(p *lib.PR) { p.Created, p.PropsOn = ago(20), []lib.Prop{{Name: "zones", On: "azurerm_thing"}} }),
		plantedPR(171, func(p *lib.PR) { p.PropsOn = []lib.Prop{{Name: "zones", On: "azurerm_thing"}} }),
		plantedPR(172, func(p *lib.PR) { p.PropsOn = []lib.Prop{{Name: "zones", On: "azurerm_other"}} }),

		// two PRs changing the same two resources, which is one overlap, not two
		plantedPR(175, func(p *lib.PR) { p.Created, p.Resources = ago(30), []string{"azurerm_a", "azurerm_b"} }),
		plantedPR(176, func(p *lib.PR) { p.Resources = []string{"azurerm_a", "azurerm_b"} }),

		// a draft untouched 100 days; one untouched 10
		plantedPR(180, func(p *lib.PR) { p.Draft, p.LastActivity = true, ago(100) }),
		plantedPR(181, func(p *lib.PR) { p.Draft, p.LastActivity = true, ago(10) }),

		// a duplicate an AI is sure of; a verdict on a PR no check lists any more; one on a check that needs the checkout there is not
		plantedPR(190, func(p *lib.PR) { p.AI = map[string]float64{"duplicate": 0.9} }),
		plantedPR(191, func(p *lib.PR) { p.AI = map[string]float64{"stale": 0.7} }),
		plantedPR(192, func(p *lib.PR) { p.AI = map[string]float64{"resolved": 0.6} }),

		// merged: no audit looks at it
		plantedPR(199, func(p *lib.PR) { p.State, p.Created, p.FirstResponseDays, p.Court = "merged", ago(400), -1, "" }),
	}

	data = &lib.Data{
		Repo: "owner/repo", Since: "2026-01-01", Now: plantedNow, Synced: time.Now().Add(-30 * time.Hour).Unix(), MaintainerGroup: "members",
		Labels: []string{"bug", "enhancement", "service/network"}, PRs: prs,
		Checks: []lib.CheckItem{
			{Check: "duplicate", Number: 190, Evidence: [][]lib.CheckBit{{{Text: "the same as #170"}}}},
			{Check: "stale", Number: 120, Evidence: [][]lib.CheckBit{{{Text: "45 days idle"}}}},
		},
		CheckSections: []lib.CheckSection{{Check: "duplicate", Question: "does another PR do this?"}, {Check: "stale", Question: "has it gone quiet?"}},
	}

	return data, map[string][]string{
		"audit_unanswered":       {"unanswered:101"},
		"audit_maintainer_court": {"maintainer_court:110"},
		"audit_author_court":     {"author_court:120"},
		"audit_approved":         {"merge_ready:130", "approved_held:131"},
		"audit_ci":               {"ci_failing:140", "ci_held:141", "ci_expired:142", "tests_failing:143", "tests_stale:144", "tests_none:146"},
		"audit_conflicts":        {"conflicts:150", "behind:151"},
		"audit_labels":           {"no_kind_label:160", "no_service_label:160"},
		"audit_same_work":        {"same_property:170", "same_resource:175"},
		"audit_stale_drafts":     {"stale_draft:180"},
		"audit_close":            {"duplicate:190", "stale:120", "stale_verdict:191"},
		"audit_data":             {"sync_stale:0", "no_checkout:0", "diff_unread:0"},
	}
}

// plantedStore is the planted queue, its checks run and with no provider checkout.
func plantedStore(t *testing.T) *store {
	t.Helper()

	data, _ := planted()

	return preloaded(t, data, true, false)
}
