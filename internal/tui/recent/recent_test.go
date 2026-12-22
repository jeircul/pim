package recent

import (
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/jeircul/pim/internal/state"
	"github.com/jeircul/pim/internal/tui/styles"
)

func TestEnterTargetsRecordedScope(t *testing.T) {
	const (
		subScope   = "/subscriptions/00000000-0000-0000-0000-000000000000"
		mgScope    = "/providers/Microsoft.Management/managementGroups/my-mgmt-group"
		scheduleID = mgScope + "/providers/Microsoft.Authorization/roleEligibilitySchedules/00000000-0000-0000-0000-000000000000"
	)
	tests := []struct {
		name             string
		scope            string
		eligibilityScope string
		scheduleID       string
	}{
		{"subscription under MG eligibility", subScope, mgScope, scheduleID},
		{"resource group under MG eligibility", subScope + "/resourceGroups/my-rg", mgScope, scheduleID},
		{"resource group under subscription eligibility", subScope + "/resourceGroups/my-rg", subScope, ""},
		{"management group", mgScope, mgScope, scheduleID},
		{"entry without eligibility scope", subScope, "", ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			store, err := state.New(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			store.AddRecentActivation(state.RecentActivation{
				Role:             "Reader",
				Scope:            tc.scope,
				EligibilityScope: tc.eligibilityScope,
				ScheduleID:       tc.scheduleID,
				Duration:         "1h",
				Justification:    "test",
			})

			m := New(styles.NewTheme(true), styles.DefaultKeyMap, store)
			_, cmd := m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
			if cmd == nil {
				t.Fatal("enter returned no command")
			}
			msg, ok := cmd().(ActivateMsg)
			if !ok {
				t.Fatalf("enter returned %T, want ActivateMsg", cmd())
			}
			if msg.Favorite.Scope != tc.scope {
				t.Errorf("Scope = %q, want %q", msg.Favorite.Scope, tc.scope)
			}
			if msg.Favorite.EligibilityScope != tc.eligibilityScope {
				t.Errorf("EligibilityScope = %q, want %q", msg.Favorite.EligibilityScope, tc.eligibilityScope)
			}
			if msg.Favorite.ScheduleID != tc.scheduleID {
				t.Errorf("ScheduleID = %q, want %q", msg.Favorite.ScheduleID, tc.scheduleID)
			}
		})
	}
}
