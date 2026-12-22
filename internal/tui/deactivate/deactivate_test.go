package deactivate

import (
	"regexp"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/jeircul/pim/internal/azure"
	"github.com/jeircul/pim/internal/tui/styles"
)

func TestConfirmHintsNameTheKeysThatWork(t *testing.T) {
	m := New(styles.NewTheme(true), styles.DefaultKeyMap, "p", nil, nil)
	m, _ = m.Update(loadMsg{active: []azure.ActiveAssignment{{RoleName: "Reader", EndDateTime: "2030-01-01T00:00:00Z"}}})
	m, _ = m.Update(tea.KeyPressMsg{Code: tea.KeySpace, Text: " "})
	m, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if m.step != stepConfirm {
		t.Fatalf("step = %d, want the confirm step", m.step)
	}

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
