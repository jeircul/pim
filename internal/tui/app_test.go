package tui

import (
	"errors"
	"fmt"
	"image/color"
	"reflect"
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/jeircul/pim/internal/app"
	"github.com/jeircul/pim/internal/azure"
	"github.com/jeircul/pim/internal/state"
	"github.com/jeircul/pim/internal/tui/activate"
	"github.com/jeircul/pim/internal/tui/deactivate"
	"github.com/jeircul/pim/internal/tui/status"
)

const sub0 = "/subscriptions/00000000-0000-0000-0000-000000000000"

func newTestApp(t *testing.T, cfg app.Config) AppModel {
	t.Helper()
	store, err := state.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	m, err := New(&app.App{Store: store, Config: cfg}, t.Context(), func() {})
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func TestWizardDepsEntryReplacesFlags(t *testing.T) {
	cfg := app.Config{Roles: []string{"Owner"}, Scopes: []string{"my-mgmt-group"}, TimeStr: "8h", Justification: "flag"}
	tests := []struct {
		name         string
		fav          *state.Favorite
		wantRoles    []string
		wantScopes   []string
		wantTime     string
		wantJustific string
	}{
		{"no entry", nil, cfg.Roles, cfg.Scopes, "8h", "flag"},
		{"complete entry", &state.Favorite{Role: "Reader", Scope: sub0, Duration: "1h", Justification: "entry"},
			[]string{"Reader"}, []string{sub0}, "1h", "entry"},
		{"entry with only a role", &state.Favorite{Role: "Reader"}, []string{"Reader"}, nil, "", ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			m := newTestApp(t, cfg)
			deps := m.wizardDeps(tc.fav)
			if !slices.Equal(deps.RoleFilter, tc.wantRoles) {
				t.Errorf("RoleFilter = %q, want %q", deps.RoleFilter, tc.wantRoles)
			}
			if !slices.Equal(deps.ScopeFilter, tc.wantScopes) {
				t.Errorf("ScopeFilter = %q, want %q", deps.ScopeFilter, tc.wantScopes)
			}
			if deps.TimeStr != tc.wantTime || deps.Justific != tc.wantJustific {
				t.Errorf("TimeStr, Justific = %q, %q; want %q, %q", deps.TimeStr, deps.Justific, tc.wantTime, tc.wantJustific)
			}
		})
	}
}

// send passes msg to m and returns the next model with the message of its command.
func send(t *testing.T, m AppModel, msg tea.Msg) (AppModel, tea.Msg) {
	t.Helper()
	next, cmd := m.Update(msg)
	if cmd == nil {
		return next.(AppModel), nil
	}
	return next.(AppModel), cmd()
}

// openWizard sends a message that must open the wizard. It does not run the
// command, which loads the roles from Azure.
func openWizard(t *testing.T, m AppModel, msg tea.Msg) AppModel {
	t.Helper()
	next, _ := m.Update(msg)
	m = next.(AppModel)
	if m.screen != ScreenActivate {
		t.Fatalf("screen = %d after %T, want the wizard", m.screen, msg)
	}
	return m
}

func TestActivationRouting(t *testing.T) {
	press := func(r rune) tea.KeyPressMsg { return tea.KeyPressMsg{Code: r, Text: string(r)} }
	tests := []struct {
		name       string
		keys       []tea.KeyPressMsg
		autoSubmit bool
	}{
		{"favorite shortcut", []tea.KeyPressMsg{press('1')}, true},
		{"recent entry", []tea.KeyPressMsg{press('R'), {Code: tea.KeyEnter}}, false},
		{"manual wizard", []tea.KeyPressMsg{press('a')}, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			m := newTestApp(t, app.Config{})
			if err := m.a.Store.AddFavorite(state.Favorite{Label: "my-favorite", Role: "Reader", Scope: sub0, Duration: "1h", Justification: "test", Key: 1}); err != nil {
				t.Fatal(err)
			}
			m.a.Store.AddRecentActivation(state.RecentActivation{Role: "Reader", Scope: sub0, Duration: "1h", Justification: "test"})
			m, _ = send(t, m, userReadyMsg{principalID: "p"})

			var msg tea.Msg
			for _, k := range tc.keys {
				m, msg = send(t, m, k)
			}
			m = openWizard(t, m, msg)
			if manual := strings.Contains(m.wizardModel.View(), "1. roles"); manual == tc.autoSubmit {
				t.Errorf("wizard shows its steps = %v, want %v", manual, !tc.autoSubmit)
			}

			m, msg = send(t, m, activate.WizardDoneMsg{Results: []activate.Result{
				{RoleName: "Reader", Scope: sub0, Outcome: azure.Outcome{Kind: azure.OutcomeActivated}},
			}})
			const result = "activated: Reader @ " + sub0
			if _, quits := msg.(tea.QuitMsg); quits == tc.autoSubmit {
				t.Errorf("quits = %v, want %v", quits, !tc.autoSubmit)
			}
			if got := strings.Contains(m.exitSummary, result); got == tc.autoSubmit {
				t.Errorf("exitSummary = %q, want the result = %v", m.exitSummary, !tc.autoSubmit)
			}
			if tc.autoSubmit && (m.screen != ScreenDashboard || m.favoritePending || !strings.Contains(m.dashboardModel.View(), result)) {
				t.Errorf("screen = %d, pending = %v; want the dashboard with the notice %q:\n%s", m.screen, m.favoritePending, result, m.dashboardModel.View())
			}
		})
	}
}

func TestWizardFailure(t *testing.T) {
	for _, favorite := range []bool{true, false} {
		m := newTestApp(t, app.Config{})
		m.screen = ScreenActivate
		m.favoritePending = favorite

		next, cmd := m.Update(activate.WizardFailedMsg{Err: errors.New("no target")})
		m = next.(AppModel)
		if quits := cmd != nil; quits == favorite || quits != (m.exitErr != nil) || quits != strings.Contains(m.exitSummary, "no target") {
			t.Errorf("favorite %v: quits = %v, exitErr = %v, exitSummary = %q", favorite, quits, m.exitErr, m.exitSummary)
		}

		want := ScreenActivate
		if favorite {
			want = ScreenDashboard
		}
		if m.screen != want || m.favoritePending {
			t.Errorf("favorite %v: screen = %d, pending = %v; want screen %d, not pending", favorite, m.screen, m.favoritePending, want)
		}
		if got := strings.Contains(m.dashboardModel.View(), "no target"); got != favorite {
			t.Errorf("favorite %v: dashboard shows the error = %v", favorite, got)
		}
	}
}

func TestActivationSummaryReportsTheOutcome(t *testing.T) {
	result := func(kind azure.OutcomeKind, err error) activate.Result {
		return activate.Result{RoleName: "Reader", Scope: sub0, Outcome: azure.Outcome{Kind: kind}, Err: err}
	}
	at := ": Reader @ " + sub0 + "\n"
	failed := result(azure.OutcomeOther, errors.New("refused"))
	tests := []struct {
		name    string
		results []activate.Result
		want    string
		wantErr bool
	}{
		{"activated", []activate.Result{result(azure.OutcomeActivated, nil)}, "activated" + at + azure.RefreshHint + "\n", false},
		{"pending approval", []activate.Result{result(azure.OutcomePendingApproval, nil)}, "requested, awaiting approval" + at, false},
		{"already active", []activate.Result{result(azure.OutcomeAlreadyActive, nil)}, "already active, no change" + at, false},
		{"failed", []activate.Result{failed}, "failed:  Reader @ " + sub0 + " — refused\n", true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := buildActivationSummary(tc.results)
			if got != tc.want || (err != nil) != tc.wantErr {
				t.Errorf("summary, err = %q, %v; want %q, error = %v", got, err, tc.want, tc.wantErr)
			}
		})
	}
}

func TestInitRequestsTheBackgroundColor(t *testing.T) {
	want := reflect.ValueOf(tea.RequestBackgroundColor).Pointer()
	for _, command := range []string{"", app.CmdActivate} {
		batch, ok := newTestApp(t, app.Config{Command: command}).Init()().(tea.BatchMsg)
		if !ok || !slices.ContainsFunc(batch, func(c tea.Cmd) bool { return reflect.ValueOf(c).Pointer() == want }) {
			t.Errorf("command %q: Init does not request the background color", command)
		}
	}
}

func TestBackgroundColorReachesEveryScreen(t *testing.T) {
	m := newTestApp(t, app.Config{})
	m.width, m.height = 80, 40
	m.statusModel = status.New(m.theme, m.keys, nil)
	m.wizardModel = activate.New(m.theme, m.keys, activate.Deps{Store: m.a.Store})
	m.deactivateModel = deactivate.New(m.theme, m.keys, "p", nil, nil)

	for _, bg := range []struct {
		name  string
		color color.Color
		other Theme
	}{{"light", color.White, NewTheme(true)}, {"dark", color.Black, NewTheme(false)}} {
		m, _ = send(t, m, tea.BackgroundColorMsg{Color: bg.color})
		for screen := ScreenDashboard; screen <= ScreenRecent; screen++ {
			m.screen = screen
			view := m.View().Content
			for _, c := range []color.Color{bg.other.Accent, bg.other.Muted, bg.other.Success} {
				r, g, b, _ := c.RGBA()
				if strings.Contains(view, fmt.Sprintf("38;2;%d;%d;%d", r>>8, g>>8, b>>8)) {
					t.Errorf("%s background: screen %q uses color %v of the other theme", bg.name, titleOf(screen), c)
				}
			}
		}
	}
}
