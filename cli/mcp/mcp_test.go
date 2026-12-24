package mcp

import (
	"bytes"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/katbyte/go-kt/mcp/acctest"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/katbyte/prawn/cli"
	lib "github.com/katbyte/prawn/lib/explore"
)

// found is an audit's findings as check:number, sorted.
func found(t *testing.T, answer map[string]any) []string {
	t.Helper()

	rows := acctest.Rows(t, answer["findings"], "findings")
	got := make([]string, 0, len(rows))
	for _, f := range rows {
		got = append(got, fmt.Sprintf("%s:%d", f["check"], acctest.NumOr0(f["number"])))
	}
	slices.Sort(got)

	return got
}

func TestEveryAuditFindsWhatWasPlantedAndNothingElse(t *testing.T) {
	t.Parallel()

	_, want := planted()
	s := session(t, plantedStore(t), everything)

	// a new audit with nothing planted for it fails here, not quietly
	for _, name := range s.ToolNames(t) {
		if strings.HasPrefix(name, "audit_") && name != "audit_all" && want[name] == nil {
			t.Errorf("%s has nothing planted for it", name)
		}
	}

	for _, audit := range slices.Sorted(maps.Keys(want)) {
		got := found(t, s.Call(t, audit, map[string]any{"limit": 1000}))
		plants := slices.Sorted(slices.Values(want[audit]))
		if !slices.Equal(got, plants) {
			t.Errorf("%s found %v, want %v", audit, got, plants)
		}
	}
}

func TestAuditSeverities(t *testing.T) {
	t.Parallel()

	s := session(t, plantedStore(t), everything)
	want := map[string]string{
		"audit_unanswered/unanswered:101": warning, "audit_approved/merge_ready:130": warning, "audit_approved/approved_held:131": notice,
		"audit_ci/ci_held:141": warning, "audit_ci/tests_stale:144": warning, "audit_close/duplicate:190": warning, "audit_close/stale:120": notice,
		"audit_data/sync_stale:0": warning,
	}
	for key, severity := range want {
		audit, plant, _ := strings.Cut(key, "/")
		for _, f := range acctest.Rows(t, s.Call(t, audit, nil)["findings"], "findings") {
			if fmt.Sprintf("%s:%d", f["check"], acctest.NumOr0(f["number"])) == plant && f["severity"] != severity {
				t.Errorf("%s is %v, want %s", key, f["severity"], severity)
			}
		}
	}
}

func TestAuditAllCountsWhatEachAuditFinds(t *testing.T) {
	t.Parallel()

	_, want := planted()
	s := session(t, plantedStore(t), everything)
	out := s.Call(t, "audit_all", nil)

	rows := acctest.Rows(t, out["audits"], "audits")
	if len(rows) == 0 || rows[0]["audit"] != "audit_data" {
		t.Fatalf("audit_all should list audit_data first: %v", rows)
	}

	total := 0
	for _, row := range rows {
		n := acctest.NumOr0(row["critical"]) + acctest.NumOr0(row["warning"]) + acctest.NumOr0(row["notice"])
		total += n
		if audit := acctest.Str(row["audit"]); n != len(want[audit]) {
			t.Errorf("audit_all counts %d for %s, want %d", n, audit, len(want[audit]))
		}
	}
	if sum := acctest.Num(t, out["critical"], "critical") + acctest.Num(t, out["warning"], "warning") + acctest.Num(t, out["notice"], "notice"); sum != total {
		t.Errorf("audit_all's totals come to %d, its audits to %d", sum, total)
	}
	if len(rows) != len(want) {
		t.Errorf("audit_all runs %d audits, want %d", len(rows), len(want))
	}
}

func TestAuditsLookOnlyWhereTheyAreAsked(t *testing.T) {
	t.Parallel()

	s := session(t, plantedStore(t), everything)

	nobody := s.Call(t, "audit_unanswered", map[string]any{"author": []string{"nobody"}})
	if got := found(t, nobody); len(got) > 0 || acctest.Num(t, nobody["checked"], "checked") != 0 {
		t.Errorf("audit_unanswered for nobody found %v over %d PRs", got, acctest.Num(t, nobody["checked"], "checked"))
	}

	network := s.Call(t, "audit_labels", map[string]any{"service": []string{"net"}})
	if got := found(t, network); acctest.Num(t, network["checked"], "checked") != 2 || !slices.Equal(got, []string{"no_kind_label:160", "no_service_label:160"}) {
		t.Errorf("audit_labels for net found %v over %d PRs", got, acctest.Num(t, network["checked"], "checked"))
	}

	// a limit an audit takes moves what it finds
	if got := found(t, s.Call(t, "audit_unanswered", map[string]any{"days": 2})); !slices.Equal(got, []string{"unanswered:101", "unanswered:102"}) {
		t.Errorf("audit_unanswered over 2 days found %v", got)
	}
	if got := found(t, s.Call(t, "audit_conflicts", map[string]any{"behind_over": 10})); !slices.Equal(got, []string{"behind:151", "behind:152", "conflicts:150"}) {
		t.Errorf("audit_conflicts over 10 behind found %v", got)
	}

	if msg := s.CallErr(t, "audit_same_work", map[string]any{"kind": "colours"}); !strings.Contains(msg, "colours") {
		t.Errorf("an unknown kind said %q", msg)
	}
}

func TestEveryListPagesTheSameWay(t *testing.T) {
	t.Parallel()

	s := session(t, plantedStore(t), everything)

	first := s.Call(t, "audit_ci", map[string]any{"limit": 2})
	if len(acctest.Rows(t, first["findings"], "findings")) != 2 || acctest.Num(t, first["total"], "total") != 6 || acctest.Num(t, first["next_offset"], "next_offset") != 2 {
		t.Errorf("audit_ci's first page of 2 = %v", first)
	}
	if by := acctest.Object(t, first["by_check"], "by_check"); len(by) != 6 {
		t.Errorf("by_check counts the page, not every finding: %v", by)
	}
	last := s.Call(t, "audit_ci", map[string]any{"limit": 2, "offset": 4})
	if len(acctest.Rows(t, last["findings"], "findings")) != 2 || last["next_offset"] != nil {
		t.Errorf("audit_ci's last page = %v", last)
	}

	prs := s.Call(t, "pr_list", map[string]any{"limit": 5})
	if len(acctest.Rows(t, prs["prs"], "prs")) != 5 || acctest.Num(t, prs["next_offset"], "next_offset") != 5 || acctest.Num(t, prs["total"], "total") < 30 {
		t.Errorf("pr_list's first page of 5 = %v", prs)
	}
}

func TestAVerdictIsRecordedReplacedAndRemoved(t *testing.T) {
	t.Parallel()

	s := session(t, plantedStore(t), everything)
	verdicts := func() []map[string]any {
		return acctest.Rows(t, s.Call(t, "verdict_list", nil)["verdicts"], "verdicts")
	}
	record := map[string]any{"number": 190, "check": "duplicate", "confidence": 0.9, "reason": "it does what #170 does", "dry_run": true}

	if dry := s.Call(t, "verdict_record", record); !acctest.IsBool(dry["dry_run"], true) || len(verdicts()) != 0 {
		t.Fatalf("a dry run recorded something: %v", dry)
	}

	delete(record, "dry_run")
	first := s.Call(t, "verdict_record", record)
	if got := acctest.Object(t, first["recorded"], "recorded"); got["confidence"] != 0.9 || first["replaced"] != nil {
		t.Errorf("recording = %v", first)
	}
	if rows := verdicts(); len(rows) != 1 || !strings.HasPrefix(acctest.Str(rows[0]["by"]), "mcp") {
		t.Errorf("verdict_list after recording = %v", rows)
	}

	record["confidence"] = 0.4
	if again := s.Call(t, "verdict_record", record); acctest.Object(t, again["replaced"], "replaced")["confidence"] != 0.9 {
		t.Errorf("recording again should say what it replaced: %v", again)
	}

	for what, args := range map[string]map[string]any{
		"no reason":         {"number": 190, "check": "duplicate", "confidence": 0.5},
		"not a candidate":   {"number": 101, "check": "duplicate", "confidence": 0.5, "reason": "x"},
		"no such check":     {"number": 190, "check": "tidy", "confidence": 0.5, "reason": "x"},
		"too sure":          {"number": 190, "check": "duplicate", "confidence": 2, "reason": "x"},
		"a merged PR":       {"number": 199, "check": "duplicate", "confidence": 0.5, "reason": "x"},
		"a PR prawn lacks:": {"number": 9999, "check": "duplicate", "confidence": 0.5, "reason": "x"},
	} {
		if msg := s.CallErr(t, "verdict_record", args); msg == "" {
			t.Errorf("%s was recorded", what)
		}
	}

	held := s.Call(t, "verdict_delete", map[string]any{"number": 190, "check": "duplicate"})
	if !acctest.IsBool(held["removed"], false) || held["would_go"] == nil || len(verdicts()) != 1 {
		t.Errorf("a delete without confirm = %v", held)
	}
	if gone := s.Call(t, "verdict_delete", map[string]any{"number": 190, "check": "duplicate", "confirm": true}); !acctest.IsBool(gone["removed"], true) || len(verdicts()) != 0 {
		t.Errorf("a delete with confirm = %v", gone)
	}
	if none := s.Call(t, "verdict_delete", map[string]any{"number": 190, "check": "duplicate", "confirm": true}); !acctest.IsBool(none["removed"], false) {
		t.Errorf("deleting what is not there = %v", none)
	}
}

func TestEveryToolAnswers(t *testing.T) {
	t.Parallel()

	_, want := planted()
	s := session(t, plantedStore(t), everything)

	calls := map[string]map[string]any{
		"server_info":    nil,
		"pr_list":        {"service": []string{"network"}},
		"pr_get":         {"number": 101},
		"pr_events":      {"number": 101},
		"pr_same_work":   {"number": 170, "kind": "properties"},
		"pr_stats":       {"by": "author"},
		"pr_steps":       {"action": "close", "number": 190},
		"audit_all":      nil,
		"verdict_list":   nil,
		"verdict_record": {"number": 120, "check": "stale", "confidence": 0.6, "reason": "it has sat 45 days on its author", "dry_run": true},
		"verdict_delete": {"number": 120, "check": "stale"},
	}
	for audit := range want {
		calls[audit] = nil
	}
	for _, name := range slices.Sorted(maps.Keys(calls)) {
		s.Call(t, name, calls[name])
	}
	for _, a := range actions {
		if steps := acctest.Str(s.Call(t, "pr_steps", map[string]any{"action": a.name, "number": 190})["steps"]); !strings.Contains(steps, "#190") {
			t.Errorf("pr_steps action=%s does not name the PR: %s", a.name, steps)
		}
	}

	never, onlyFailed, err := s.Uncovered()
	if err != nil {
		t.Fatal(err)
	}
	if len(never)+len(onlyFailed) > 0 {
		t.Errorf("never called: %v; only failed: %v", never, onlyFailed)
	}
}

func TestServerInfo(t *testing.T) {
	t.Parallel()

	data, _ := planted()
	s := session(t, plantedStore(t), everything)
	out := s.Call(t, "server_info", nil)

	prs := acctest.Object(t, out["prs"], "prs")
	if out["repo"] != "owner/repo" || out["since"] != "2026-01-01" || acctest.NumOr0(prs["total"]) != len(data.PRs) || acctest.NumOr0(prs["merged"]) != 1 {
		t.Errorf("server_info = %v", out)
	}
	if out["checks"] != "done" || !acctest.IsBool(out["writes"], true) || out["caller"] != "local" {
		t.Errorf("server_info's checks, writes and caller = %v %v %v", out["checks"], out["writes"], out["caller"])
	}
	if tools := acctest.Strs(t, out["tools"], "tools"); !slices.Contains(tools, "verdict_record") || !slices.Contains(tools, "audit_all") {
		t.Errorf("server_info's tools = %v", tools)
	}
}

func TestReadOnlyUntilWritesAreEnabled(t *testing.T) {
	t.Parallel()

	reads := register(t, Options{})
	if slices.Contains(reads, "verdict_record") || slices.Contains(reads, "verdict_delete") || !slices.Contains(reads, "verdict_list") {
		t.Errorf("with no settings the tools are %v", reads)
	}

	all := register(t, Options{EnableWrite: true})
	if !slices.Contains(all, "verdict_record") || !slices.Contains(all, "verdict_delete") || len(all) != len(reads)+2 {
		t.Errorf("with --enable-write the tools are %v", all)
	}

	if msg := refused(t, Options{Ask: true}); !strings.Contains(msg, "--enable-write") {
		t.Errorf("--ask alone said %q", msg)
	}
}

func TestToolsetsHoldEveryToolOnce(t *testing.T) {
	t.Parallel()

	in := map[string][]string{}
	for set, names := range Toolsets {
		for _, name := range names {
			in[name] = append(in[name], set)
		}
	}

	all := register(t, everything)
	for _, name := range all {
		if len(in[name]) != 1 {
			t.Errorf("%s is in the toolsets %v, want exactly one", name, in[name])
		}
	}
	for name := range in {
		if !slices.Contains(all, name) {
			t.Errorf("the toolsets name %s, which is no tool", name)
		}
	}
	if !slices.Equal(slices.Sorted(maps.Keys(Toolsets)), slices.Sorted(slices.Values(ToolsetOrder))) {
		t.Errorf("ToolsetOrder %v is not the toolsets %v", ToolsetOrder, slices.Sorted(maps.Keys(Toolsets)))
	}
}

func TestToolsAreChosenByToolsetAndName(t *testing.T) {
	t.Parallel()

	audits := register(t, Options{Toolsets: []string{"audits"}})
	for _, name := range audits {
		if !slices.Contains(Toolsets["audits"], name) && !slices.Contains(Toolsets["core"], name) {
			t.Errorf("--toolsets audits loaded %s", name)
		}
	}

	if denied := register(t, Options{Deny: []string{"audit_*"}}); slices.ContainsFunc(denied, func(n string) bool { return strings.HasPrefix(n, "audit_") }) {
		t.Errorf("--deny-tools audit_* left %v", denied)
	}

	essential := register(t, Options{Allow: []string{"essential"}})
	for _, name := range EssentialTools {
		if !slices.Contains(essential, name) {
			t.Errorf("--allow-tools essential left out %s: %v", name, essential)
		}
	}
	if slices.Contains(essential, "pr_events") {
		t.Errorf("--allow-tools essential loaded more than the essentials: %v", essential)
	}

	for _, bad := range []Options{{Toolsets: []string{"nope"}}, {Allow: []string{"pr_nope"}}} {
		refused(t, bad)
	}
}

func TestSchemasBuild(t *testing.T) {
	t.Parallel()

	if err := described().CheckSchemas(); err != nil {
		t.Fatal(err)
	}
}

func TestEveryToolAndArgumentSaysWhatItIs(t *testing.T) {
	t.Parallel()

	s := session(t, plantedStore(t), everything)
	res, err := s.Session.ListTools(s.Ctx, nil)
	if err != nil {
		t.Fatal(err)
	}

	for _, tool := range res.Tools {
		if len(tool.Description) < 40 {
			t.Errorf("%s says too little of itself: %q", tool.Name, tool.Description)
		}
		schema, ok := tool.InputSchema.(map[string]any)
		if !ok {
			t.Fatalf("%s's arguments are %T", tool.Name, tool.InputSchema)
		}
		props, ok := schema["properties"].(map[string]any)
		if !ok {
			continue
		}
		for arg, p := range props {
			if prop, ok := p.(map[string]any); !ok || acctest.Str(prop["description"]) == "" {
				t.Errorf("%s's %s says nothing of itself", tool.Name, arg)
			}
		}

		readOnly := tool.Annotations != nil && tool.Annotations.ReadOnlyHint
		if writes := tool.Name == "verdict_record" || tool.Name == "verdict_delete"; readOnly == writes {
			t.Errorf("%s says it only reads: %v", tool.Name, readOnly)
		}
	}
}

func TestInstructionsNameOnlyTheToolsLoaded(t *testing.T) {
	t.Parallel()

	few := strings.Join(instructions("owner/repo", []string{"server_info", "pr_get"}), "\n")
	for _, name := range []string{"pr_steps", "verdict_record", "audit_all", "pr_list"} {
		if strings.Contains(few, name) {
			t.Errorf("the instructions name %s, which is not loaded:\n%s", name, few)
		}
	}

	all := strings.Join(instructions("owner/repo", register(t, everything)), "\n")
	for _, name := range []string{"pr_steps", "verdict_record", "audit_all", "pr_list", "owner/repo"} {
		if !strings.Contains(all, name) {
			t.Errorf("the instructions leave out %s:\n%s", name, all)
		}
	}
}

func TestChecksStillRunningAreSaid(t *testing.T) {
	t.Parallel()

	data, _ := planted()
	data.Checks = nil
	s := session(t, preloaded(t, data, false, true), everything)

	if note := acctest.Str(s.Call(t, "audit_close", nil)["note"]); note == "" {
		t.Error("audit_close says nothing of the checks still running")
	}
	if got := found(t, s.Call(t, "audit_data", nil)); !slices.Contains(got, "checks_running:0") || slices.Contains(got, "no_checkout:0") {
		t.Errorf("audit_data with the checks running and a checkout found %v", got)
	}
}

func TestSecretsAreNeverShown(t *testing.T) {
	const secret, clientSecret = "a-signing-secret-of-forty-characters-xyz", "the-oauth-apps-own-secret-value" //nolint:gosec // made up, for the test to look for
	t.Setenv("PRAWN_GROUP_"+strings.ToUpper(cli.MaintainersGroup()), "kt")

	data := &lib.Data{Repo: "owner/repo"}
	st := preloaded(t, data, true, true)
	f := st.f
	f.Cmd.Since = "2026-01-01"
	f.Cmd.MCP = cli.FlagsMCP{Listen: "8766", URL: "https://prawn.example.com", ClientID: "app-id", ClientSecret: clientSecret, Secret: secret}

	var out bytes.Buffer
	if err := info(t.Context(), f, &out); err != nil {
		t.Fatal(err)
	}
	if text := out.String(); strings.Contains(text, secret) || strings.Contains(text, clientSecret) || !strings.Contains(text, "prawn.example.com/mcp") {
		t.Errorf("prawn mcp info printed:\n%s", text)
	}

	f.Cmd.MCP.Secret = "short-" + clientSecret[:10]
	if _, _, err := httpSettings(f); err == nil || strings.Contains(err.Error(), f.Cmd.MCP.Secret) {
		t.Errorf("a short secret said %v", err)
	}
	f.Cmd.MCP.ClientSecret = ""
	if _, _, err := httpSettings(f); err == nil || !strings.Contains(err.Error(), "PRAWN_MCP_GITHUB_CLIENT_SECRET") {
		t.Errorf("a missing client secret said %v", err)
	}
}

func TestToolsListsWhatLoads(t *testing.T) {
	t.Parallel()

	var out bytes.Buffer
	if err := listTools(&out, Options{}, false); err != nil {
		t.Fatal(err)
	}
	if text := out.String(); !strings.Contains(text, "audit_close") || strings.Contains(text, "verdict_record") {
		t.Errorf("prawn mcp tools printed:\n%s", text)
	}

	out.Reset()
	if err := listTools(&out, everything, true); err != nil {
		t.Fatal(err)
	}
	if names := strings.Fields(out.String()); len(names) != len(register(t, everything)) {
		t.Errorf("prawn mcp tools -q printed %v", names)
	}
}

// the client the tests use waits for nothing: a store still on its first build answers once it is done
func TestAnswersWaitForTheFirstBuild(t *testing.T) {
	t.Parallel()

	data, _ := planted()
	st := preloaded(t, data, true, true)
	st.ready = make(chan struct{})
	st.cur = nil
	s := session(t, st, everything)

	go func() {
		time.Sleep(50 * time.Millisecond)
		st.mu.Lock()
		st.cur = newSnapshot(data, true, true)
		st.mu.Unlock()
		close(st.ready)
	}()

	if res, err := s.Session.CallTool(s.Ctx, &sdk.CallToolParams{Name: "pr_get", Arguments: map[string]any{"number": 101}}); err != nil || res.IsError {
		t.Errorf("pr_get during the first build: %v %v", err, res)
	}
}

func TestTheSamePRsSharingManyThingsAreOneFinding(t *testing.T) {
	t.Parallel()

	s := session(t, plantedStore(t), everything)
	rows := acctest.Rows(t, s.Call(t, "audit_same_work", map[string]any{"kind": "resources"})["findings"], "findings")
	if len(rows) != 1 || !strings.Contains(acctest.Str(rows[0]["detail"]), "the same 2 resources: azurerm_a, azurerm_b") {
		t.Errorf("two PRs sharing two resources = %v", rows)
	}
}
