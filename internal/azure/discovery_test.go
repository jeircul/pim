package azure

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

const (
	subA = "00000000-0000-0000-0000-00000000000a"
	subB = "00000000-0000-0000-0000-00000000000b"
)

// mgTree is a fake ARM transport: it maps a management group to its direct
// children and counts the requests for each group.
type mgTree struct {
	children map[string][]string
	status   func(mgID string, try int) int
	delay    time.Duration
	mu       sync.Mutex
	hits     map[string]int
}

func (m *mgTree) RoundTrip(r *http.Request) (*http.Response, error) {
	id := ManagementGroupIDFromScope(r.URL.Path)
	m.mu.Lock()
	if m.hits == nil {
		m.hits = map[string]int{}
	}
	m.hits[id]++
	try := m.hits[id]
	m.mu.Unlock()

	select {
	case <-time.After(m.delay):
	case <-r.Context().Done():
		return nil, r.Context().Err()
	}
	if m.status != nil {
		if code := m.status(id, try); code != http.StatusOK {
			return jsonResponse(code, `{"error":{"code":"Refused","message":"refused"}}`), nil
		}
	}
	var items []string
	for _, name := range m.children[id] {
		scope, kind := "/providers/Microsoft.Management/managementGroups/"+name, "managementgroup"
		if BareSubscriptionGUID(name) != "" {
			scope, kind = "/subscriptions/"+name, "subscription"
		}
		items = append(items, fmt.Sprintf(`{"id":%q,"name":%q,"type":%q}`, scope, name, kind))
	}
	return jsonResponse(http.StatusOK, `{"value":[`+strings.Join(items, ",")+`]}`), nil
}

func (m *mgTree) wantHits(t *testing.T, want map[string]int) {
	t.Helper()
	m.mu.Lock()
	defer m.mu.Unlock()
	for id, n := range want {
		if m.hits[id] != n {
			t.Errorf("requests for %s = %d, want %d", id, m.hits[id], n)
		}
	}
}

func subIDs(subs []Subscription) []string {
	var ids []string
	for _, s := range subs {
		ids = append(ids, s.ID)
	}
	slices.Sort(ids)
	return ids
}

func TestListAllSubscriptionsQueriesASharedManagementGroupOnce(t *testing.T) {
	for _, concurrent := range []bool{false, true} {
		t.Run(fmt.Sprintf("concurrent=%v", concurrent), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				tree := &mgTree{delay: time.Second, children: map[string][]string{
					"root-a": {"shared"},
					"root-b": {"shared"},
					"shared": {"leaf", subA},
					"leaf":   {subB},
				}}
				c := newClient(staticCredential{}, tree)
				walk := func(root string) {
					subs, parents, warnings, err := c.ListAllSubscriptionsUnderMG(t.Context(), root)
					if err != nil || len(warnings) != 0 {
						t.Errorf("%s: err = %v, warnings = %q; want none", root, err, warnings)
					}
					if got := subIDs(subs); !slices.Equal(got, []string{subA, subB}) {
						t.Errorf("%s: subscriptions = %q, want both", root, got)
					}
					if parents[subA] != "shared" || parents[subB] != "leaf" {
						t.Errorf("%s: parents = %v, want the direct parents", root, parents)
					}
				}
				for _, root := range []string{"root-a", "root-b"} {
					if concurrent {
						go walk(root)
					} else {
						walk(root)
					}
				}
				time.Sleep(time.Minute)
				tree.wantHits(t, map[string]int{"root-a": 1, "root-b": 1, "shared": 1, "leaf": 1})
			})
		})
	}
}

func TestListAllSubscriptionsReturnsEachSubscriptionOnce(t *testing.T) {
	tree := &mgTree{children: map[string][]string{
		"root":    {"child-b", "child-a", subA},
		"child-a": {strings.ToUpper(subA)},
		"child-b": {subA},
	}}
	subs, parents, _, err := newClient(staticCredential{}, tree).ListAllSubscriptionsUnderMG(t.Context(), "root")
	if err != nil {
		t.Fatal(err)
	}
	if len(subs) != 1 || parents[subA] != "child-a" {
		t.Errorf("subscriptions = %+v, parents = %v; want one, under child-a", subs, parents)
	}
}

func TestListAllSubscriptionsTriesAFailedManagementGroupAgain(t *testing.T) {
	tree := &mgTree{
		children: map[string][]string{"root": {"child"}, "child": {subA}},
		status: func(mgID string, try int) int {
			if mgID == "child" && try == 1 {
				return http.StatusForbidden
			}
			return http.StatusOK
		},
	}
	c := newClient(staticCredential{}, tree)
	subs, _, warnings, err := c.ListAllSubscriptionsUnderMG(t.Context(), "root")
	if err != nil || len(subs) != 0 || len(warnings) != 1 || !strings.Contains(warnings[0], "skip MG child") {
		t.Fatalf("first call = %v, %q, %v; want one warning for child", subs, warnings, err)
	}
	subs, _, warnings, err = c.ListAllSubscriptionsUnderMG(t.Context(), "root")
	if err != nil || len(subs) != 1 || len(warnings) != 0 {
		t.Errorf("second call = %v, %q, %v; want the subscription", subs, warnings, err)
	}
	tree.wantHits(t, map[string]int{"root": 1, "child": 2})
}

func TestListAllSubscriptionsSurvivesAnotherCallersCancel(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		tree := &mgTree{delay: 10 * time.Second, children: map[string][]string{"root": {subA}}}
		c := newClient(staticCredential{}, tree)
		leaderCtx, cancelLeader := context.WithCancel(t.Context())
		var leaderErr error
		go func() { _, _, _, leaderErr = c.ListAllSubscriptionsUnderMG(leaderCtx, "root") }()
		synctest.Wait()
		time.AfterFunc(time.Second, cancelLeader)

		subs, _, _, err := c.ListAllSubscriptionsUnderMG(t.Context(), "root")
		if err != nil || len(subs) != 1 {
			t.Errorf("waiter = %v, %v; want the subscription", subs, err)
		}
		synctest.Wait()
		if !errors.Is(leaderErr, context.Canceled) {
			t.Errorf("leader err = %v, want context.Canceled", leaderErr)
		}
		tree.wantHits(t, map[string]int{"root": 2})
	})
}

// TestClassifyChildResourcesBareTypes verifies the real PIM API type shapes (bare strings).
func TestClassifyChildResourcesBareTypes(t *testing.T) {
	resources := []childResource{
		{
			ID:   "/providers/Microsoft.Management/managementGroups/child-mg",
			Name: "child-mg",
			Type: "managementgroup",
			Properties: struct {
				DisplayName string `json:"displayName"`
			}{DisplayName: "Child MG"},
		},
		{
			ID:   "/subscriptions/00000000-0000-0000-0000-000000000000",
			Name: "00000000-0000-0000-0000-000000000000",
			Type: "subscription",
			Properties: struct {
				DisplayName string `json:"displayName"`
			}{DisplayName: "My Sub"},
		},
		{
			ID:   "/subscriptions/00000000-0000-0000-0000-000000000000/resourceGroups/my-rg",
			Name: "my-rg",
			Type: "resourcegroup",
		},
	}

	mgs, subs := classifyChildResources(resources)

	if len(mgs) != 1 {
		t.Fatalf("expected 1 management group, got %d", len(mgs))
	}
	if mgs[0].DisplayName != "Child MG" {
		t.Errorf("expected display name 'Child MG', got %q", mgs[0].DisplayName)
	}
	if len(subs) != 1 {
		t.Fatalf("expected 1 subscription, got %d", len(subs))
	}
	if subs[0].DisplayName != "My Sub" {
		t.Errorf("expected display name 'My Sub', got %q", subs[0].DisplayName)
	}
}

// TestClassifyChildResourcesNamespacedTypes verifies namespace-prefixed type strings also work.
func TestClassifyChildResourcesNamespacedTypes(t *testing.T) {
	resources := []childResource{
		{
			ID:   "/providers/Microsoft.Management/managementGroups/child-mg",
			Name: "child-mg",
			Type: "Microsoft.Management/managementGroups",
			Properties: struct {
				DisplayName string `json:"displayName"`
			}{DisplayName: "Child MG"},
		},
		{
			ID:   "/subscriptions/00000000-0000-0000-0000-000000000000",
			Name: "00000000-0000-0000-0000-000000000000",
			Type: "Microsoft.Resources/subscriptions",
			Properties: struct {
				DisplayName string `json:"displayName"`
			}{DisplayName: "My Sub"},
		},
		{
			ID:   "/subscriptions/00000000-0000-0000-0000-000000000000/resourceGroups/my-rg",
			Name: "my-rg",
			Type: "Microsoft.Resources/subscriptions/resourceGroups",
		},
	}

	mgs, subs := classifyChildResources(resources)

	if len(mgs) != 1 {
		t.Fatalf("expected 1 management group, got %d", len(mgs))
	}
	if len(subs) != 1 {
		t.Fatalf("expected 1 subscription, got %d: %+v", len(subs), subs)
	}
}

// TestClassifyChildResourcesRGsSkipped verifies resource groups are always skipped.
func TestClassifyChildResourcesRGsSkipped(t *testing.T) {
	resources := []childResource{
		{ID: "/subscriptions/aaa/resourceGroups/rg1", Name: "rg1", Type: "resourcegroup"},
		{ID: "/subscriptions/aaa/resourceGroups/rg2", Name: "rg2", Type: "Microsoft.Resources/subscriptions/resourceGroups"},
	}
	mgs, subs := classifyChildResources(resources)
	if len(mgs) != 0 || len(subs) != 0 {
		t.Fatalf("expected no results, got mgs=%d subs=%d", len(mgs), len(subs))
	}
}
