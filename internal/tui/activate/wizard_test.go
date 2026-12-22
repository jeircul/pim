package activate

import (
	"slices"
	"strings"
	"testing"

	"charm.land/bubbles/v2/spinner"
	tea "charm.land/bubbletea/v2"

	"github.com/jeircul/pim/internal/azure"
	"github.com/jeircul/pim/internal/state"
	"github.com/jeircul/pim/internal/tui/styles"
)

func TestConfirmDoneRecordsHumanDuration(t *testing.T) {
	store, err := state.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	w := New(styles.NewTheme(true), styles.DefaultKeyMap, Deps{Store: store})
	w.lastMinutes = 90

	w.Update(ConfirmDoneMsg{Results: []Result{{
		RoleName: "Reader",
		Scope:    "/subscriptions/00000000-0000-0000-0000-000000000000",
	}}})

	acts := store.RecentActivations()
	if len(acts) != 1 {
		t.Fatalf("recorded %d activations, want 1", len(acts))
	}
	if acts[0].Duration != "1h30m" {
		t.Errorf("Duration = %q, want %q", acts[0].Duration, "1h30m")
	}
}

// wizardRun drives a Wizard without a terminal and records Activate calls as
// "schedule ID > target scope".
type wizardRun struct {
	Wizard
	calls []string
}

func startWizard(t *testing.T, deps Deps, roles ...azure.Role) *wizardRun {
	t.Helper()
	store, err := state.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	run := &wizardRun{}
	deps.Store = store
	deps.LoadRoles = func() ([]azure.Role, error) { return roles, nil }
	deps.Activate = func(role azure.Role, _, _ string, _ int, targetScope string) (string, error) {
		run.calls = append(run.calls, role.EligibilityScheduleID+" > "+targetScope)
		return targetScope, nil
	}
	run.Wizard = New(styles.NewTheme(true), styles.DefaultKeyMap, deps)
	run.send(roleListLoadMsg{roles: roles})
	return run
}

func (r *wizardRun) send(msg tea.Msg) {
	w, cmd := r.Update(msg)
	r.Wizard = w
	r.drain(cmd)
}

func (r *wizardRun) drain(cmd tea.Cmd) {
	if cmd == nil {
		return
	}
	switch msg := cmd().(type) {
	case tea.BatchMsg:
		for _, c := range msg {
			r.drain(c)
		}
	case spinner.TickMsg, WizardDoneMsg, WizardCancelMsg:
	default:
		r.send(msg)
	}
}

func submitDeps(role, scope string) Deps {
	return Deps{RoleFilter: []string{role}, ScopeFilter: []string{scope}, TimeStr: "1h", Justific: "test", AutoSubmit: true}
}

func TestAutoSubmitActivatesOnlyTheNamedScope(t *testing.T) {
	production := eligible("Reader", mgA, "Production")
	readerMG := eligible("Reader", mgA, "My Mgmt Group")
	readerSub := eligible("Reader", sub0, "my-subscription")
	readerRG := eligible("Reader", sub0+"/resourceGroups/my-rg", "my-rg")
	withSchedule := submitDeps("Reader", sub0)
	withSchedule.ScheduleID = readerMG.EligibilityScheduleID
	noScope := submitDeps("Reader", "")
	noScope.ScopeFilter = nil

	tests := []struct {
		name  string
		roles []azure.Role
		deps  Deps
		want  []string
		view  string
	}{
		{name: "partial management group name", roles: []azure.Role{production}, deps: submitDeps("Reader", "prod"), view: "not an exact match"},
		{name: "resource group under a management group eligibility", roles: []azure.Role{readerMG},
			deps: submitDeps("Reader", sub0+"/resourceGroups/my-rg"), view: "below a subscription"},
		{name: "partial resource group name", roles: []azure.Role{readerRG}, deps: submitDeps("Reader", "my-r"), view: "not an exact match"},
		{name: "resource group role with no named scope", roles: []azure.Role{readerRG}, deps: noScope, view: "Select role"},
		{name: "blank scope", roles: []azure.Role{readerSub}, deps: submitDeps("Reader", " "), view: "--scope is required"},
		{name: "favorite with the schedule ID of a management group role", roles: []azure.Role{readerMG, readerSub}, deps: withSchedule,
			want: []string{readerMG.EligibilityScheduleID + " > " + sub0}},
		{name: "resource group under a subscription eligibility", roles: []azure.Role{readerMG, readerSub},
			deps: submitDeps("Reader", sub0+"/resourceGroups/my-rg"),
			want: []string{readerSub.EligibilityScheduleID + " > " + sub0 + "/resourceGroups/my-rg"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			run := startWizard(t, tc.deps, tc.roles...)
			if !slices.EqualFunc(run.calls, tc.want, strings.EqualFold) {
				t.Errorf("Activate calls = %q, want %q", run.calls, tc.want)
			}
			if tc.want != nil {
				return
			}
			if view := run.View(); !strings.Contains(view, tc.view) {
				t.Errorf("view does not contain %q:\n%s", tc.view, view)
			}
			if run.step != stepRoleList {
				t.Errorf("step = %d, want the role list", run.step)
			}
		})
	}
}

func TestEnterDoesNothingInErrorState(t *testing.T) {
	run := startWizard(t, submitDeps("Readr", sub0), eligible("Owner", sub0, "my-subscription"))
	run.send(tea.KeyPressMsg{Code: tea.KeyEnter})
	if view := run.View(); len(run.calls) != 0 || !strings.Contains(view, "no eligible roles match --role") {
		t.Errorf("calls = %q, want none and an error view:\n%s", run.calls, view)
	}
}

func TestUnmatchedScopeOpensNoTree(t *testing.T) {
	run := startWizard(t, Deps{RoleFilter: []string{"Reader"}, ScopeFilter: []string{sub0}},
		eligible("Reader", "/subscriptions/sub-1", "Sub One"))
	for range 2 {
		if run.step != stepRoleList {
			t.Fatalf("step = %d, want the role list", run.step)
		}
		if view := run.View(); !strings.Contains(view, "no eligible roles match --scope") {
			t.Fatalf("view has no notice:\n%s", view)
		}
		run.send(tea.KeyPressMsg{Code: tea.KeyEnter})
	}
}

func TestPartialScopeFiltersTheListForAManualPick(t *testing.T) {
	run := startWizard(t, Deps{RoleFilter: []string{"Reader"}, ScopeFilter: []string{"prod"}},
		eligible("Owner", mgA, "Production"), eligible("Reader", mgA, "Production"), eligible("Reader", sub0, "my-subscription"))
	view := run.View()
	if !strings.Contains(view, "not an exact match") || strings.Contains(view, "Owner") || strings.Contains(view, "my-subscription") {
		t.Fatalf("want a notice and only Reader at Production:\n%s", view)
	}
	run.send(tea.KeyPressMsg{Code: tea.KeyEnter})
	if run.step != stepScopeTree || len(run.scopeTree.selected) != 0 {
		t.Errorf("step = %d with %d scopes selected, want an empty scope tree", run.step, len(run.scopeTree.selected))
	}
}

func TestManualPickTargetsTheNamedScope(t *testing.T) {
	run := startWizard(t, Deps{ScopeFilter: []string{guid0}}, eligible("Owner", mgA, "My Mgmt Group"), eligible("Reader", mgB, "Other Mgmt Group"))
	run.send(tea.KeyPressMsg{Code: tea.KeyDown})
	run.send(tea.KeyPressMsg{Code: tea.KeyEnter})
	if len(run.items) != 1 || run.items[0].role.RoleName != "Reader" || run.items[0].targetScope != sub0 {
		t.Errorf("items = %+v, want Reader at %s", run.items, sub0)
	}
}

func TestBackFromOptionsReplacesTheTarget(t *testing.T) {
	run := startWizard(t, Deps{RoleFilter: []string{"Reader"}, ScopeFilter: []string{guid0}},
		eligible("Owner", mgA, "My Mgmt Group"), eligible("Reader", mgA, "My Mgmt Group"))
	run.send(tea.KeyPressMsg{Code: tea.KeyEscape})
	if run.step != stepRoleList {
		t.Fatalf("step = %d, want the role list", run.step)
	}
	run.send(tea.KeyPressMsg{Code: tea.KeyEnter})
	if len(run.items) != 1 || run.items[0].role.RoleName != "Owner" || run.items[0].targetScope != sub0 {
		t.Errorf("items = %+v, want only Owner at %s", run.items, sub0)
	}
}

func TestBackFromOptionsReopensTheScopeTree(t *testing.T) {
	run := startWizard(t, Deps{RoleFilter: []string{"Reader"}}, eligible("Reader", mgA, "My Mgmt Group"))
	for range 2 {
		if run.step != stepScopeTree {
			t.Fatalf("step = %d, want the scope tree", run.step)
		}
		run.scopeTree.selected = map[string]bool{sub0: true}
		run.send(tea.KeyPressMsg{Code: tea.KeyEnter})
		if len(run.items) != 1 || run.items[0].targetScope != sub0 {
			t.Fatalf("items = %+v, want one at %s", run.items, sub0)
		}
		run.send(tea.KeyPressMsg{Code: tea.KeyEscape})
	}
}

func TestBackAfterSubmitKeepsTheConfirmStep(t *testing.T) {
	deps := submitDeps("Reader", sub0)
	deps.AutoSubmit = false
	run := startWizard(t, deps, eligible("Reader", sub0, "my-subscription"))
	w, submit := run.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if submit == nil {
		t.Fatal("Enter on the confirm step submits nothing")
	}
	for _, msg := range []tea.Msg{tea.KeyPressMsg{Code: tea.KeyEscape}, tea.KeyPressMsg{Code: 'q', Text: "q"}, autoConfirmMsg{}} {
		var cmd tea.Cmd
		if w, cmd = w.Update(msg); w.step != stepConfirm || cmd != nil {
			t.Fatalf("after %v: step = %d, sends a command = %v; want the confirm step and no command", msg, w.step, cmd != nil)
		}
	}
}
