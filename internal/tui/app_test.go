package tui

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/jeircul/pim/internal/app"
	"github.com/jeircul/pim/internal/azure"
	"github.com/jeircul/pim/internal/state"
	"github.com/jeircul/pim/internal/tui/activate"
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
