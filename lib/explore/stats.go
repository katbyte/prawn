package explore

import (
	"cmp"
	"maps"
	"slices"
	"time"
)

// Stats is the numbers behind the trends, people and services tabs, for a set of PRs and a period.
type Stats struct {
	From   string       `json:"from"             jsonschema:"the period's first day, yyyy-mm-dd"`
	To     string       `json:"to"               jsonschema:"the period's last day, yyyy-mm-dd"`
	PRs    int          `json:"prs"              jsonschema:"how many PRs match, whatever their dates"`
	Open   OpenStats    `json:"open"             jsonschema:"the open PRs as they stand today"`
	Period PeriodStats  `json:"period"           jsonschema:"what happened in the period"`
	Months []MonthStats `json:"months"           jsonschema:"the period month by month"`
	Groups []GroupStats `json:"groups,omitempty" jsonschema:"the same split by what by names, the most open first"`
	By     string       `json:"by,omitempty"     jsonschema:"what groups splits by"`
}

// OpenStats is the open PRs as they stand today.
type OpenStats struct {
	Count          int            `json:"count"            jsonschema:"how many are open"`
	ByStatus       map[string]int `json:"by_status"        jsonschema:"how many are draft, awaiting, waiting, approved and blocked"`
	ByCourt        map[string]int `json:"by_court"         jsonschema:"how many wait on a maintainer, and on their author"`
	MedianAgeDays  float64        `json:"median_age_days"  jsonschema:"the median days since they were opened"`
	MedianIdleDays float64        `json:"median_idle_days" jsonschema:"the median days since anyone did anything on them"`
	NeverAnswered  int            `json:"never_answered"   jsonschema:"how many no maintainer has responded to at all"`
}

// PeriodStats is what happened in the period.
type PeriodStats struct {
	Opened                  int     `json:"opened"`
	Merged                  int     `json:"merged"`
	Closed                  int     `json:"closed"                     jsonschema:"closed without merging"`
	MedianFirstResponseDays float64 `json:"median_first_response_days" jsonschema:"the median days to a first maintainer response, of those opened in the period and answered"`
	MedianDaysToMerge       float64 `json:"median_days_to_merge"       jsonschema:"the median days from opening to merging, of those merged in the period"`
}

// MonthStats is one calendar month of the period.
type MonthStats struct {
	Month     string `json:"month"       jsonschema:"yyyy-mm"`
	Opened    int    `json:"opened"`
	Merged    int    `json:"merged"`
	Closed    int    `json:"closed"      jsonschema:"closed without merging"`
	OpenAtEnd int    `json:"open_at_end" jsonschema:"how many were open as the month ended"`
}

// GroupStats is one service, author, label… of the set.
type GroupStats struct {
	Name              string  `json:"name"                 jsonschema:"the service, author, label or other value it is"`
	Open              int     `json:"open"                 jsonschema:"how many of its PRs are open today"`
	Opened            int     `json:"opened"               jsonschema:"opened in the period"`
	Merged            int     `json:"merged"               jsonschema:"merged in the period"`
	Closed            int     `json:"closed"               jsonschema:"closed without merging in the period"`
	MedianDaysToMerge float64 `json:"median_days_to_merge" jsonschema:"the median days from opening to merging, of those merged in the period"`
}

// GroupBys are what Stats can split the set by; a PR in several services or with several labels counts in each.
var GroupBys = map[string]func(p *PR) []string{
	"service":  func(p *PR) []string { return orNone(p.Services, "no service") },
	"resource": func(p *PR) []string { return orNone(p.Resources, "no resource") },
	"label":    func(p *PR) []string { return orNone(p.Labels, "no label") },
	"author":   func(p *PR) []string { return []string{p.Author} },
	"group":    func(p *PR) []string { return []string{p.Group} },
	"court":    func(p *PR) []string { return []string{cmp.Or(p.Court, "not open")} },
	"kind":     func(p *PR) []string { return []string{cmp.Or(p.Change, "unknown")} },
	"status":   func(p *PR) []string { return []string{p.Status()} },
}

// groupsShown is how many groups an answer lists, the busiest first.
const groupsShown = 40

// ComputeStats counts a set of PRs over a period (unix seconds, inclusive), split by a GroupBys key when by names one.
func ComputeStats(prs []*PR, from, to, now int64, by string) Stats {
	s := Stats{From: date(from), To: date(to), PRs: len(prs), By: by}
	s.Open.ByStatus, s.Open.ByCourt = map[string]int{}, map[string]int{}
	in := func(t int64) bool { return t >= from && t <= to }

	var ages, idles, responses, merges []float64
	for _, p := range prs {
		if p.State == stateOpen {
			s.Open.Count++
			s.Open.ByStatus[p.Status()]++
			s.Open.ByCourt[p.Court]++
			ages = append(ages, p.AgeDays(now))
			idles = append(idles, p.IdleDays(now))
			if p.FirstResponseDays < 0 {
				s.Open.NeverAnswered++
			}
		}

		if in(p.Created) {
			s.Period.Opened++
			if p.FirstResponseDays >= 0 {
				responses = append(responses, p.FirstResponseDays)
			}
		}
		switch {
		case p.State == stateMerged && in(p.Merged):
			s.Period.Merged++
			merges = append(merges, p.ResolveDays)
		case p.State == stateClosed && in(p.Closed):
			s.Period.Closed++
		}
	}
	s.Open.MedianAgeDays, s.Open.MedianIdleDays = median(ages), median(idles)
	s.Period.MedianFirstResponseDays, s.Period.MedianDaysToMerge = median(responses), median(merges)
	s.Months = months(prs, from, to)

	if key := GroupBys[by]; key != nil {
		s.Groups = groups(prs, key, in)
	}
	return s
}

// months is the period month by month: what opened, merged and closed in each, and how many were open at its end.
func months(prs []*PR, from, to int64) []MonthStats {
	var out []MonthStats
	start := time.Unix(from, 0).UTC()
	for m := time.Date(start.Year(), start.Month(), 1, 0, 0, 0, 0, time.UTC); m.Unix() <= to; m = m.AddDate(0, 1, 0) {
		startSec, endSec := m.Unix(), m.AddDate(0, 1, 0).Unix()-1
		ms := MonthStats{Month: m.Format("2006-01")}
		for _, p := range prs {
			if p.Created >= startSec && p.Created <= endSec {
				ms.Opened++
			}
			switch {
			case p.State == stateMerged && p.Merged >= startSec && p.Merged <= endSec:
				ms.Merged++
			case p.State == stateClosed && p.Closed >= startSec && p.Closed <= endSec:
				ms.Closed++
			}
			if p.Created <= endSec && (p.Closed == 0 || p.Closed > endSec) {
				ms.OpenAtEnd++
			}
		}
		out = append(out, ms)
	}
	return out
}

func groups(prs []*PR, key func(p *PR) []string, in func(int64) bool) []GroupStats {
	by := map[string]*GroupStats{}
	merges := map[string][]float64{}
	for _, p := range prs {
		for _, name := range key(p) {
			g := by[name]
			if g == nil {
				g = &GroupStats{Name: name}
				by[name] = g
			}

			if p.State == stateOpen {
				g.Open++
			}
			if in(p.Created) {
				g.Opened++
			}
			switch {
			case p.State == stateMerged && in(p.Merged):
				g.Merged++
				merges[name] = append(merges[name], p.ResolveDays)
			case p.State == stateClosed && in(p.Closed):
				g.Closed++
			}
		}
	}

	out := make([]GroupStats, 0, len(by))
	for _, name := range slices.Sorted(maps.Keys(by)) {
		g := by[name]
		g.MedianDaysToMerge = median(merges[name])
		if g.Open+g.Opened+g.Merged+g.Closed > 0 {
			out = append(out, *g)
		}
	}
	slices.SortStableFunc(out, func(a, b GroupStats) int { return cmp.Or(cmp.Compare(b.Open, a.Open), cmp.Compare(b.Opened, a.Opened)) })
	if len(out) > groupsShown {
		out = out[:groupsShown]
	}
	return out
}

func orNone(xs []string, none string) []string {
	if len(xs) == 0 {
		return []string{none}
	}
	return xs
}

// median is the middle value, 0 when there are none; to a tenth of a day, which is all a person reads.
func median(xs []float64) float64 {
	if len(xs) == 0 {
		return 0
	}
	s := slices.Sorted(slices.Values(xs))
	m := s[len(s)/2]
	if len(s)%2 == 0 {
		m = (s[len(s)/2-1] + m) / 2
	}
	return float64(int(m*10+0.5)) / 10
}

func date(t int64) string { return time.Unix(t, 0).UTC().Format("2006-01-02") }
