package explore

import (
	"slices"
	"testing"
)

func TestSame(t *testing.T) {
	t.Parallel()
	prs := []PR{
		{Number: 1, State: stateOpen, LastActivity: 10, Shared: []string{"a.go", "b.go"}, Resources: []string{"azurerm_x"}, Services: []string{"compute"}, PropsOn: []Prop{{On: "azurerm_x", Name: "sku"}}},
		{Number: 2, State: stateOpen, LastActivity: 20, Shared: []string{"a.go"}, Resources: []string{"azurerm_x"}, Services: []string{"compute"}, PropsOn: []Prop{{On: "azurerm_x", Name: "sku"}}},
		{Number: 3, State: stateOpen, LastActivity: 30, Shared: []string{"a.go", "b.go"}, DataSrcs: []string{"azurerm_x"}, Services: []string{"compute"}, PropsOn: []Prop{{On: "azurerm_y", Name: "sku"}}},
		{Number: 4, State: stateMerged, LastActivity: 40, Shared: []string{"a.go"}, Resources: []string{"azurerm_x"}, Services: []string{"compute"}},
	}
	s := NewSame(prs)
	numbers := func(shared []Shared) []int {
		out := make([]int, 0, len(shared))
		for _, x := range shared {
			out = append(out, x.PR.Number)
		}
		return out
	}

	// the most shared first, then the most recently active; a merged PR is never one of the others
	if got := numbers(s.Of(&prs[0], SameFiles)); !slices.Equal(got, []int{3, 2}) {
		t.Errorf("same files as #1 = %v, want [3 2]", got)
	}
	// a data source is not the resource of the same name
	if got := numbers(s.Of(&prs[0], SameResources)); !slices.Equal(got, []int{2}) {
		t.Errorf("same resources as #1 = %v, want [2]", got)
	}
	// the same property name on another resource is not the same property
	if got := numbers(s.Of(&prs[0], SameProperties)); !slices.Equal(got, []int{2}) {
		t.Errorf("same properties as #1 = %v, want [2]", got)
	}
	// a merged PR still has open PRs on its work
	if got := numbers(s.Of(&prs[3], SameService)); !slices.Equal(got, []int{3, 2, 1}) {
		t.Errorf("same service as #4 = %v, want [3 2 1]", got)
	}
}
