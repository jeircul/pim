package deactivate

import (
	"regexp"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/jeircul/pim/internal/azure"
	"github.com/jeircul/pim/internal/tui/styles"
)

// confirmStep returns a model on the confirm step with one selected assignment.
func confirmStep(t *testing.T, deactivate func(azure.ActiveAssignment, string) error) Model {
	t.Helper()
	m := New(styles.NewTheme(true), styles.DefaultKeyMap, "p", nil, deactivate)
	m, _ = m.Update(loadMsg{active: []azure.ActiveAssignment{{RoleName: "Reader", EndDateTime: "2030-01-01T00:00:00Z"}}})
	m, _ = m.Update(tea.KeyPressMsg{Code: tea.KeySpace, Text: " "})
	m, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if m.step != stepConfirm {
		t.Fatalf("step = %d, want the confirm step", m.step)
	}
	return m
}

func TestKeysDoNothingAfterSubmit(t *testing.T) {
	calls := 0
	m := confirmStep(t, func(azure.ActiveAssignment, string) error {
		calls++
		return nil
	})
	m, submit := m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if submit == nil {
		t.Fatal("enter submits nothing")
	}
	for _, k := range []tea.KeyPressMsg{{Code: tea.KeyEnter}, {Code: tea.KeyEscape}, {Code: 'q', Text: "q"}} {
		var cmd tea.Cmd
		if m, cmd = m.Update(k); cmd != nil || m.step != stepConfirm {
			t.Errorf("%s after submit: command = %v, step = %d; want no command on the confirm step", k, cmd != nil, m.step)
		}
	}
	if view := m.View(); strings.Contains(view, "enter confirm") {
		t.Errorf("view still shows the hints:\n%s", view)
	}

	var done tea.Cmd
	for _, cmd := range submit().(tea.BatchMsg) {
		if msg, ok := cmd().(deactResultMsg); ok {
			m, done = m.Update(msg)
		}
	}
	if done == nil {
		t.Fatal("no DoneMsg after the last result")
	}
	if msg, ok := done().(DoneMsg); !ok || calls != 1 || len(msg.Results) != 1 || msg.Results[0].Err != nil {
		t.Errorf("message = %+v after %d calls, want one result without an error after one call", msg, calls)
	}
}

func TestConfirmHintsNameTheKeysThatWork(t *testing.T) {
	m := confirmStep(t, nil)
	view := regexp.MustCompile(`\x1b\[[0-9;]*m`).ReplaceAllString(m.View(), "")
	for _, hint := range []string{"enter confirm", "esc back", "q cancel"} {
		if !strings.Contains(view, hint) {
			t.Errorf("view does not contain %q:\n%s", hint, view)
		}
	}
	if strings.Contains(view, "← back") {
		t.Errorf("view names ← as back, and the key does nothing:\n%s", view)
	}

	if back, _ := m.Update(tea.KeyPressMsg{Code: tea.KeyEscape}); back.step != stepSelect {
		t.Errorf("step = %d after esc, want the selection", back.step)
	}
	if _, cmd := m.Update(tea.KeyPressMsg{Code: 'q', Text: "q"}); cmd == nil {
		t.Error("q does nothing, want CancelMsg")
	} else if _, ok := cmd().(CancelMsg); !ok {
		t.Error("q does not cancel")
	}
}
