package activate

import (
	"errors"
	"fmt"
	"image/color"
	"regexp"
	"slices"
	"strings"
	"testing"

	"charm.land/bubbles/v2/spinner"
	tea "charm.land/bubbletea/v2"

	"github.com/jeircul/pim/internal/azure"
	"github.com/jeircul/pim/internal/resolve"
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
		Outcome:  azure.Outcome{Kind: azure.OutcomeActivated},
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
// "schedule ID > target scope". Azure refuses resource groups when refuseRG is set.
// The first call at another scope returns outcome, and each repeat is already active.
type wizardRun struct {
	Wizard
	calls    []string
	refuseRG bool
	outcome  azure.Outcome
	results  []Result
}

func startWizard(t *testing.T, deps Deps, roles ...azure.Role) *wizardRun {
	t.Helper()
	run := newWizard(t, deps, roles...)
	run.send(roleListLoadMsg{roles: roles})
	return run
}

func newWizard(t *testing.T, deps Deps, roles ...azure.Role) *wizardRun {
	t.Helper()
	store, err := state.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	run := &wizardRun{outcome: azure.Outcome{Kind: azure.OutcomeActivated}}
	deps.Store = store
	deps.LoadRoles = func() ([]azure.Role, error) { return roles, nil }
	deps.Activate = func(role azure.Role, _, _ string, _ int, targetScope string) (azure.Outcome, error) {
		call := role.EligibilityScheduleID + " > " + targetScope
		repeat := slices.Contains(run.calls, call)
		run.calls = append(run.calls, call)
		if run.refuseRG && azure.IsResourceGroupScope(targetScope) {
			return azure.Outcome{}, errors.New("refused")
		}
		if repeat {
			return azure.Outcome{Kind: azure.OutcomeAlreadyActive}, nil
		}
		return run.outcome, nil
	}
	run.Wizard = New(styles.NewTheme(true), styles.DefaultKeyMap, deps)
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
	case WizardDoneMsg:
		r.results = msg.Results
	case spinner.TickMsg, WizardCancelMsg:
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
			deps: submitDeps("Reader", sub0+"/resourceGroups/my-rg"),
			want: []string{readerMG.EligibilityScheduleID + " > " + sub0 + "/resourceGroups/my-rg"}},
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

func TestTimeOutsideTheGridStaysSelected(t *testing.T) {
	run := startWizard(t, Deps{RoleFilter: []string{"Reader"}, ScopeFilter: []string{sub0}, TimeStr: "12h"},
		eligible("Reader", sub0, "my-subscription"))
	if view := run.View(); !strings.Contains(view, "● 12h") {
		t.Errorf("view does not select 12h:\n%s", view)
	}
}

func TestAutoSubmitFailsOnAnInvalidDuration(t *testing.T) {
	deps := submitDeps("Reader", sub0)
	deps.TimeStr = "25h"
	w := newWizard(t, deps).Wizard
	_, cmd := w.Update(RoleListResolvedMsg{Targets: []resolve.Target{{Role: eligible("Reader", sub0, "my-subscription"), Scope: sub0}}})
	if cmd == nil {
		t.Fatal("no command, want WizardFailedMsg")
	}
	if msg, ok := cmd().(WizardFailedMsg); !ok || !strings.Contains(msg.Err.Error(), "out of range") {
		t.Errorf("message = %#v, want WizardFailedMsg with a range error", msg)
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

func TestRefusedResourceGroupFailsAtTheNamedScope(t *testing.T) {
	const rg = sub0 + "/resourcegroups/my-rg"
	role := eligible("Reader", sub0, "my-subscription")
	for _, autoSubmit := range []bool{false, true} {
		t.Run(fmt.Sprintf("AutoSubmit %v", autoSubmit), func(t *testing.T) {
			deps := submitDeps("Reader", rg)
			deps.AutoSubmit = autoSubmit
			deps.Silent = true
			run := newWizard(t, deps, role)
			run.refuseRG = true
			run.send(roleListLoadMsg{roles: []azure.Role{role}})
			if !autoSubmit {
				run.send(tea.KeyPressMsg{Code: tea.KeyEnter})
			}

			if want := []string{role.EligibilityScheduleID + " > " + rg}; !slices.Equal(run.calls, want) {
				t.Errorf("Activate calls = %q, want %q", run.calls, want)
			}
			if len(run.results) != 1 || run.results[0].Scope != rg || run.results[0].Err == nil {
				t.Errorf("results = %+v, want one failure at %s", run.results, rg)
			}
			if recents := run.deps.Store.RecentActivations(); len(recents) != 0 {
				t.Errorf("recents = %+v, want none", recents)
			}
			if view := run.View(); !strings.Contains(view, "failed: refused") {
				t.Errorf("want the error in the view:\n%s", view)
			}
		})
	}
}

func TestScopeTreePick(t *testing.T) {
	const rg = sub0 + "/resourcegroups/my-rg"
	readerMG := eligible("Reader", mgA, "My Mgmt Group")
	readerSub := eligible("Reader", sub0, "my-subscription")
	tests := []struct {
		name     string
		role     azure.Role
		pick     string
		want     []string
		wantStep wizardStep
		view     string
	}{
		{"resource group under a management group", readerMG, rg, []string{rg}, stepConfirm, "failed: refused"},
		{"resource group under a subscription", readerSub, rg, []string{rg}, stepConfirm, "failed: refused"},
		{"subscription under a management group", readerMG, sub0, []string{sub0}, stepConfirm, "activated"},
		{"child management group", readerMG, mgB, []string{mgB}, stepConfirm, "activated"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			deps := submitDeps("Reader", "")
			deps.ScopeFilter = nil
			run := startWizard(t, deps, tc.role)
			run.refuseRG = true
			if run.step != stepScopeTree {
				t.Fatalf("step = %d, want the scope tree", run.step)
			}
			run.scopeTree.selected = map[string]bool{tc.pick: true}
			run.send(tea.KeyPressMsg{Code: tea.KeyEnter})

			var want []string
			for _, scope := range tc.want {
				want = append(want, tc.role.EligibilityScheduleID+" > "+scope)
			}
			if !slices.Equal(run.calls, want) {
				t.Errorf("Activate calls = %q, want %q", run.calls, want)
			}
			if view := run.View(); run.step != tc.wantStep || !strings.Contains(view, tc.view) {
				t.Errorf("step = %d, want %d and %q in the view:\n%s", run.step, tc.wantStep, tc.view, view)
			}
		})
	}
}

func TestScopeTreeNoticeKeepsTheCursorVisible(t *testing.T) {
	st := newTestScopeTree(nil)
	st.width, st.height = 40, 12
	var subs []azure.Subscription
	for i := range 10 {
		subs = append(subs, azure.Subscription{ID: guid0, DisplayName: "my-subscription-" + string(rune('a'+i))})
	}
	st, _ = st.Update(scopeChildrenMsg{parentScope: st.root.scope, subs: subs})
	for range 5 {
		st, _ = st.Update(tea.KeyPressMsg{Code: tea.KeyDown})
	}
	before := strings.Count(st.View(), "\n")

	st = st.withNotice(errors.New(strings.Repeat("refused ", 8)))
	view := st.View()
	if !strings.Contains(view, "refused") || !strings.Contains(view, "my-subscription-e") || strings.Count(view, "\n") > before {
		t.Errorf("want the notice and the cursor row in at most %d lines:\n%s", before, view)
	}
	st, _ = st.Update(tea.KeyPressMsg{Code: tea.KeySpace})
	if strings.Contains(st.View(), "refused") {
		t.Error("a new selection keeps the old notice")
	}
}

func TestWizardReportsTheOutcome(t *testing.T) {
	tests := []struct {
		kind       azure.OutcomeKind
		view       string
		wantRecord bool
	}{
		{azure.OutcomeActivated, "activated", true},
		{azure.OutcomePending, "requested, not active yet", true},
		{azure.OutcomePendingApproval, "requested, awaiting approval", false},
		{azure.OutcomeAlreadyActive, "already active, no change", false},
		{azure.OutcomeAlreadyRequested, "already requested, no change", false},
		{azure.OutcomeOther, "requested, unknown Azure status", false},
	}
	for _, tc := range tests {
		t.Run(tc.view, func(t *testing.T) {
			role := eligible("Reader", sub0, "my-subscription")
			run := newWizard(t, submitDeps("Reader", sub0), role)
			run.outcome = azure.Outcome{Kind: tc.kind}
			run.send(roleListLoadMsg{roles: []azure.Role{role}})

			if view := run.View(); !strings.Contains(view, tc.view) || strings.Contains(view, "✓ "+tc.view) != tc.wantRecord {
				t.Errorf("want %q in the view, with a check mark = %v:\n%s", tc.view, tc.wantRecord, view)
			}
			if len(run.results) != 1 || run.results[0].Err != nil || run.results[0].Outcome != run.outcome {
				t.Errorf("results = %+v, want one with outcome %+v", run.results, run.outcome)
			}
			if n := len(run.deps.Store.RecentActivations()); (n == 1) != tc.wantRecord {
				t.Errorf("recorded %d activations, want a record = %v", n, tc.wantRecord)
			}
		})
	}
}

func TestEscClearsTheFilterBeforeItLeavesTheStep(t *testing.T) {
	esc := tea.KeyPressMsg{Code: tea.KeyEscape}
	filterState := map[wizardStep]func(Wizard) (bool, string, int){
		stepRoleList: func(w Wizard) (bool, string, int) {
			return w.roleList.filtering, w.roleList.filter, len(w.roleList.visible)
		},
		stepScopeTree: func(w Wizard) (bool, string, int) {
			return w.scopeTree.filtering, w.scopeTree.filter, len(w.scopeTree.flat)
		},
	}
	for _, step := range []wizardStep{stepRoleList, stepScopeTree} {
		for _, applied := range []bool{false, true} {
			t.Run(fmt.Sprintf("step %d, applied %v", step, applied), func(t *testing.T) {
				run := startWizard(t, Deps{}, eligible("Reader", mgA, "My Mgmt Group"))
				if step == stepScopeTree {
					run.send(tea.KeyPressMsg{Code: tea.KeyEnter})
				}
				for _, r := range "/zq" {
					run.send(tea.KeyPressMsg{Code: r, Text: string(r)})
				}
				if applied {
					run.send(tea.KeyPressMsg{Code: tea.KeyEnter})
				}
				if filtering, filter, rows := filterState[step](run.Wizard); filtering == applied || filter != "zq" || rows != 0 {
					t.Fatalf("filtering = %v, filter = %q, rows = %d; want %v, zq and no rows", filtering, filter, rows, !applied)
				}

				w, cmd := run.Update(esc)
				if filtering, filter, rows := filterState[step](w); w.step != step || cmd != nil || filtering || filter != "" || rows != 1 {
					t.Fatalf("after the first esc: step = %d, command = %v, filtering = %v, filter = %q, rows = %d; want step %d with no filter", w.step, cmd != nil, filtering, filter, rows, step)
				}

				w, cmd = w.Update(esc)
				if step == stepScopeTree {
					if w.step != stepRoleList {
						t.Errorf("after the second esc: step = %d, want the role list", w.step)
					}
					return
				}
				if cmd == nil {
					t.Fatal("the second esc sends nothing, want WizardCancelMsg")
				}
				msg := cmd()
				if _, ok := msg.(WizardCancelMsg); !ok {
					t.Errorf("the second esc sends %T, want WizardCancelMsg", msg)
				}
			})
		}
	}
}

func TestWithThemeReachesEveryStep(t *testing.T) {
	dark := styles.NewTheme(true)
	role := eligible("Reader", mgA, "My Mgmt Group")
	run := startWizard(t, Deps{}, role)
	run.send(tea.KeyPressMsg{Code: tea.KeyEnter})
	w := run.Wizard
	w.scopeTree.root.loading = true
	w.options = NewOptions(dark, styles.DefaultKeyMap, 60, nil, "")
	w.confirm = NewConfirm(dark, styles.DefaultKeyMap, []activationItem{{role: role, targetScope: sub0, status: statusRunning}}, 60, "test", "p", nil)
	loading := New(dark, styles.DefaultKeyMap, w.deps)

	for name, w := range map[string]Wizard{"loading": loading, "loaded": w} {
		w = w.WithTheme(styles.NewTheme(false))
		for step := stepRoleList; step <= stepConfirm; step++ {
			if name == "loading" && step != stepRoleList {
				continue
			}
			w.step = step
			view := w.View()
			for _, c := range []color.Color{dark.Accent, dark.Muted, dark.Success} {
				r, g, b, _ := c.RGBA()
				if strings.Contains(view, fmt.Sprintf("38;2;%d;%d;%d", r>>8, g>>8, b>>8)) {
					t.Errorf("%s: step %d uses the dark color %v", name, step, c)
				}
			}
		}
	}
}

func TestStatusBarHintsNameTheKeysThatWork(t *testing.T) {
	enter, esc, q := tea.KeyPressMsg{Code: tea.KeyEnter}, tea.KeyPressMsg{Code: tea.KeyEscape}, tea.KeyPressMsg{Code: 'q', Text: "q"}
	ansi := regexp.MustCompile(`\x1b\[[0-9;]*m`)
	bar := func(w Wizard) string {
		lines := strings.Split(strings.TrimSpace(ansi.ReplaceAllString(w.View(), "")), "\n")
		return lines[len(lines)-1]
	}
	check := func(w Wizard, want, wrong []string) {
		t.Helper()
		for _, hint := range want {
			if !strings.Contains(bar(w), hint) {
				t.Errorf("step %d: bar %q does not contain %q", w.step, bar(w), hint)
			}
		}
		for _, hint := range wrong {
			if strings.Contains(bar(w), hint) {
				t.Errorf("step %d: bar %q contains %q", w.step, bar(w), hint)
			}
		}
	}

	run := startWizard(t, Deps{Justific: "test"}, eligible("Reader", mgA, "My Mgmt Group"))
	check(run.Wizard, []string{"enter select", "esc back"}, []string{"q quit"})
	if _, cmd := run.Update(q); cmd == nil {
		t.Error("q on the role list does nothing, want WizardCancelMsg")
	} else if _, ok := cmd().(WizardCancelMsg); !ok {
		t.Error("q on the role list does not go back")
	}

	run.send(enter)
	check(run.Wizard, []string{"space toggle", "enter confirm", "esc back"}, []string{"→ confirm", "enter select"})
	run.send(tea.KeyPressMsg{Code: tea.KeySpace, Text: " "})
	run.send(enter)
	if run.step != stepOptions {
		t.Fatalf("step = %d after enter on the scope tree, want the options", run.step)
	}

	check(run.Wizard, []string{"enter next", "esc back"}, []string{"q quit", "enter select"})
	run.send(enter)
	check(run.Wizard, []string{"enter next"}, []string{"esc back"})
	if w, _ := run.Update(esc); w.step != stepOptions || !w.options.focusJust {
		t.Errorf("step = %d after esc in the justification field, want the field to keep the focus", w.step)
	}
	run.send(enter)
	if run.step != stepConfirm {
		t.Fatalf("step = %d after enter on the options, want the confirm step", run.step)
	}

	check(run.Wizard, []string{"enter confirm", "esc back", "q quit"}, []string{"← back", "q cancel"})
	if _, cmd := run.Update(q); cmd == nil {
		t.Error("q on the confirm step does nothing, want a quit")
	} else if _, ok := cmd().(tea.QuitMsg); !ok {
		t.Error("q on the confirm step does not quit")
	}
	if w, _ := run.Update(esc); w.step != stepOptions {
		t.Errorf("step = %d after esc on the confirm step, want the options", w.step)
	}
}
