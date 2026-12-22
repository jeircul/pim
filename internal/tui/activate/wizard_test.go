package activate

import (
	"testing"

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
