package activate

import (
	"errors"
	"reflect"
	"testing"

	"github.com/jeircul/pim/internal/azure"
	"github.com/jeircul/pim/internal/resolve"
)

const (
	guid0 = "00000000-0000-0000-0000-000000000000"
	sub0  = "/subscriptions/" + guid0
	mgA   = "/providers/Microsoft.Management/managementGroups/my-mgmt-group"
	mgB   = "/providers/Microsoft.Management/managementGroups/my-other-mgmt-group"
)

func eligible(name, scope, display string) azure.Role {
	return azure.Role{
		RoleName:              name,
		RoleDefinitionID:      scope + "/providers/Microsoft.Authorization/roleDefinitions/" + name,
		Scope:                 scope,
		ScopeDisplay:          display,
		EligibilityScheduleID: scope + "/providers/Microsoft.Authorization/roleEligibilitySchedules/" + name,
	}
}

func TestAutoAdvance(t *testing.T) {
	roleA := eligible("Contributor", "/subscriptions/sub-1", "Sub One")
	roleB := eligible("Contributor", "/subscriptions/sub-2", "Sub Two")
	roleC := eligible("Reader", "/subscriptions/sub-1", "Sub One")
	roleD := eligible("Contributor", sub0, "GUID Sub")
	roleRG := eligible("Contributor", sub0+"/resourceGroups/my-rg", "my-rg")
	readerA := eligible("Reader", mgA, "My Mgmt Group")
	readerB := eligible("Reader", mgB, "Other Mgmt Group")
	readerTwin := readerA
	readerTwin.EligibilityScheduleID += "-twin"
	vaultReaderB := eligible("Key Vault Reader", mgB, "Other Mgmt Group")
	contributorA := eligible("Contributor", mgA, "My Mgmt Group")

	tests := []struct {
		name             string
		roles            []azure.Role
		roleFilter       []string
		scopeFilter      []string
		eligibilityScope string
		scheduleID       string
		autoSubmit       bool
		wantRole         *azure.Role
		// wantScope is the resolved target. Empty means the user picks the scope.
		wantScope string
		// wantErr is the type of the notice, or of the error in an auto-submit run.
		wantErr error
	}{
		{name: "no filters", roles: []azure.Role{roleA}},
		{name: "single role without scope", roles: []azure.Role{roleA, roleC}, roleFilter: []string{"Contributor"}, wantRole: &roleA},
		{name: "two roles without scope", roles: []azure.Role{roleA, roleB}, roleFilter: []string{"Contributor"}},
		{name: "schedule ID without scope", roles: []azure.Role{roleA, roleB}, roleFilter: []string{"Contributor"},
			scheduleID: roleB.EligibilityScheduleID, wantRole: &roleB},
		{name: "resource group role without scope", roles: []azure.Role{roleRG}, roleFilter: []string{"Contributor"}, wantRole: &roleRG},
		{name: "auto-submit never picks an unnamed resource group", roles: []azure.Role{roleRG}, roleFilter: []string{"Contributor"}, autoSubmit: true},
		{name: "ARM path", roles: []azure.Role{roleA, roleB}, roleFilter: []string{"Contributor"},
			scopeFilter: []string{"/subscriptions/sub-1"}, wantRole: &roleA, wantScope: roleA.Scope},
		{name: "exact display name", roles: []azure.Role{roleA, roleB}, roleFilter: []string{"Contributor"},
			scopeFilter: []string{"sub two"}, wantRole: &roleB, wantScope: roleB.Scope},
		{name: "substring of one display name", roles: []azure.Role{roleA, roleB}, roleFilter: []string{"Contributor"},
			scopeFilter: []string{"two"}, wantErr: &resolve.NotExactError{}},
		{name: "substring of both display names", roles: []azure.Role{roleA, roleB}, roleFilter: []string{"Contributor"},
			scopeFilter: []string{"sub"}, wantErr: &resolve.NotExactError{}},
		{name: "scope that matches nothing", roles: []azure.Role{roleA, roleB}, roleFilter: []string{"Contributor"},
			scopeFilter: []string{"nonexistent"}, wantErr: &resolve.NoMatchError{}},
		{name: "scope without role leaves the pick to the user", roles: []azure.Role{roleA}, scopeFilter: []string{"/subscriptions/sub-1"}},
		{name: "auto-submit scope without role", roles: []azure.Role{roleA}, scopeFilter: []string{"/subscriptions/sub-1"},
			autoSubmit: true, wantErr: &resolve.RoleRequiredError{}},
		{name: "bare GUID", roles: []azure.Role{roleA, roleD}, roleFilter: []string{"Contributor"},
			scopeFilter: []string{guid0}, wantRole: &roleD, wantScope: sub0},
		{name: "two management groups", roles: []azure.Role{readerA, readerB}, roleFilter: []string{"Reader"},
			scopeFilter: []string{guid0}, wantErr: &resolve.AmbiguousError{}},
		{name: "eligibility scope tells two management groups apart", roles: []azure.Role{readerA, readerB}, roleFilter: []string{"Reader"},
			scopeFilter: []string{guid0}, eligibilityScope: mgB, wantRole: &readerB, wantScope: sub0},
		{name: "schedule ID wins over eligibility scope", roles: []azure.Role{readerA, readerB}, roleFilter: []string{"Reader"},
			scopeFilter: []string{guid0}, eligibilityScope: mgB, scheduleID: readerA.EligibilityScheduleID, wantRole: &readerA, wantScope: sub0},
		{name: "eligibility scope never swaps the role for a partial name", roles: []azure.Role{readerA, vaultReaderB}, roleFilter: []string{"Reader"},
			scopeFilter: []string{guid0}, eligibilityScope: mgB, wantRole: &readerA, wantScope: sub0},
		{name: "single management group is trusted", roles: []azure.Role{contributorA, roleA, readerB}, roleFilter: []string{"Contributor"},
			scopeFilter: []string{guid0}, wantRole: &contributorA, wantScope: sub0},
		{name: "schedule ID tells twins apart", roles: []azure.Role{readerA, readerTwin}, roleFilter: []string{"Reader"},
			scopeFilter: []string{sub0}, scheduleID: readerTwin.EligibilityScheduleID, wantRole: &readerTwin, wantScope: sub0},
		{name: "unknown schedule ID falls back to the role", roles: []azure.Role{readerA}, roleFilter: []string{"Reader"},
			scopeFilter: []string{sub0}, scheduleID: "gone", wantRole: &readerA, wantScope: sub0},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			m := &RoleList{
				roles:            tc.roles,
				roleFilter:       tc.roleFilter,
				scopeFilter:      tc.scopeFilter,
				eligibilityScope: tc.eligibilityScope,
				scheduleID:       tc.scheduleID,
				autoSubmit:       tc.autoSubmit,
			}
			m.applyFilter()

			var role *azure.Role
			var scope string
			if cmd := m.autoAdvance(); cmd != nil {
				switch msg := cmd().(type) {
				case RoleListDoneMsg:
					role = &msg.Selected[0]
				case RoleListResolvedMsg:
					if len(msg.Targets) != 1 {
						t.Fatalf("got %d targets, want 1", len(msg.Targets))
					}
					role, scope = &msg.Targets[0].Role, msg.Targets[0].Scope
				case WizardFailedMsg:
					if !tc.autoSubmit {
						t.Errorf("WizardFailedMsg without auto-submit: %v", msg.Err)
					}
				}
			}
			if !reflect.DeepEqual(role, tc.wantRole) || scope != tc.wantScope {
				t.Errorf("got %+v at %q, want %+v at %q", role, scope, tc.wantRole, tc.wantScope)
			}
			if got := errors.Join(m.notice, m.err); (got == nil) != (tc.wantErr == nil) {
				t.Fatalf("error = %v, want type %T", got, tc.wantErr)
			}
			shown := m.notice
			if tc.autoSubmit {
				shown = m.err
			}
			if reflect.TypeOf(shown) != reflect.TypeOf(tc.wantErr) {
				t.Errorf("error = %#v, want type %T", shown, tc.wantErr)
			}
		})
	}
}

func TestLoadErrorFailsAnAutoSubmitRun(t *testing.T) {
	loadErr := errors.New("list roles")
	for _, autoSubmit := range []bool{true, false} {
		m := RoleList{autoSubmit: autoSubmit}
		m, cmd := m.Update(roleListLoadMsg{err: loadErr})
		if m.err != loadErr || (cmd != nil) != autoSubmit {
			t.Fatalf("autoSubmit %v: err = %v, sends a message = %v", autoSubmit, m.err, cmd != nil)
		}
		if !autoSubmit {
			continue
		}
		if msg, ok := cmd().(WizardFailedMsg); !ok || msg.Err != loadErr {
			t.Errorf("message = %#v, want WizardFailedMsg with the load error", msg)
		}
	}
}

func TestActiveKeyIgnoresDefinitionPrefix(t *testing.T) {
	const def = "/providers/Microsoft.Authorization/roleDefinitions/" + guid0
	if activeKey(sub0+def, sub0) != activeKey(def, sub0+"/") {
		t.Error("the same role at the same scope has two keys")
	}
	if activeKey(def, sub0) == activeKey(def, sub0+"/resourceGroups/my-rg") {
		t.Error("two scopes share one key")
	}
}
