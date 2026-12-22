package tui

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/jeircul/pim/internal/app"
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

func TestWizardDepsEntryWinsOverFlags(t *testing.T) {
	cfg := app.Config{Roles: []string{"Owner"}, Scopes: []string{"my-mgmt-group"}}
	tests := []struct {
		name       string
		fav        *state.Favorite
		wantRoles  []string
		wantScopes []string
	}{
		{"no entry", nil, cfg.Roles, cfg.Scopes},
		{"entry with role and scope", &state.Favorite{Role: "Reader", Scope: sub0}, []string{"Reader"}, []string{sub0}},
		{"entry without scope", &state.Favorite{Role: "Reader"}, []string{"Reader"}, cfg.Scopes},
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
		})
	}
}

func TestWizardFailure(t *testing.T) {
	for _, favorite := range []bool{true, false} {
		m := newTestApp(t, app.Config{})
		m.screen = ScreenActivate
		m.favoritePending = favorite

		next, _ := m.Update(activate.WizardFailedMsg{Err: errors.New("no target")})
		m = next.(AppModel)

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
