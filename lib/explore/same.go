package explore

import (
	"cmp"
	"slices"
)

// What two PRs can have in common: the files they change, the resources or data sources, a property of the same resource, the service.
// The page counts the same four (explore.js, sameAs).
const (
	SameFiles      = "files"
	SameResources  = "resources"
	SameProperties = "properties"
	SameService    = "service"
)

// SameKinds is each, in the order they are listed.
var SameKinds = []string{SameFiles, SameResources, SameProperties, SameService}

// Shared is another open PR working on the same thing as a PR, and what the two have in common.
type Shared struct {
	PR *PR
	On []string
}

// Same finds the open PRs working on the same thing as any PR.
type Same struct {
	open map[string]map[string][]*PR // kind → what is shared → the open PRs that have it
}

// NewSame indexes the open PRs by what each changes.
func NewSame(prs []PR) *Same {
	s := &Same{open: map[string]map[string][]*PR{}}
	for _, kind := range SameKinds {
		s.open[kind] = map[string][]*PR{}
	}

	for i := range prs {
		p := &prs[i]
		if p.State != stateOpen {
			continue
		}

		for _, kind := range SameKinds {
			for _, x := range sameOn(p, kind) {
				s.open[kind][x] = append(s.open[kind][x], p)
			}
		}
	}
	return s
}

// Of is the open PRs that share a kind of work with p, each with what it shares: the most shared first, then the most recently active.
func (s *Same) Of(p *PR, kind string) []Shared {
	by := map[*PR][]string{}
	for _, x := range sameOn(p, kind) {
		for _, o := range s.open[kind][x] {
			if o.Number != p.Number {
				by[o] = append(by[o], x)
			}
		}
	}

	out := make([]Shared, 0, len(by))
	for o, on := range by {
		out = append(out, Shared{PR: o, On: on})
	}
	slices.SortFunc(out, func(a, b Shared) int {
		return cmp.Or(cmp.Compare(len(b.On), len(a.On)), cmp.Compare(b.PR.LastActivity, a.PR.LastActivity), cmp.Compare(a.PR.Number, b.PR.Number))
	})
	return out
}

// Count is how many open PRs share a kind of work with p.
func (s *Same) Count(p *PR, kind string) int { return len(s.Of(p, kind)) }

// sameOn is what p has of a kind that another PR could share: a data source and a resource of one name are told apart, and a property
// is named with what it is on.
func sameOn(p *PR, kind string) []string {
	switch kind {
	case SameFiles:
		return p.Shared
	case SameResources:
		out := slices.Clone(p.Resources)
		for _, d := range p.DataSrcs {
			out = append(out, d+" (data source)")
		}
		return out
	case SameProperties:
		out := make([]string, 0, len(p.PropsOn))
		for _, pp := range p.PropsOn {
			out = append(out, pp.Name+" on "+pp.On)
		}
		return out
	case SameService:
		return p.Services
	}
	return nil
}

// Group is open PRs that all change one thing, and what it is.
type Group struct {
	On  string
	PRs []*PR
}

// Groups is every thing of a kind that two or more open PRs change, with those PRs, oldest first: the biggest groups first, then by name.
func (s *Same) Groups(kind string) []Group {
	out := []Group{}
	for on, prs := range s.open[kind] {
		if len(prs) < 2 {
			continue
		}

		g := Group{On: on, PRs: slices.Clone(prs)}
		slices.SortFunc(g.PRs, func(a, b *PR) int { return cmp.Or(cmp.Compare(a.Created, b.Created), cmp.Compare(a.Number, b.Number)) })
		out = append(out, g)
	}
	slices.SortFunc(out, func(a, b Group) int { return cmp.Or(cmp.Compare(len(b.PRs), len(a.PRs)), cmp.Compare(a.On, b.On)) })

	return out
}
