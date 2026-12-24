package mcp

import (
	"fmt"
	"slices"
	"strings"

	lib "github.com/katbyte/prawn/lib/explore"
)

// sureScore is how sure an AI has to be that a candidate should close before audit_close calls it a warning rather than a notice.
const sureScore = 0.8

type closeAuditIn struct {
	auditIn
	Check    string  `json:"check,omitempty"     jsonschema:"one check's candidates: resolved, duplicate, deprecated or stale; leave out for all four"`
	Unjudged bool    `json:"unjudged,omitempty"  jsonschema:"only candidates no AI has judged yet"`
	MinScore float64 `json:"min_score,omitempty" jsonschema:"only candidates an AI judged at least this sure, 0 to 1"`
}

func registerCloseAudit(r *registry) {
	addAudit(r, "audit_close", "The open PRs prawn's close commands would close: resolved elsewhere, duplicates, moot because what they change is deprecated, or stale. Each comes with its evidence and how sure an AI was, when one has judged it; one an AI is sure of is a warning. Also verdicts on PRs no check lists any more. They are the candidates prawn close resolved, duplicate, deprecated and stale find.", closeAudit)
}

func closeAudit(in closeAuditIn, snap *snapshot, prs []*lib.PR) *findings {
	f := &findings{}
	if in.Check != "" && !slices.Contains(verdictChecks, in.Check) {
		f.note = fmt.Sprintf("no check %q: resolved, duplicate, deprecated or stale", in.Check)

		return f
	}

	state, note := checksState(snap)
	f.note = note
	if state == running {
		f.note = "the close checks are still running: ask again in a minute or two"

		return f
	}

	inScope := map[int]*lib.PR{}
	for _, p := range prs {
		inScope[p.Number] = p
	}
	questions := map[string]string{}
	for _, sec := range snap.data.CheckSections {
		questions[sec.Check] = sec.Question
	}

	for _, c := range snap.data.Checks {
		p := inScope[c.Number]
		if p == nil || (in.Check != "" && c.Check != in.Check) {
			continue
		}

		score, judged := p.AI[c.Check]
		switch {
		case in.Unjudged && judged, in.MinScore > 0 && (!judged || score < in.MinScore):
			continue
		}

		severity, said := notice, "no AI has judged it yet"
		next := fmt.Sprintf("pr_steps action=close number=%d check=%s, then verdict_record", p.Number, c.Check)
		if judged {
			said = fmt.Sprintf("an AI judged it %.0f%% sure to close", score*100)
			next = fmt.Sprintf("pr_steps action=close number=%d check=%s", p.Number, c.Check)
			if score >= sureScore {
				severity = warning
			}
		}

		found := f.add(severity, c.Check, p, fmt.Sprintf("a %s candidate (%s): %s", c.Check, strings.TrimSuffix(questions[c.Check], "?"), said), next)
		found.Evidence = evidence(c)
	}

	// a verdict on a PR no check lists any more says something that no longer holds; without a checkout, deprecated and resolved's landed class
	// did not look, so their verdicts are left be
	for _, p := range prs {
		for _, check := range verdictChecks {
			if _, judged := p.AI[check]; !judged || slices.Contains(snap.checks[p.Number], check) || (in.Check != "" && check != in.Check) {
				continue
			}
			if !snap.source && (check == "deprecated" || check == "resolved") {
				continue
			}
			f.add(notice, "stale_verdict", p, fmt.Sprintf("an AI verdict says it should close as %s, and the %s check no longer lists it", check, check), fmt.Sprintf("verdict_delete number=%d check=%s", p.Number, check))
		}
	}

	return f
}
