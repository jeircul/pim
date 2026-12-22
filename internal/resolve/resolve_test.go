package resolve

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/jeircul/pim/internal/azure"
)

const (
	guid1    = "00000000-0000-0000-0000-000000000001"
	guid2    = "00000000-0000-0000-0000-000000000002"
	guid3    = "00000000-0000-0000-0000-000000000003"
	guidNone = "00000000-0000-0000-0000-000000000009"

	mgA     = "/providers/microsoft.management/managementgroups/my-mgmt-group"
	mgB     = "/providers/microsoft.management/managementgroups/my-other-mgmt-group"
	mgChild = "/providers/microsoft.management/managementgroups/my-child-mgmt-group"
	mgOther = "/providers/microsoft.management/managementgroups/my-third-mgmt-group"
	sub1    = "/subscriptions/" + guid1
	sub2    = "/subscriptions/" + guid2
	sub3    = "/subscriptions/" + guid3
	rg1     = sub1 + "/resourcegroups/my-rg"
	res1    = rg1 + "/providers/Microsoft.Storage/storageAccounts/mystorage"
)

var displays = map[string]string{
	mgA:  "My Mgmt Group",
	mgB:  "My Other Mgmt Group",
	sub1: "my-subscription",
	sub2: "my-second-subscription",
	rg1:  "my-rg",
}

var mgMembers = map[string][]string{
	"my-mgmt-group":       {guid1, guid2},
	"my-other-mgmt-group": {guid3},
}

func role(name, scope string) azure.Role {
	return azure.Role{
		RoleName:              name,
		Scope:                 scope,
		ScopeDisplay:          displays[scope],
		RoleDefinitionID:      scope + "/providers/Microsoft.Authorization/roleDefinitions/def-" + name,
		EligibilityScheduleID: scope + "/schedules/" + name,
	}
}

func fakeLookup(_ context.Context, mgID string) (map[string]struct{}, []string, error) {
	subs := map[string]struct{}{}
	for _, id := range mgMembers[mgID] {
		subs[id] = struct{}{}
	}
	return subs, nil, nil
}

func TestResolve(t *testing.T) {
	reader := role("Reader", sub1)
	readerMG := role("Reader", mgA)
	readerMGB := role("Reader", mgB)
	owner := role("Owner", sub2)
	rgTwin := role("Reader", sub2+"/resourcegroups/my-rg")
	rgTwin.ScopeDisplay = "my-rg"
	mgIDTwin := role("Reader", sub1)
	mgIDTwin.ScopeDisplay = "my-mgmt-group"
	secondSchedule := readerMG
	secondSchedule.EligibilityScheduleID += "-group"

	tests := []struct {
		name    string
		roles   []azure.Role
		req     Request
		want    []Target
		wantErr error
	}{
		{
			name: "substring of a management group display", roles: []azure.Role{readerMG},
			req:     Request{Roles: []string{"Reader"}, Scopes: []string{"mgmt"}},
			wantErr: &NotExactError{Filter: "mgmt", Candidates: []string{"My Mgmt Group (" + mgA + ")"}},
		},
		{
			name: "substring with several hits", roles: []azure.Role{readerMG, readerMGB},
			req: Request{Roles: []string{"Reader"}, Scopes: []string{"mgmt"}},
			wantErr: &NotExactError{Filter: "mgmt", Candidates: []string{
				"My Mgmt Group (" + mgA + ")", "My Other Mgmt Group (" + mgB + ")",
			}},
		},
		{
			name: "no scope", roles: []azure.Role{reader, readerMG},
			req: Request{Roles: []string{"Reader"}},
			wantErr: &ScopeRequiredError{Candidates: []string{
				"My Mgmt Group (" + mgA + ")", "my-subscription (" + sub1 + ")",
			}},
		},
		{
			name: "blank scope", roles: []azure.Role{reader},
			req:     Request{Roles: []string{"Reader"}, Scopes: []string{" "}},
			wantErr: &ScopeRequiredError{Candidates: []string{"my-subscription (" + sub1 + ")"}},
		},
		{
			name: "role substring over two rows of one role", roles: []azure.Role{reader, role("Reader", sub2)},
			req:  Request{Roles: []string{"Read"}, Scopes: []string{sub1}},
			want: []Target{{Role: reader, Scope: sub1}},
		},
		{
			name: "role substring over two roles", roles: []azure.Role{role("Contributor", sub1), role("Monitoring Contributor", sub1), role("Monitoring Contributor", sub2)},
			req: Request{Roles: []string{"contrib"}, Scopes: []string{sub1}},
			wantErr: &AmbiguousError{Flag: "--role", Filter: "contrib", Hint: "use the exact name",
				Candidates: []string{"Contributor", "Monitoring Contributor"}},
		},
		{
			name: "exact role wins over a longer name", roles: []azure.Role{reader, role("Reader and Data Access", sub1)},
			req:  Request{Roles: []string{"reader"}, Scopes: []string{sub1}},
			want: []Target{{Role: reader, Scope: sub1}},
		},
		{
			name: "unknown role", roles: []azure.Role{reader},
			req:     Request{Roles: []string{"Owner"}, Scopes: []string{sub1}},
			wantErr: &NoMatchError{Flag: "--role", Filter: "Owner"},
		},
		{
			name: "resource group under the only management group", roles: []azure.Role{readerMG},
			req: Request{Roles: []string{"Reader"}, Scopes: []string{rg1}},
			wantErr: &BelowSubscriptionError{Filter: rg1, Role: "Reader", Subscription: sub1,
				Eligibilities: []string{"My Mgmt Group (" + mgA + ")"}},
		},
		{
			name: "resource under several management groups", roles: []azure.Role{readerMG, readerMGB},
			req: Request{Roles: []string{"Reader"}, Scopes: []string{res1}},
			wantErr: &BelowSubscriptionError{Filter: res1, Role: "Reader", Subscription: sub1,
				Eligibilities: []string{"My Mgmt Group (" + mgA + ")", "My Other Mgmt Group (" + mgB + ")"}},
		},
		{
			name: "no role filter", roles: []azure.Role{reader, owner},
			req:     Request{Scopes: []string{sub1}},
			wantErr: &RoleRequiredError{},
		},
		{
			name: "no role filter and unknown schedule ID", roles: []azure.Role{reader},
			req:     Request{Scopes: []string{sub1}, ScheduleID: "gone"},
			wantErr: &RoleRequiredError{},
		},
		{
			name: "one role typo fails the request", roles: []azure.Role{reader},
			req:     Request{Roles: []string{"Reader", "Ownr"}, Scopes: []string{sub1}},
			wantErr: &NoMatchError{Flag: "--role", Filter: "Ownr"},
		},
		{
			name: "each role covers one of the scopes", roles: []azure.Role{reader, owner},
			req:  Request{Roles: []string{"Reader", "Owner"}, Scopes: []string{sub1, sub2}},
			want: []Target{{Role: reader, Scope: sub1}, {Role: owner, Scope: sub2}},
		},
		{
			name: "two schedules at one management group count once", roles: []azure.Role{secondSchedule, readerMG},
			req:  Request{Roles: []string{"Reader"}, Scopes: []string{guid1}},
			want: []Target{{Role: readerMG, Scope: sub1, Trusted: true}},
		},
		{
			name: "narrowest eligibility wins", roles: []azure.Role{readerMG, reader, role("Reader", rg1)},
			req:  Request{Roles: []string{"Reader"}, Scopes: []string{res1}},
			want: []Target{{Role: role("Reader", rg1), Scope: res1}},
		},
		{
			name: "one scope in three forms gives one target", roles: []azure.Role{reader},
			req:  Request{Roles: []string{"Reader"}, Scopes: []string{guid1, strings.ToUpper(sub1) + "/", "my-subscription"}},
			want: []Target{{Role: reader, Scope: sub1}},
		},
		{
			name: "management group GUID and exact display together", roles: []azure.Role{readerMG, reader},
			req:  Request{Roles: []string{"Reader"}, Scopes: []string{guid2, "My-Subscription"}},
			want: []Target{{Role: readerMG, Scope: sub2, Trusted: true}, {Role: reader, Scope: sub1}},
		},
		{
			name: "role that covers no named scope fails the request", roles: []azure.Role{reader, owner},
			req:     Request{Roles: []string{"Reader", "Owner"}, Scopes: []string{sub1}},
			wantErr: &NoMatchError{Flag: "--role", Filter: "Owner", Scopes: []string{sub1}},
		},
		{
			name: "one bad scope fails the request", roles: []azure.Role{reader},
			req:     Request{Roles: []string{"Reader"}, Scopes: []string{sub1, sub2}},
			wantErr: &NoMatchError{Flag: "--scope", Filter: sub2},
		},
		{
			name: "display shared by two resource groups", roles: []azure.Role{role("Reader", rg1), rgTwin},
			req: Request{Roles: []string{"Reader"}, Scopes: []string{"my-rg"}},
			wantErr: &AmbiguousError{Flag: "--scope", Filter: "my-rg", Hint: "use the ARM path",
				Candidates: []string{"my-rg (" + rg1 + ")", "my-rg (" + rgTwin.Scope + ")"}},
		},
		{
			name: "management group ID equal to a subscription display", roles: []azure.Role{readerMG, mgIDTwin},
			req: Request{Roles: []string{"Reader"}, Scopes: []string{"my-mgmt-group"}},
			wantErr: &AmbiguousError{Flag: "--scope", Filter: "my-mgmt-group", Hint: "use the ARM path",
				Candidates: []string{"My Mgmt Group (" + mgA + ")", "my-mgmt-group (" + sub1 + ")"}},
		},
		{
			name: "schedule ID picks the role, not the scope", roles: []azure.Role{readerMG, reader},
			req:  Request{Roles: []string{"Owner"}, Scopes: []string{sub1}, ScheduleID: readerMG.EligibilityScheduleID},
			want: []Target{{Role: readerMG, Scope: sub1, Trusted: true}},
		},
		{
			name: "unknown schedule ID falls back to the role", roles: []azure.Role{readerMG, reader},
			req:  Request{Roles: []string{"Reader"}, Scopes: []string{sub1}, ScheduleID: "gone"},
			want: []Target{{Role: reader, Scope: sub1}},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := Resolve(t.Context(), tc.roles, tc.req, fakeLookup)
			if !reflect.DeepEqual(err, tc.wantErr) {
				t.Fatalf("error = %#v, want %#v", err, tc.wantErr)
			}
			if !equalTargets(got, tc.want) {
				t.Errorf("targets = %+v, want %+v", got, tc.want)
			}
		})
	}
}

func equalTargets(got, want []Target) bool {
	return slices.EqualFunc(got, want, func(a, b Target) bool {
		return a.Role == b.Role && a.Trusted == b.Trusted && strings.EqualFold(a.Scope, b.Scope)
	})
}

func TestResolveLookup(t *testing.T) {
	roles := []azure.Role{role("Reader", mgA), role("Reader", mgB), role("Owner", mgA), role("Owner", mgB)}
	req := Request{Roles: []string{"Reader", "Owner"}, Scopes: []string{guid3}}

	t.Run("each management group is read once", func(t *testing.T) {
		calls := map[string]int{}
		lookup := func(ctx context.Context, mgID string) (map[string]struct{}, []string, error) {
			calls[mgID]++
			return fakeLookup(ctx, mgID)
		}
		got, err := Resolve(t.Context(), roles, Request{Roles: req.Roles, Scopes: []string{guid1, guid2, guid3}}, lookup)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(got) != 6 {
			t.Errorf("got %d targets, want 6: %+v", len(got), got)
		}
		if want := map[string]int{"my-mgmt-group": 1, "my-other-mgmt-group": 1}; !maps.Equal(calls, want) {
			t.Errorf("calls = %v, want %v", calls, want)
		}
	})

	t.Run("failed group is reported when no other group matches", func(t *testing.T) {
		unavailable := errors.New("api unavailable")
		lookup := func(ctx context.Context, mgID string) (map[string]struct{}, []string, error) {
			if mgID == "my-other-mgmt-group" {
				return nil, nil, unavailable
			}
			return fakeLookup(ctx, mgID)
		}
		got, err := Resolve(t.Context(), roles, req, lookup)
		if !errors.Is(err, unavailable) || !strings.Contains(err.Error(), "list subscriptions under management group my-other-mgmt-group") {
			t.Errorf("error = %v, want the wrapped lookup error", err)
		}
		if len(got) != 0 {
			t.Errorf("targets = %+v, want none", got)
		}
	})

	t.Run("failed group does not block a match in another", func(t *testing.T) {
		lookup := func(ctx context.Context, mgID string) (map[string]struct{}, []string, error) {
			if mgID == "my-mgmt-group" {
				return nil, nil, errors.New("api unavailable")
			}
			return fakeLookup(ctx, mgID)
		}
		got, err := Resolve(t.Context(), roles, req, lookup)
		if err != nil || len(got) != 2 {
			t.Errorf("got %+v, %v; want 2 targets", got, err)
		}
	})

	t.Run("no lookup shows the filter as typed", func(t *testing.T) {
		filter := strings.ToUpper(sub3) + "/"
		_, err := Resolve(t.Context(), roles, Request{Roles: req.Roles, Scopes: []string{filter}}, nil)
		var ambiguous *AmbiguousError
		if !errors.As(err, &ambiguous) || ambiguous.Filter != filter {
			t.Errorf("error = %#v, want AmbiguousError for %q", err, filter)
		}
	})

	t.Run("skipped child groups are reported with no match", func(t *testing.T) {
		lookup := func(context.Context, string) (map[string]struct{}, []string, error) {
			return nil, []string{"skip"}, nil
		}
		_, err := Resolve(t.Context(), roles, req, lookup)
		var noMatch *NoMatchError
		if !errors.As(err, &noMatch) || len(noMatch.Warnings) != 2 {
			t.Fatalf("error = %#v, want NoMatchError with 2 warnings", err)
		}
		if want := "management groups not searched: 2"; !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not contain %q", err, want)
		}
	})
}

func TestSelect(t *testing.T) {
	candidates := []string{"prod", "prod-east", "prod-west", "prod-east", "dev"}
	tests := []struct {
		name    string
		filters []string
		want    []int
		wantErr bool
	}{
		{"no filters select all", nil, []int{0, 1, 2, 3, 4}, false},
		{"exact wins", []string{"PROD"}, []int{0}, false},
		{"substring of one distinct value selects each row", []string{"east"}, []int{1, 3}, false},
		{"substring of two values", []string{"prod-"}, nil, true},
		{"filters add up", []string{"dev", "west"}, []int{2, 4}, false},
		{"blank matches nothing", []string{"", " "}, nil, false},
		{"no match", []string{"test"}, nil, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := Select(candidates, tc.filters, "--scope")
			var ambiguous *AmbiguousError
			if errors.As(err, &ambiguous) != tc.wantErr {
				t.Fatalf("error = %v, want ambiguity %v", err, tc.wantErr)
			}
			if !slices.Equal(got, tc.want) {
				t.Errorf("got %v, want %v", got, tc.want)
			}
		})
	}
}

// topologyFilter is one --scope value with its meaning written by hand, so the
// test does not reuse the resolver's own scope parsing.
type topologyFilter struct {
	name  string
	value string
	// named is the scope the value names. Empty means it names none.
	named string
	// below is true when named is a resource group or resource.
	below bool
	// token is true when the value is an ID or display name, which names a scope
	// only when an eligibility exists there.
	token bool
	// ancestors lists the scopes whose path covers named, narrowest first.
	ancestors []string
	// group is the management group that holds the named subscription.
	group string
}

func topologyFilters() []topologyFilter {
	return []topologyFilter{
		{name: "GUID in A", value: guid1, named: sub1, ancestors: []string{sub1}, group: mgA},
		{name: "GUID in B", value: guid3, named: sub3, group: mgB},
		{name: "unknown GUID", value: guidNone, named: "/subscriptions/" + guidNone},
		{name: "sub path", value: sub1, named: sub1, ancestors: []string{sub1}, group: mgA},
		{name: "sub path with slash", value: sub1 + "/", named: sub1, ancestors: []string{sub1}, group: mgA},
		{name: "RG path", value: sub1 + "/resourceGroups/my-rg", named: rg1, below: true, ancestors: []string{rg1, sub1}, group: mgA},
		{name: "RG path sharing a prefix", value: rg1 + "-dev", named: rg1 + "-dev", below: true, ancestors: []string{sub1}, group: mgA},
		{name: "resource path", value: res1, named: res1, below: true, ancestors: []string{rg1, sub1}, group: mgA},
		{name: "MG path", value: "/providers/Microsoft.Management/managementGroups/my-mgmt-group", named: mgA, ancestors: []string{mgA}},
		{name: "non-eligible MG path", value: mgOther, named: mgOther},
		{name: "child MG path", value: mgChild, named: mgChild},
		{name: "MG ID", value: "my-mgmt-group", named: mgA, token: true, ancestors: []string{mgA}},
		{name: "MG A display", value: displays[mgA], named: mgA, token: true, ancestors: []string{mgA}},
		{name: "MG B display", value: displays[mgB], named: mgB, token: true, ancestors: []string{mgB}},
		{name: "sub display", value: displays[sub1], named: sub1, token: true, ancestors: []string{sub1}},
		{name: "RG display", value: displays[rg1], named: rg1, token: true, ancestors: []string{rg1, sub1}},
		{name: "MG display substring", value: "other mgmt"},
		{name: "shared display substring", value: "mgmt"},
		{name: "sub display substring", value: "subscr"},
		{name: "raw path substring", value: "subscriptions"},
		{name: "blank", value: ""},
	}
}

func TestResolveTopologies(t *testing.T) {
	topologies := [][]string{{mgA}, {mgA, mgB}, {sub1}, {sub1, rg1}, {mgA, sub1}}
	lookups := map[string]MGLookup{"lookup": fakeLookup, "nil": nil}

	for _, topology := range topologies {
		for _, filter := range topologyFilters() {
			for lookupName, lookup := range lookups {
				t.Run(fmt.Sprintf("%v/%s/%s", topology, filter.name, lookupName), func(t *testing.T) {
					checkTopology(t, topology, filter, lookup)
				})
			}
		}
	}
}

func checkTopology(t *testing.T, topology []string, filter topologyFilter, lookup MGLookup) {
	var roles []azure.Role
	for _, scope := range topology {
		roles = append(roles, role("Reader", scope))
	}
	req := Request{Roles: []string{"Reader"}, Scopes: []string{filter.value}}
	got, err := Resolve(t.Context(), roles, req, lookup)

	slices.Reverse(roles)
	reversed, reversedErr := Resolve(t.Context(), roles, req, lookup)
	if !reflect.DeepEqual(got, reversed) || !reflect.DeepEqual(err, reversedErr) {
		t.Errorf("result depends on role order: %+v, %v and %+v, %v", got, err, reversed, reversedErr)
	}

	wantEligibility, wantTrusted, wantErr := expectedCover(topology, filter, lookup != nil)
	if reflect.TypeOf(err) != reflect.TypeOf(wantErr) {
		t.Fatalf("error = %#v, want type %T", err, wantErr)
	}
	if wantErr != nil {
		if len(got) != 0 {
			t.Errorf("targets = %+v, want none", got)
		}
		return
	}
	if len(got) != 1 {
		t.Fatalf("got %d targets, want 1: %+v", len(got), got)
	}
	if got[0].Scope != filter.named {
		t.Errorf("target scope = %q, want the named scope %q", got[0].Scope, filter.named)
	}
	if got[0].Role.Scope != wantEligibility || got[0].Trusted != wantTrusted {
		t.Errorf("eligibility = %q trusted %v, want %q trusted %v",
			got[0].Role.Scope, got[0].Trusted, wantEligibility, wantTrusted)
	}
}

// expectedCover is the oracle: the eligibility that must be linked, or the type
// of error the request must fail with.
func expectedCover(topology []string, filter topologyFilter, hasLookup bool) (eligibility string, trusted bool, err error) {
	if filter.value == "" {
		return "", false, &ScopeRequiredError{}
	}
	if filter.named == "" || (filter.token && !slices.Contains(topology, filter.named)) {
		for _, scope := range topology {
			if strings.Contains(strings.ToLower(displays[scope]+" "+scope), strings.ToLower(filter.value)) {
				return "", false, &NotExactError{}
			}
		}
		return "", false, &NoMatchError{}
	}
	for _, scope := range filter.ancestors {
		if slices.Contains(topology, scope) {
			return scope, false, nil
		}
	}
	namesGroup := strings.HasPrefix(filter.named, "/providers/")
	switch {
	case namesGroup || !slices.Contains(topology, mgA):
		return "", false, &NoMatchError{}
	case filter.below:
		return "", false, &BelowSubscriptionError{}
	case !slices.Contains(topology, mgB):
		return mgA, true, nil
	case !hasLookup:
		return "", false, &AmbiguousError{}
	case filter.group == "":
		return "", false, &NoMatchError{}
	default:
		return filter.group, false, nil
	}
}
