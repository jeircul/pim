package headless

import (
	"testing"
	"time"

	"github.com/jeircul/pim/internal/azure"
)

func TestFilterAssignments(t *testing.T) {
	assignments := []azure.ActiveAssignment{
		{RoleName: "Contributor", Scope: "/subscriptions/aaa", ScopeDisplay: "My-Sub-A"},
		{RoleName: "Reader", Scope: "/subscriptions/bbb", ScopeDisplay: "My-Sub-B"},
		{RoleName: "Owner", Scope: "/subscriptions/aaa/resourceGroups/rg1", ScopeDisplay: "rg1"},
		{RoleName: "Contributor", Scope: testMGScope, ScopeDisplay: "My/Group"},
	}

	tests := []struct {
		name         string
		roleFilters  []string
		scopeFilters []string
		wantLen      int
		wantErr      bool
	}{
		{"no filters returns all", nil, nil, 4, false},
		{"role filter", []string{"Reader"}, nil, 1, false},
		{"scope ARM path filter", nil, []string{"/subscriptions/aaa"}, 2, false},
		{"role+scope", []string{"Owner"}, []string{"/subscriptions/aaa"}, 1, false},
		{"no match", []string{"NonExistent"}, nil, 0, false},
		{"display name match", nil, []string{"My-Sub-B"}, 1, false},
		{"display name substring match", nil, []string{"sub-a"}, 1, false},
		{"display name substring with two hits is ambiguous", nil, []string{"my-sub"}, 0, true},
		{"exact display on another role blocks the substring", []string{"Reader"}, []string{"rg1"}, 0, false},
		{"ARM match wins over a display substring", nil, []string{"/subscriptions/bbb/"}, 1, false},
		{"blank scope matches nothing", nil, []string{""}, 0, false},
		{"slash scope matches nothing", nil, []string{"/"}, 0, false},
		{"subscriptions collection matches nothing", nil, []string{"/subscriptions"}, 0, false},
		{"subscriptions collection with slash matches nothing", nil, []string{"/subscriptions/"}, 0, false},
		{"providers collection matches nothing", nil, []string{"/providers"}, 0, false},
		{"management group collection matches nothing", nil, []string{"/providers/Microsoft.Management/managementGroups"}, 0, false},
		{"management group path matches its own assignment", nil, []string{testMGScope}, 1, false},
		{"display name with a slash", nil, []string{"My/Group"}, 1, false},
		{"blank role matches nothing", []string{" "}, []string{"/subscriptions/bbb"}, 0, false},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := filterAssignments(assignments, tc.roleFilters, tc.scopeFilters)
			if tc.wantErr {
				if err == nil {
					t.Errorf("filterAssignments() want error, got nil")
				}
				return
			}
			if err != nil {
				t.Errorf("filterAssignments() unexpected error: %v", err)
				return
			}
			if len(got) != tc.wantLen {
				t.Errorf("filterAssignments() len = %d, want %d", len(got), tc.wantLen)
			}
		})
	}
}

func TestMatchesAny(t *testing.T) {
	tests := []struct {
		s       string
		filters []string
		want    bool
	}{
		{"Contributor", nil, true},
		{"Contributor", []string{"contributor"}, true},
		{"Contributor", []string{"ontrib"}, true},
		{"Contributor", []string{"Owner"}, false},
		{"Contributor", []string{"Owner", "ontrib"}, true},
		{"", []string{"x"}, false},
	}
	for _, tc := range tests {
		got := matchesAny(tc.s, tc.filters)
		if got != tc.want {
			t.Errorf("matchesAny(%q, %v) = %v, want %v", tc.s, tc.filters, got, tc.want)
		}
	}
}

func TestMatchBest(t *testing.T) {
	tests := []struct {
		name    string
		s       string
		filters []string
		want    bool
		wantErr bool
	}{
		{"empty filters", "Contributor", nil, true, false},
		{"exact match", "Reader", []string{"Reader"}, true, false},
		{"exact case-insensitive", "Reader", []string{"reader"}, true, false},
		{"exact does not match partial (per-candidate)", "Reader (privileged)", []string{"Reader"}, true, false},
		{"single substring accepted", "Contributor", []string{"ontrib"}, true, false},
		{"no match", "Contributor", []string{"Owner"}, false, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := matchBest(tc.s, tc.filters)
			if tc.wantErr {
				if err == nil {
					t.Errorf("matchBest() want error, got nil")
				}
				return
			}
			if err != nil {
				t.Errorf("matchBest() unexpected error: %v", err)
				return
			}
			if got != tc.want {
				t.Errorf("matchBest(%q, %v) = %v, want %v", tc.s, tc.filters, got, tc.want)
			}
		})
	}
}

func TestPartitionDeactivatable(t *testing.T) {
	exp := time.Now().Add(time.Hour).Format(time.RFC3339)
	assignments := []azure.ActiveAssignment{
		{RoleName: "direct", MemberType: "Direct", EndDateTime: exp},
		{RoleName: "inherited", MemberType: "Inherited", EndDateTime: exp},
		{RoleName: "permanent-direct", MemberType: "Direct", EndDateTime: ""},
		{RoleName: "permanent-inherited", MemberType: "Inherited", EndDateTime: ""},
	}

	deact, inh, perm := partitionDeactivatable(assignments)

	if len(deact) != 1 || deact[0].RoleName != "direct" {
		t.Errorf("deactivatable = %v, want [direct]", roleNames(deact))
	}
	if len(inh) != 2 {
		t.Errorf("inherited count = %d, want 2 (inherited + permanent-inherited)", len(inh))
	}
	if len(perm) != 1 || perm[0].RoleName != "permanent-direct" {
		t.Errorf("permanent = %v, want [permanent-direct]", roleNames(perm))
	}
}

func roleNames(a []azure.ActiveAssignment) []string {
	out := make([]string, len(a))
	for i, x := range a {
		out[i] = x.RoleName
	}
	return out
}

// Deactivate must never widen the blast radius of --scope. A resource-group
// filter matching a subscription-wide assignment would give up the whole
// subscription when the user asked to release one resource group.
func TestFilterAssignmentsDoesNotMatchBroaderScope(t *testing.T) {
	sub := "/subscriptions/00000000-0000-0000-0000-000000000000"
	rg := sub + "/resourceGroups/my-rg"

	subWide := azure.ActiveAssignment{RoleName: "Owner", Scope: sub, ScopeDisplay: "my-subscription"}
	rgScoped := azure.ActiveAssignment{RoleName: "Owner", Scope: rg, ScopeDisplay: "my-rg"}

	tests := []struct {
		name        string
		assignments []azure.ActiveAssignment
		scopeFilter string
		wantLen     int
	}{
		{
			name:        "rg filter does not match a subscription-wide assignment",
			assignments: []azure.ActiveAssignment{subWide},
			scopeFilter: rg,
			wantLen:     0,
		},
		{
			name:        "subscription filter matches an rg-scoped assignment",
			assignments: []azure.ActiveAssignment{rgScoped},
			scopeFilter: sub,
			wantLen:     1,
		},
		{
			name:        "exact scope still matches",
			assignments: []azure.ActiveAssignment{subWide},
			scopeFilter: sub,
			wantLen:     1,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := filterAssignments(tc.assignments, nil, []string{tc.scopeFilter})
			if err != nil {
				t.Fatalf("filterAssignments: %v", err)
			}
			if len(got) != tc.wantLen {
				t.Errorf("got %d assignments, want %d", len(got), tc.wantLen)
			}
		})
	}
}
