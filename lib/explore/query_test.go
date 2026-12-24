package explore

import (
	"slices"
	"testing"
)

func TestSearch(t *testing.T) {
	t.Parallel()
	now := int64(100 * daySeconds)
	d := &Data{Now: now, PRs: []PR{
		{Number: 1, State: stateOpen, Title: "`azurerm_subnet` - fix delegation", Author: "alice", Services: []string{"network"}, Resources: []string{"azurerm_subnet"}, Court: CourtMaintainer, Created: now - 50*daySeconds, LastActivity: now - 40*daySeconds, Updated: 5, Effort: 2, Intervals: []Interval{{State: StateAwaiting}}},
		{Number: 2, State: stateOpen, Title: "`azurerm_subnet` - add zones", Author: "bob", Services: []string{"network"}, Resources: []string{"azurerm_subnet"}, Court: CourtAuthor, Created: now - 10*daySeconds, LastActivity: now - 2*daySeconds, Updated: 9, Effort: 4, Intervals: []Interval{{State: StateApproved}}},
		{Number: 3, State: stateMerged, Title: "compute docs", Author: "alice", Services: []string{"compute"}, Created: now - 90*daySeconds, LastActivity: now - 80*daySeconds, Updated: 1, Effort: 1},
	}}
	same := NewSame(d.PRs)
	numbers := func(f Filter, sort string) []int {
		prs := Search(d, same, nil, f, sort)
		out := make([]int, 0, len(prs))
		for _, p := range prs {
			out = append(out, p.Number)
		}
		return out
	}

	cases := []struct {
		name   string
		filter Filter
		sort   string
		want   []int
	}{
		{"every state, the latest update first", Filter{}, "", []int{2, 1, 3}},
		{"open only", Filter{States: []string{"open"}}, "", []int{2, 1}},
		{"a service by its prefix", Filter{Services: []string{"net"}}, "", []int{2, 1}},
		{"a resource without azurerm_", Filter{Resources: []string{"subnet"}}, "", []int{2, 1}},
		{"an author, any case", Filter{Authors: []string{"ALICE"}}, "", []int{1, 3}},
		{"title words", Filter{Text: "zones"}, "", []int{2}},
		{"idle over 30 days", Filter{States: []string{"open"}, IdleOver: 30}, "", []int{1}},
		{"approved by a maintainer", Filter{Approved: new(true)}, "", []int{2}},
		{"the maintainers' court", Filter{Court: "maintainer"}, "", []int{1}},
		{"another open PR on the same resource", Filter{SameAs: SameResources}, "", []int{2, 1}},
		{"the oldest first", Filter{}, "oldest", []int{3, 1, 2}},
		{"the easiest first", Filter{States: []string{"open"}}, "easiest", []int{1, 2}},
	}
	for _, c := range cases {
		if got := numbers(c.filter, c.sort); !slices.Equal(got, c.want) {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}

func TestComputeStats(t *testing.T) {
	t.Parallel()
	const jan, feb = 1767225600, 1769904000 // 2026-01-01 and 2026-02-01, UTC
	prs := []*PR{
		{Number: 1, State: stateMerged, Created: jan + daySeconds, Merged: jan + 3*daySeconds, Closed: jan + 3*daySeconds, ResolveDays: 2, FirstResponseDays: 1, Services: []string{"network"}},
		{Number: 2, State: stateClosed, Created: jan + 2*daySeconds, Closed: feb + daySeconds, ResolveDays: 30, FirstResponseDays: -1, Services: []string{"network"}},
		{Number: 3, State: stateOpen, Created: feb + 2*daySeconds, FirstResponseDays: -1, Court: CourtMaintainer, Services: []string{"compute"}, Intervals: []Interval{{State: StateAwaiting}}},
	}
	s := ComputeStats(prs, jan, feb+27*daySeconds, feb+28*daySeconds, "service")

	if s.Open.Count != 1 || s.Open.ByCourt[CourtMaintainer] != 1 || s.Open.NeverAnswered != 1 {
		t.Errorf("open = %+v", s.Open)
	}
	if s.Period.Opened != 3 || s.Period.Merged != 1 || s.Period.Closed != 1 || s.Period.MedianDaysToMerge != 2 || s.Period.MedianFirstResponseDays != 1 {
		t.Errorf("period = %+v", s.Period)
	}
	if len(s.Months) != 2 || s.Months[0].Opened != 2 || s.Months[0].Merged != 1 || s.Months[0].OpenAtEnd != 1 || s.Months[1].Closed != 1 || s.Months[1].OpenAtEnd != 1 {
		t.Errorf("months = %+v", s.Months)
	}
	if len(s.Groups) != 2 || s.Groups[0].Name != "compute" || s.Groups[1].Name != "network" || s.Groups[1].Merged != 1 {
		t.Errorf("groups = %+v", s.Groups)
	}
}
