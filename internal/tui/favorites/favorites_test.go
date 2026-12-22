package favorites

import (
	"regexp"
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/jeircul/pim/internal/state"
	"github.com/jeircul/pim/internal/tui/styles"
)

func newTestModel(t *testing.T, favs ...state.Favorite) Model {
	t.Helper()
	store, err := state.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range favs {
		if err := store.AddFavorite(f); err != nil {
			t.Fatal(err)
		}
	}
	return New(styles.NewTheme(true), styles.DefaultKeyMap, store)
}

func typeText(m Model, text string) Model {
	for _, r := range text {
		m, _ = m.Update(tea.KeyPressMsg{Code: r, Text: string(r)})
	}
	return m
}

func TestEditorTakesEveryPrintableKey(t *testing.T) {
	const text = "jk my Språk? q"
	m := typeText(newTestModel(t), "n"+text)
	if m.edit.Label != text || m.editFld != fieldLabel {
		t.Fatalf("Label = %q in field %d, want %q in field %d", m.edit.Label, m.editFld, text, fieldLabel)
	}
	m = typeText(m, "å")
	m, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyBackspace})
	if m.edit.Label != text {
		t.Errorf("Label = %q after backspace, want %q", m.edit.Label, text)
	}
}

func TestRenameReplacesTheFavorite(t *testing.T) {
	first, second := state.Favorite{Label: "a", Role: "Reader", Key: 1}, state.Favorite{Label: "b", Role: "Owner", Key: 2}
	renamed := second
	renamed.Label = "bc"
	for _, tc := range []struct {
		name string
		keys []tea.KeyPressMsg
		want []state.Favorite
		view string
	}{
		{"new label", []tea.KeyPressMsg{{Code: 'c', Text: "c"}}, []state.Favorite{first, renamed}, "bc"},
		{"label of another favorite", []tea.KeyPressMsg{{Code: tea.KeyBackspace}, {Code: 'a', Text: "a"}},
			[]state.Favorite{first, second}, `label "a" is in use`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := typeText(newTestModel(t, first, second), "je")
			for _, k := range append(tc.keys, tea.KeyPressMsg{Code: tea.KeyEnter}) {
				m, _ = m.Update(k)
			}
			if got := m.store.Favorites(); !slices.Equal(got, tc.want) {
				t.Errorf("favorites = %+v, want %+v", got, tc.want)
			}
			if view := m.View(); !strings.Contains(view, tc.view) {
				t.Errorf("view does not contain %q:\n%s", tc.view, view)
			}
		})
	}
}

func TestNewFavoriteRefusesALabelInUse(t *testing.T) {
	have := state.Favorite{Label: "a", Role: "Reader", Key: 1}
	m := typeText(newTestModel(t, have), "na")
	m, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if got := m.store.Favorites(); !slices.Equal(got, []state.Favorite{have}) {
		t.Errorf("favorites = %+v, want only %+v", got, have)
	}
	if view := m.View(); !m.Editing() || !strings.Contains(view, `label "a" is in use`) {
		t.Errorf("editing = %v, want the editor with the error:\n%s", m.Editing(), view)
	}

	m = typeText(m, "b")
	m, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if got := m.store.Favorites(); m.Editing() || !slices.Equal(got, []state.Favorite{have, {Label: "ab"}}) {
		t.Errorf("editing = %v, favorites = %+v; want the list with a second favorite", m.Editing(), got)
	}
}

func TestDeleteRemovesOnlyTheSelectedFavorite(t *testing.T) {
	first, second := state.Favorite{Label: "a", Role: "Reader"}, state.Favorite{Label: "a", Role: "Owner"}
	for _, tc := range []struct {
		keys string
		want state.Favorite
	}{{"xy", second}, {"jxy", first}} {
		m := newTestModel(t)
		m.store.Config.Favorites = []state.Favorite{first, second}
		m = typeText(m, tc.keys)
		if got := m.store.Favorites(); !slices.Equal(got, []state.Favorite{tc.want}) || m.cursor != 0 || m.saveErr != nil {
			t.Errorf("keys %q: favorites = %+v, cursor = %d, error = %v; want only %+v", tc.keys, got, m.cursor, m.saveErr, tc.want)
		}
	}
}

func TestStatusBarsNameEnterOnce(t *testing.T) {
	ansi := regexp.MustCompile(`\x1b\[[0-9;]*m`)
	list := newTestModel(t)
	for want, m := range map[string]Model{"enter activate": list, "enter save": typeText(list, "n")} {
		view := ansi.ReplaceAllString(m.View(), "")
		if !strings.Contains(view, want) || strings.Count(view, "enter ") != 1 {
			t.Errorf("view does not name enter once, as %q:\n%s", want, view)
		}
	}
}

func TestEditOfRoleOrScopeForgetsTheEligibility(t *testing.T) {
	const (
		sub = "/subscriptions/00000000-0000-0000-0000-000000000000"
		mg  = "/providers/Microsoft.Management/managementGroups/my-mgmt-group"
	)
	tab, x, backspace := tea.KeyPressMsg{Code: tea.KeyTab}, tea.KeyPressMsg{Code: 'x', Text: "x"}, tea.KeyPressMsg{Code: tea.KeyBackspace}
	for _, tc := range []struct {
		name        string
		eligibility string
		keys        []tea.KeyPressMsg
		keep        bool
	}{
		{"role under a management group", mg, []tea.KeyPressMsg{tab, x}, false},
		{"role under a subscription", sub, []tea.KeyPressMsg{tab, x}, false},
		{"scope under a management group", mg, []tea.KeyPressMsg{tab, tab, x}, true},
		{"scope under a subscription", sub, []tea.KeyPressMsg{tab, tab, x}, false},
		{"scope without an eligibility scope", "", []tea.KeyPressMsg{tab, tab, x}, false},
		{"role and scope under a management group", mg, []tea.KeyPressMsg{tab, x, tab, x}, false},
		{"label and duration", sub, []tea.KeyPressMsg{x, tab, tab, tab, x}, true},
		{"role typed and restored", sub, []tea.KeyPressMsg{tab, x, backspace}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fav := state.Favorite{Label: "a", Role: "Reader", Scope: sub, EligibilityScope: tc.eligibility, ScheduleID: "my-schedule"}
			m := typeText(newTestModel(t, fav), "e")
			for _, k := range append(tc.keys, tea.KeyPressMsg{Code: tea.KeyEnter}) {
				m, _ = m.Update(k)
			}
			var schedule, scope string
			if tc.keep {
				schedule, scope = fav.ScheduleID, fav.EligibilityScope
			}
			got := m.store.Favorites()[0]
			if got.ScheduleID != schedule || got.EligibilityScope != scope {
				t.Errorf("ScheduleID, EligibilityScope = %q, %q; want %q, %q", got.ScheduleID, got.EligibilityScope, schedule, scope)
			}
		})
	}
}

func TestEditorNavigation(t *testing.T) {
	for _, tc := range []struct {
		name string
		key  tea.KeyPressMsg
		want editField
	}{
		{"tab", tea.KeyPressMsg{Code: tea.KeyTab}, fieldRole},
		{"down", tea.KeyPressMsg{Code: tea.KeyDown}, fieldRole},
		{"shift+tab", tea.KeyPressMsg{Code: tea.KeyTab, Mod: tea.ModShift}, fieldKey},
		{"up", tea.KeyPressMsg{Code: tea.KeyUp}, fieldKey},
	} {
		m := typeText(newTestModel(t), "n")
		if m, _ = m.Update(tc.key); m.editFld != tc.want {
			t.Errorf("%s: field = %d, want %d", tc.name, m.editFld, tc.want)
		}
	}
}

func TestDeleteCharKeyFieldLeavesLabelIntact(t *testing.T) {
	var m Model
	f := state.Favorite{Label: "prod-owner", Key: 5}

	got := m.deleteChar(f, fieldKey)

	if got.Key != 0 {
		t.Errorf("Key = %d, want 0", got.Key)
	}
	if got.Label != "prod-owner" {
		t.Errorf("Label = %q, want %q", got.Label, "prod-owner")
	}
}

func TestKeyFieldTakesOneDigit(t *testing.T) {
	var m Model
	for ch, want := range map[string]int{"0": 0, "5": 5, "9": 9, "5x": 1, "12": 1, "x": 1, "": 1} {
		if got := m.appendChar(state.Favorite{Key: 1}, fieldKey, ch).Key; got != want {
			t.Errorf("Key = %d after %q, want %d", got, ch, want)
		}
	}
}

func TestEditFieldRoundTrip(t *testing.T) {
	tests := []struct {
		name string
		fld  editField
		get  func(state.Favorite) string
	}{
		{"label", fieldLabel, func(f state.Favorite) string { return f.Label }},
		{"role", fieldRole, func(f state.Favorite) string { return f.Role }},
		{"scope", fieldScope, func(f state.Favorite) string { return f.Scope }},
		{"duration", fieldDuration, func(f state.Favorite) string { return f.Duration }},
		{"justification", fieldJustification, func(f state.Favorite) string { return f.Justification }},
	}

	var m Model
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			f := m.appendChar(state.Favorite{}, tc.fld, "a")
			f = m.appendChar(f, tc.fld, "b")
			if got := tc.get(f); got != "ab" {
				t.Fatalf("append: field = %q, want %q", got, "ab")
			}
			f = m.deleteChar(f, tc.fld)
			if got := tc.get(f); got != "a" {
				t.Errorf("delete: field = %q, want %q", got, "a")
			}
		})
	}
}

func TestEveryEditFieldIsReachable(t *testing.T) {
	var m Model
	seen := map[string]editField{}

	for fld := editField(0); fld < fieldCount; fld++ {
		if fld == fieldKey {
			continue
		}
		f := m.appendChar(state.Favorite{}, fld, "z")
		switch {
		case f.Label == "z":
			seen["label"] = fld
		case f.Role == "z":
			seen["role"] = fld
		case f.Scope == "z":
			seen["scope"] = fld
		case f.Duration == "z":
			seen["duration"] = fld
		case f.Justification == "z":
			seen["justification"] = fld
		default:
			t.Errorf("field %d wrote to no Favorite field", fld)
		}
	}

	// Justification is required by Favorite.Complete, so the editor must expose it.
	if _, ok := seen["justification"]; !ok {
		t.Error("no edit field maps to Justification; favorites created in the TUI can never be Complete()")
	}
	if len(seen) != int(fieldCount)-1 {
		t.Errorf("mapped %d distinct fields, want %d (two fields share a target)", len(seen), int(fieldCount)-1)
	}
}
