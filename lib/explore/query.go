package explore

import (
	"cmp"
	"slices"
	"strings"
)

const daySeconds = 24 * 60 * 60

// Status is where a PR stands today, as the page names it: merged or closed, or an open PR's state (draft, awaiting, waiting,
// approved, blocked).
func (p *PR) Status() string {
	if p.State != stateOpen {
		return p.State
	}
	if len(p.Intervals) == 0 {
		return StateNames[StateAwaiting]
	}
	return StateNames[p.Intervals[len(p.Intervals)-1].State]
}

// IsOpen is a PR nobody has merged or closed.
func (p *PR) IsOpen() bool { return p.State == stateOpen }

// Approved is an open PR a maintainer has approved and nobody has merged yet. GitHub's own review decision is not this: it flips on any
// collaborator's approval.
func (p *PR) Approved() bool { return p.Status() == StateNames[StateApproved] }

// AgeDays is how long ago it was opened.
func (p *PR) AgeDays(now int64) float64 { return float64(now-p.Created) / daySeconds }

// IdleDays is how long since anyone but a bot did anything on it.
func (p *PR) IdleDays(now int64) float64 { return float64(now-p.LastActivity) / daySeconds }

// CourtDays is how long an open PR has been in its current court, 0 once it is closed.
func (p *PR) CourtDays(now int64) float64 {
	if p.CourtSince == 0 {
		return 0
	}
	return float64(now-p.CourtSince) / daySeconds
}

// Filter picks PRs as the page's filter bar and query do. An empty field matches every PR; text matches ignore case, and a name
// matches its prefix ("net" matches the network service).
type Filter struct {
	States    []string // open, merged, closed; empty is all three
	Numbers   []int
	Text      string // in the title, or the author's login
	Authors   []string
	Group     string
	Services  []string
	Resources []string // resources or data sources, with or without azurerm_
	Labels    []string
	Court     string // author or maintainer
	Status    []string
	Kind      string // what sort of change it is, as Change names it
	Check     string // a close check that lists it as a candidate
	CI        string // passing, failing, running, approval, expired, or none
	Tests     string // passing, failing, running, cancelled, or none
	Draft     *bool
	Approved  *bool
	IdleOver  float64 // days
	IdleUnder float64
	AgeOver   float64
	AgeUnder  float64
	EffortMin int
	EffortMax int
	SameAs    string // another open PR has this in common with it: files, resources, properties, or service
	Property  string // a schema property its diff changes
}

// Search is the PRs the filter picks, sorted: by the last update unless sort names another order (see Sorts).
func Search(d *Data, same *Same, checks map[int][]string, f Filter, sort string) []*PR {
	now := d.Now
	var out []*PR
	for i := range d.PRs {
		p := &d.PRs[i]
		if f.match(p, now, same, checks) {
			out = append(out, p)
		}
	}

	by := Sorts[sort]
	if by == nil {
		by = Sorts["updated"]
	}
	slices.SortStableFunc(out, func(a, b *PR) int { return cmp.Or(by(a, b, now, same), cmp.Compare(b.Number, a.Number)) })
	return out
}

// Sorts are the orders Search can sort by, each its most useful way round: the biggest, oldest or longest first.
var Sorts = map[string]func(a, b *PR, now int64, same *Same) int{
	"updated": func(a, b *PR, _ int64, _ *Same) int { return cmp.Compare(b.Updated, a.Updated) },
	"created": func(a, b *PR, _ int64, _ *Same) int { return cmp.Compare(b.Created, a.Created) },
	"oldest":  func(a, b *PR, _ int64, _ *Same) int { return cmp.Compare(a.Created, b.Created) },
	"idle":    func(a, b *PR, _ int64, _ *Same) int { return cmp.Compare(a.LastActivity, b.LastActivity) },
	"court":   func(a, b *PR, _ int64, _ *Same) int { return cmp.Compare(courtStart(a), courtStart(b)) },
	"effort":  func(a, b *PR, _ int64, _ *Same) int { return cmp.Compare(b.Effort, a.Effort) },
	"easiest": func(a, b *PR, _ int64, _ *Same) int { return cmp.Compare(a.Effort, b.Effort) },
	"size":    func(a, b *PR, _ int64, _ *Same) int { return cmp.Compare(b.Adds+b.Dels, a.Adds+a.Dels) },
	"thumbs":  func(a, b *PR, _ int64, _ *Same) int { return cmp.Compare(b.Thumbs, a.Thumbs) },
	"same_files": func(a, b *PR, _ int64, s *Same) int {
		return cmp.Compare(s.Count(b, SameFiles), s.Count(a, SameFiles))
	},
	"same_resources": func(a, b *PR, _ int64, s *Same) int {
		return cmp.Compare(s.Count(b, SameResources), s.Count(a, SameResources))
	},
	"same_properties": func(a, b *PR, _ int64, s *Same) int {
		return cmp.Compare(s.Count(b, SameProperties), s.Count(a, SameProperties))
	},
	"same_service": func(a, b *PR, _ int64, s *Same) int {
		return cmp.Compare(s.Count(b, SameService), s.Count(a, SameService))
	},
}

// courtStart is when an open PR entered its court, closed PRs last: the longest in court sort first.
func courtStart(p *PR) int64 {
	if p.CourtSince == 0 {
		return 1 << 62
	}
	return p.CourtSince
}

func (f *Filter) match(p *PR, now int64, same *Same, checks map[int][]string) bool {
	switch {
	case len(f.States) > 0 && !slices.Contains(f.States, p.State):
		return false
	case len(f.Numbers) > 0 && !slices.Contains(f.Numbers, p.Number):
		return false
	case f.Text != "" && !strings.Contains(strings.ToLower(p.Title), strings.ToLower(f.Text)) && !strings.Contains(strings.ToLower(p.Author), strings.ToLower(f.Text)):
		return false
	case len(f.Authors) > 0 && !anyPrefix([]string{p.Author}, f.Authors):
		return false
	case f.Group != "" && !strings.EqualFold(p.Group, f.Group):
		return false
	case len(f.Services) > 0 && !anyPrefix(p.Services, f.Services):
		return false
	case len(f.Resources) > 0 && !anyPrefix(append(trimAzurerm(p.Resources), trimAzurerm(p.DataSrcs)...), trimAzurerm(f.Resources)):
		return false
	case len(f.Labels) > 0 && !anyPrefix(p.Labels, f.Labels):
		return false
	case f.Court != "" && !strings.EqualFold(p.Court, f.Court):
		return false
	case len(f.Status) > 0 && !slices.Contains(f.Status, p.Status()):
		return false
	case f.Kind != "" && !strings.EqualFold(p.Change, f.Kind):
		return false
	case f.Check != "" && !slices.Contains(checks[p.Number], f.Check):
		return false
	case f.CI != "" && !strings.EqualFold(cmp.Or(p.CI, "none"), f.CI):
		return false
	case f.Tests != "" && !strings.EqualFold(testsState(p), f.Tests):
		return false
	case f.Draft != nil && p.Draft != *f.Draft:
		return false
	case f.Approved != nil && p.Approved() != *f.Approved:
		return false
	case f.IdleOver > 0 && p.IdleDays(now) <= f.IdleOver, f.IdleUnder > 0 && p.IdleDays(now) >= f.IdleUnder:
		return false
	case f.AgeOver > 0 && p.AgeDays(now) <= f.AgeOver, f.AgeUnder > 0 && p.AgeDays(now) >= f.AgeUnder:
		return false
	case f.EffortMin > 0 && p.Effort < f.EffortMin, f.EffortMax > 0 && p.Effort > f.EffortMax:
		return false
	case f.SameAs != "" && same.Count(p, f.SameAs) == 0:
		return false
	case f.Property != "" && !slices.Contains(p.Props, f.Property):
		return false
	}
	return true
}

// testsState is teamcity's word for an open PR's acceptance tests, none when it never ran them.
func testsState(p *PR) string {
	if p.Tests == nil {
		return "none"
	}
	return p.Tests.Status
}

// anyPrefix is whether any of the values starts with any of the wanted, ignoring case.
func anyPrefix(values, wanted []string) bool {
	for _, v := range values {
		for _, w := range wanted {
			if strings.HasPrefix(strings.ToLower(v), strings.ToLower(w)) {
				return true
			}
		}
	}
	return false
}

func trimAzurerm(names []string) []string {
	out := make([]string, len(names))
	for i, n := range names {
		out[i] = strings.TrimPrefix(strings.ToLower(n), "azurerm_")
	}
	return out
}
