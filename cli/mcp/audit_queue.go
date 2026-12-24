package mcp

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

	lib "github.com/katbyte/prawn/lib/explore"
)

const daySeconds = 24 * 60 * 60

type daysIn struct {
	auditIn
	Days float64 `json:"days,omitempty" jsonschema:"how many days count as too long; each audit says its own default"`
}

type ciAuditIn struct {
	auditIn
	FailingDays float64 `json:"failing_days,omitempty" jsonschema:"how many days of failing ci count as too long, 7 unless asked"`
}

type conflictsAuditIn struct {
	auditIn
	BehindOver int `json:"behind_over,omitempty" jsonschema:"how many commits behind its base a branch may fall before it counts, 200 unless asked"`
}

type sameWorkAuditIn struct {
	auditIn
	Kind string `json:"kind,omitempty" jsonschema:"what is shared: properties or resources (both unless asked), files or service"`
}

func (in sameWorkAuditIn) check() error {
	if in.Kind != "" && sameWorkChecks[in.Kind] == "" {
		return fmt.Errorf("no kind %q: %s", in.Kind, strings.Join(lib.SameKinds, ", "))
	}

	return nil
}

func registerQueueAudits(r *registry) {
	addAudit(r, "audit_unanswered", "Open PRs no maintainer has answered, opened more than 7 days ago (days changes it), oldest first: the ones to review first. Maintainers' own PRs and drafts are left out; a month unanswered is a warning.", func(in daysIn, snap *snapshot, prs []*lib.PR) *findings {
		return unansweredAudit(cmp.Or(in.Days, 7), snap, prs)
	})
	addAudit(r, "audit_maintainer_court", "Open PRs a maintainer has answered that have since waited on the maintainers for more than 14 days (days changes it): a re-review owed after the author pushed or replied. Twice that is a warning.", func(in daysIn, snap *snapshot, prs []*lib.PR) *findings {
		return maintainerCourtAudit(cmp.Or(in.Days, 14), snap, prs)
	})
	addAudit(r, "audit_author_court", "Open PRs waiting on their author that nobody has touched for more than 30 days (days changes it): the ones to nudge, or close as stale.", func(in daysIn, snap *snapshot, prs []*lib.PR) *findings {
		return authorCourtAudit(cmp.Or(in.Days, 30), snap, prs)
	})
	addAudit(r, "audit_approved", "PRs a maintainer approved more than 3 days ago (days changes it) and nobody has merged: ready to merge (a warning) or held, with what holds each (ci, acceptance tests, conflicts).", func(in daysIn, snap *snapshot, prs []*lib.PR) *findings {
		return approvedAudit(cmp.Or(in.Days, 3), snap, prs)
	})
	addAudit(r, "audit_ci", "Open PRs whose ci has failed for more than 7 days (failing_days changes it), is held for a maintainer to approve the run (a warning), or has expired; and acceptance tests that fail, or on an approved PR ran before its latest commits or never ran.", func(in ciAuditIn, snap *snapshot, prs []*lib.PR) *findings {
		return ciAudit(cmp.Or(in.FailingDays, 7), snap, prs)
	})
	addAudit(r, "audit_conflicts", "Open PRs that conflict with their base branch (a warning once approved), or have fallen more than 200 commits behind it (behind_over changes it).", func(in conflictsAuditIn, snap *snapshot, prs []*lib.PR) *findings {
		return conflictsAudit(cmp.Or(in.BehindOver, 200), snap, prs)
	})
	addAudit(r, "audit_labels", "Open PRs missing a label the change calls for: bug or enhancement for its kind, and service/<name> for each service it changes where the repo has that label. pr_steps action=label adds them.", func(_ auditIn, snap *snapshot, prs []*lib.PR) *findings {
		return labelsAudit(snap, prs)
	})
	addAudit(r, "audit_same_work", "Groups of open PRs that change the same thing, the same property of a resource or the same resource unless asked, so the work is done twice or will conflict: the biggest groups first, each named by its oldest PR.", func(in sameWorkAuditIn, snap *snapshot, prs []*lib.PR) *findings {
		return sameWorkAudit(in.Kind, snap, prs)
	})
	addAudit(r, "audit_stale_drafts", "Drafts nobody has touched for more than 90 days (days changes it): ask the author whether they are still on it, or close them.", func(in daysIn, snap *snapshot, prs []*lib.PR) *findings {
		return staleDraftsAudit(cmp.Or(in.Days, 90), snap, prs)
	})
}

func unansweredAudit(limit float64, snap *snapshot, prs []*lib.PR) *findings {
	f := &findings{}
	for _, p := range prs {
		age := p.AgeDays(snap.data.Now)
		if p.Draft || p.FirstResponseDays >= 0 || age <= limit || p.Group == snap.data.MaintainerGroup {
			continue
		}

		severity := notice
		if age > 4*limit {
			severity = warning
		}
		f.add(severity, "unanswered", p, fmt.Sprintf("opened %.0f days ago by @%s and no maintainer has answered it", age, p.Author), fmt.Sprintf("pr_steps action=review number=%d", p.Number))
	}

	return f
}

func maintainerCourtAudit(limit float64, snap *snapshot, prs []*lib.PR) *findings {
	f := &findings{}
	for _, p := range prs {
		court := p.CourtDays(snap.data.Now)
		if p.Draft || p.Court != "maintainer" || p.FirstResponseDays < 0 || court <= limit {
			continue
		}

		severity := notice
		if court > 2*limit {
			severity = warning
		}
		f.add(severity, "maintainer_court", p, fmt.Sprintf("has waited on the maintainers for %.0f days since @%s last moved it", court, p.Author), fmt.Sprintf("pr_steps action=review number=%d", p.Number))
	}

	return f
}

func authorCourtAudit(limit float64, snap *snapshot, prs []*lib.PR) *findings {
	f := &findings{}
	for _, p := range prs {
		idle := p.IdleDays(snap.data.Now)
		if p.Draft || p.Court != "author" || idle <= limit {
			continue
		}

		detail := fmt.Sprintf("waiting on @%s for %.0f days, and untouched for %.0f", p.Author, p.CourtDays(snap.data.Now), idle)
		if slices.Contains(snap.checks[p.Number], "stale") {
			detail += "; the stale check lists it, so audit_close has it too"
		}
		f.add(notice, "author_court", p, detail, fmt.Sprintf("pr_steps action=nudge number=%d", p.Number))
	}

	return f
}

// approvedDays is how long an approved PR has been approved, from the start of its approved spell.
func approvedDays(p *lib.PR, now int64) float64 {
	if !p.Approved() || len(p.Intervals) == 0 {
		return 0
	}

	return float64(now-p.Intervals[len(p.Intervals)-1].Start) / daySeconds
}

// holds is what stops an approved PR being merged, in words; none is ready.
func holds(p *lib.PR) []string {
	var out []string
	switch p.CI {
	case passing:
	case "":
		out = append(out, "no ci results on its head commit")
	default:
		out = append(out, ciWords(p))
	}
	if t := p.Tests; t != nil {
		switch {
		case t.Status == failing:
			out = append(out, fmt.Sprintf("%d acceptance tests failing", t.Failed))
		case t.Since != nil && *t.Since > 0:
			out = append(out, fmt.Sprintf("%d commits pushed after its acceptance tests ran", *t.Since))
		}
	}
	if p.Mergeable == conflicting {
		out = append(out, "it conflicts with its base")
	}

	return out
}

func approvedAudit(limit float64, snap *snapshot, prs []*lib.PR) *findings {
	f := &findings{}
	for _, p := range prs {
		approved := approvedDays(p, snap.data.Now)
		if !p.Approved() || approved <= limit {
			continue
		}

		next := fmt.Sprintf("pr_steps action=merge number=%d", p.Number)
		by := strings.Join(p.ApprovedBy, ", ")
		if held := holds(p); len(held) > 0 {
			f.add(notice, "approved_held", p, fmt.Sprintf("approved by %s %.0f days ago and held: %s", by, approved, strings.Join(held, "; ")), next)

			continue
		}
		f.add(warning, "merge_ready", p, fmt.Sprintf("approved by %s %.0f days ago, ci passing and no conflicts, and not merged", by, approved), next)
	}

	return f
}

func ciAudit(limit float64, snap *snapshot, prs []*lib.PR) *findings {
	f := &findings{}
	now := snap.data.Now
	for _, p := range prs {
		if p.Draft {
			continue
		}

		nudge := fmt.Sprintf("pr_steps action=nudge number=%d", p.Number)
		switch p.CI {
		case failing:
			if since := float64(now-p.CIFailingSince) / daySeconds; p.CIFailingSince > 0 && since > limit {
				f.add(notice, "ci_failing", p, fmt.Sprintf("%s for %.0f days", ciWords(p), since), nudge)
			}
		case "approval":
			f.add(warning, "ci_held", p, "its ci waits for a maintainer to approve the run", "approve the waiting workflow runs at "+p.URL+"/checks")
		case "expired":
			f.add(notice, "ci_expired", p, "github no longer keeps its ci results: a push or a re-run brings them back", nudge)
		}

		t := p.Tests
		switch {
		case t != nil && t.Status == failing:
			f.add(notice, "tests_failing", p, fmt.Sprintf("%d acceptance tests failing (%d passed)", t.Failed, t.Passed), fmt.Sprintf("pr_get number=%d", p.Number))
		case p.Approved() && t != nil && t.Since != nil && *t.Since > 0:
			f.add(warning, "tests_stale", p, fmt.Sprintf("approved, and %d commits were pushed after its acceptance tests ran", *t.Since), "comment /test on "+p.URL)
		case p.Approved() && t == nil:
			f.add(notice, "tests_none", p, "approved, and no acceptance tests have run on it", "comment /test on "+p.URL)
		}
	}

	return f
}

func conflictsAudit(behindOver int, _ *snapshot, prs []*lib.PR) *findings {
	f := &findings{}
	for _, p := range prs {
		if p.Draft {
			continue
		}

		nudge := fmt.Sprintf("pr_steps action=nudge number=%d", p.Number)
		if p.Mergeable == conflicting {
			severity := notice
			if p.Approved() {
				severity = warning
			}
			f.add(severity, "conflicts", p, "it conflicts with its base branch, so it cannot be merged until the author rebases", nudge)
		}
		if p.Behind != nil && *p.Behind > behindOver {
			detail := fmt.Sprintf("%d commits behind its base", *p.Behind)
			if p.BehindSince > 0 {
				detail += ", last caught up " + when(p.BehindSince)
			}
			f.add(notice, "behind", p, detail, nudge)
		}
	}

	return f
}

// kindNeedsNoLabel are the kinds of change that are neither a bug nor an enhancement.
var kindNeedsNoLabel = []string{lib.KindTestFix, lib.KindDocumentation, lib.KindTooling, lib.KindRefactor}

func labelsAudit(snap *snapshot, prs []*lib.PR) *findings {
	f := &findings{}
	for _, p := range prs {
		if p.Draft || p.Change == "" {
			continue
		}

		next := fmt.Sprintf("pr_steps action=label number=%d", p.Number)
		if !slices.Contains(p.Labels, "bug") && !slices.Contains(p.Labels, "enhancement") && !slices.Contains(kindNeedsNoLabel, p.Change) {
			want := "bug or enhancement"
			switch {
			case p.Change == lib.KindBugFix:
				want = "bug"
			case p.Change != lib.KindOther:
				want = "enhancement"
			}
			f.add(notice, "no_kind_label", p, fmt.Sprintf("a %s with no kind label: %s", p.Change, want), next)
		}

		var missing []string
		for _, svc := range p.Services {
			if label := "service/" + svc; slices.Contains(snap.data.Labels, label) && !slices.Contains(p.Labels, label) {
				missing = append(missing, label)
			}
		}
		if len(missing) > 0 {
			f.add(notice, "no_service_label", p, "changes a service it carries no label for: "+strings.Join(missing, ", "), next)
		}
	}

	return f
}

// sameWorkChecks is the check each kind of same work is found as, and sameWorkNouns what a finding calls several of it.
var (
	sameWorkChecks = map[string]string{lib.SameProperties: "same_property", lib.SameResources: "same_resource", lib.SameFiles: "same_file", lib.SameService: "same_service"}
	sameWorkNouns  = map[string]string{lib.SameProperties: "properties", lib.SameResources: "resources", lib.SameFiles: "files", lib.SameService: "services"}
)

// sameWorkShown is how many of the things one set of PRs all change a finding names.
const sameWorkShown = 5

// sameWork is one set of open PRs and every thing of a kind they all change.
type sameWork struct {
	prs []*lib.PR
	on  []string
}

func sameWorkAudit(kind string, snap *snapshot, prs []*lib.PR) *findings {
	f := &findings{}
	kinds := []string{lib.SameProperties, lib.SameResources}
	if kind != "" {
		kinds = []string{kind}
	}

	inScope := map[int]bool{}
	for _, p := range prs {
		inScope[p.Number] = true
	}

	for _, k := range kinds {
		// the same PRs sharing many things are one finding, not one a thing: two PRs that change the same 30 resources are one overlap
		var sets []*sameWork
		byPRs := map[string]*sameWork{}
		for _, g := range snap.same.Groups(k) {
			var in []*lib.PR
			var key strings.Builder
			for _, p := range g.PRs {
				if inScope[p.Number] {
					in = append(in, p)
					fmt.Fprintf(&key, "%d,", p.Number)
				}
			}
			if len(in) < 2 {
				continue
			}

			if set := byPRs[key.String()]; set != nil {
				set.on = append(set.on, g.On)

				continue
			}
			set := &sameWork{prs: in, on: []string{g.On}}
			byPRs[key.String()] = set
			sets = append(sets, set)
		}

		for _, set := range sets {
			nums := make([]string, 0, len(set.prs))
			others := make([]int, 0, len(set.prs)-1)
			for i, p := range set.prs {
				nums = append(nums, fmt.Sprintf("#%d", p.Number))
				if i > 0 {
					others = append(others, p.Number)
				}
			}

			what := set.on[0]
			if n := len(set.on); n > 1 {
				what = fmt.Sprintf("the same %d %s: %s", n, sameWorkNouns[k], strings.Join(set.on[:min(n, sameWorkShown)], ", "))
				if n > sameWorkShown {
					what += fmt.Sprintf(" and %d more", n-sameWorkShown)
				}
			}
			lead := set.prs[0]
			found := f.add(notice, sameWorkChecks[k], lead, fmt.Sprintf("%d open PRs change %s; %s", len(set.prs), what, strings.Join(nums, " ")), fmt.Sprintf("pr_same_work number=%d kind=%s", lead.Number, k))
			found.Others = others
		}
	}

	return f
}

func staleDraftsAudit(limit float64, snap *snapshot, prs []*lib.PR) *findings {
	f := &findings{}
	for _, p := range prs {
		if idle := p.IdleDays(snap.data.Now); p.Draft && idle > limit {
			f.add(notice, "stale_draft", p, fmt.Sprintf("a draft by @%s nobody has touched for %.0f days", p.Author, idle), fmt.Sprintf("pr_steps action=nudge number=%d", p.Number))
		}
	}

	return f
}
