package completion

import (
	"io"
	"strings"
	"testing"
)

func TestBash(t *testing.T) {
	var sb strings.Builder
	Bash(&sb)
	out := sb.String()
	if !strings.Contains(out, "_pim_completion") {
		t.Error("bash completion missing _pim_completion function")
	}
	if !strings.Contains(out, "complete -F _pim_completion pim") {
		t.Error("bash completion missing complete registration")
	}
}

func TestZsh(t *testing.T) {
	var sb strings.Builder
	Zsh(&sb)
	out := sb.String()
	if !strings.Contains(out, "#compdef pim") {
		t.Error("zsh completion missing #compdef pim")
	}
	if !strings.Contains(out, "_pim") {
		t.Error("zsh completion missing _pim function")
	}
}

func TestFish(t *testing.T) {
	var sb strings.Builder
	Fish(&sb)
	out := sb.String()
	if !strings.Contains(out, "complete -c pim") {
		t.Error("fish completion missing complete -c pim")
	}
	if !strings.Contains(out, "activate") {
		t.Error("fish completion missing activate subcommand")
	}
}

func TestUpdateIsOffered(t *testing.T) {
	for shell, tc := range map[string]struct {
		write func(io.Writer)
		want  string
	}{
		"bash": {Bash, `commands="activate deactivate status search update `},
		"zsh":  {Zsh, "'update:update pim to the newest release'"},
		"fish": {Fish, `-a update     -d "update pim to the newest release"`},
	} {
		var sb strings.Builder
		tc.write(&sb)
		if !strings.Contains(sb.String(), tc.want) {
			t.Errorf("%s completion does not offer the update subcommand", shell)
		}
	}
}
