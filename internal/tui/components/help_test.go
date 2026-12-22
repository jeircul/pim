package components

import (
	"reflect"
	"regexp"
	"strings"
	"testing"

	"charm.land/bubbles/v2/key"

	"github.com/jeircul/pim/internal/tui/styles"
)

func TestHelpListsTheKeysThatWork(t *testing.T) {
	keys := styles.DefaultKeyMap
	view := regexp.MustCompile(`\x1b\[[0-9;]*m`).ReplaceAllString(RenderHelp(styles.NewTheme(true), keys, 80), "")
	shown := map[string]string{}
	for line := range strings.Lines(view) {
		if name, desc, ok := strings.Cut(strings.TrimSpace(line), "  "); ok {
			shown[name] = strings.TrimSpace(desc)
		}
	}

	bindings := reflect.ValueOf(keys)
	for i := range bindings.NumField() {
		help := bindings.Field(i).Interface().(key.Binding).Help()
		if shown[help.Key] != help.Desc {
			t.Errorf("help shows %q for %s %q, want %q", shown[help.Key], bindings.Type().Field(i).Name, help.Key, help.Desc)
		}
	}
	for _, dead := range []string{"d", "→", "←"} {
		if desc, ok := shown[dead]; ok {
			t.Errorf("help lists %q as %q, and no screen handles it that way", dead, desc)
		}
	}
}
