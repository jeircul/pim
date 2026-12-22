package app

import (
	"errors"
	"flag"
	"io"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/jeircul/pim/internal/completion"
)

func TestParse_commands(t *testing.T) {
	tests := []struct {
		args        []string
		wantCmd     string
		wantVersion bool
		wantErr     bool
	}{
		{nil, "", false, false},
		{[]string{"activate"}, CmdActivate, false, false},
		{[]string{"a"}, CmdActivate, false, false},
		{[]string{"deactivate"}, CmdDeactivate, false, false},
		{[]string{"d"}, CmdDeactivate, false, false},
		{[]string{"off"}, CmdDeactivate, false, false},
		{[]string{"status"}, CmdStatus, false, false},
		{[]string{"s"}, CmdStatus, false, false},
		{[]string{"version"}, "", true, false},
		{[]string{"v"}, "", true, false},
		{[]string{"--version"}, "", true, false},
		{[]string{"-V"}, "", true, false},
		{[]string{"completion", "bash"}, CmdCompletion, false, false},
		{[]string{"update"}, CmdUpdate, false, false},
		{[]string{"help"}, "", false, true},
		{[]string{"-h"}, "", false, true},
		{[]string{"activate", "--help"}, "", false, true},
	}

	for _, tc := range tests {
		cfg, err := Parse(tc.args)
		if tc.wantErr {
			if !errors.Is(err, flag.ErrHelp) {
				t.Errorf("Parse(%v) err = %v, want flag.ErrHelp", tc.args, err)
			}
			continue
		}
		if err != nil {
			t.Errorf("Parse(%v) unexpected err: %v", tc.args, err)
			continue
		}
		if cfg.Command != tc.wantCmd {
			t.Errorf("Parse(%v) Command = %q, want %q", tc.args, cfg.Command, tc.wantCmd)
		}
		if cfg.Version != tc.wantVersion {
			t.Errorf("Parse(%v) Version = %v, want %v", tc.args, cfg.Version, tc.wantVersion)
		}
	}
}

func TestParse_activationFlags(t *testing.T) {
	cfg, err := Parse([]string{
		"activate",
		"--role", "Reader",
		"-r", "Owner",
		"--scope", "/sub/aaa",
		"--time", "2h",
		"--justification", "ticket",
		"--yes",
		"--headless",
		"--output", "json",
	})
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Command != CmdActivate {
		t.Errorf("Command = %q, want activate", cfg.Command)
	}
	if !slices.Equal(cfg.Roles, []string{"Reader", "Owner"}) {
		t.Errorf("Roles = %v, want [Reader Owner]", cfg.Roles)
	}
	if len(cfg.Scopes) != 1 || cfg.Scopes[0] != "/sub/aaa" {
		t.Errorf("Scopes = %v, want [/sub/aaa]", cfg.Scopes)
	}
	if cfg.TimeStr != "2h" {
		t.Errorf("TimeStr = %q, want 2h", cfg.TimeStr)
	}
	if cfg.Justification != "ticket" {
		t.Errorf("Justification = %q, want ticket", cfg.Justification)
	}
	if !cfg.Yes {
		t.Error("Yes should be true")
	}
	if !cfg.Headless {
		t.Error("Headless should be true")
	}
	if cfg.Output != OutputJSON {
		t.Errorf("Output = %v, want json", cfg.Output)
	}
}

func TestParse_completionShell(t *testing.T) {
	for _, shell := range []string{"bash", "zsh", "fish"} {
		cfg, err := Parse([]string{"completion", shell})
		if err != nil {
			t.Fatalf("completion %s: %v", shell, err)
		}
		if cfg.Command != CmdCompletion {
			t.Errorf("Command = %q, want completion", cfg.Command)
		}
		if cfg.CompletionShell != shell {
			t.Errorf("CompletionShell = %q, want %s", cfg.CompletionShell, shell)
		}
	}
}

func TestCanAutoAdvance(t *testing.T) {
	full := Config{
		Roles:         []string{"Reader"},
		Scopes:        []string{"/sub/aaa"},
		TimeStr:       "1h",
		Justification: "ticket",
	}
	if !full.CanAutoAdvance() {
		t.Error("full config should CanAutoAdvance")
	}

	partial := full
	partial.TimeStr = ""
	if partial.CanAutoAdvance() {
		t.Error("partial config should not CanAutoAdvance")
	}
}

func TestParse_search(t *testing.T) {
	tests := []struct {
		name       string
		args       []string
		wantQuery  string
		wantMG     string
		wantOutput OutputFormat
	}{
		{"bare", []string{"search"}, "", "", OutputTable},
		{"query only", []string{"search", "alpha"}, "alpha", "", OutputTable},
		{"mg only", []string{"search", "--mg", "example-mg"}, "", "example-mg", OutputTable},
		{"mg then query", []string{"search", "--mg", "example-mg", "alpha"}, "alpha", "example-mg", OutputTable},
		{"query then mg", []string{"search", "alpha", "--mg", "example-mg"}, "alpha", "example-mg", OutputTable},
		{"query then output", []string{"search", "alpha", "--output", "json"}, "alpha", "", OutputJSON},
		{"output then query", []string{"search", "--output", "json", "alpha"}, "alpha", "", OutputJSON},
		{"all three", []string{"search", "--mg", "example-mg", "alpha", "--output", "json"}, "alpha", "example-mg", OutputJSON},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			cfg, err := Parse(tc.args)
			if err != nil {
				t.Fatalf("Parse(%v) err: %v", tc.args, err)
			}
			if cfg.Command != CmdSearch {
				t.Errorf("Command = %q, want %q", cfg.Command, CmdSearch)
			}
			if cfg.SearchQuery != tc.wantQuery {
				t.Errorf("SearchQuery = %q, want %q", cfg.SearchQuery, tc.wantQuery)
			}
			if cfg.MGFilter != tc.wantMG {
				t.Errorf("MGFilter = %q, want %q", cfg.MGFilter, tc.wantMG)
			}
			if cfg.Output != tc.wantOutput {
				t.Errorf("Output = %v, want %v", cfg.Output, tc.wantOutput)
			}
		})
	}
}

func TestParse_search_extraPositional(t *testing.T) {
	if _, err := Parse([]string{"search", "alpha", "extra"}); err == nil {
		t.Error("expected error for extra positional, got nil")
	}
}

func TestSearchRejectsActivationFlags(t *testing.T) {
	tests := []struct {
		args []string
	}{
		{[]string{"search", "--role", "Reader"}},
		{[]string{"search", "--scope", "my-sub"}},
		{[]string{"search", "-t", "1h"}},
		{[]string{"search", "-j", "test"}},
		{[]string{"search", "--yes"}},
	}
	for _, tc := range tests {
		_, err := Parse(tc.args)
		if err == nil {
			t.Errorf("Parse(%v) expected error, got nil", tc.args)
		}
	}
}

func TestMGFlagRejectedOutsideSearch(t *testing.T) {
	rejected := [][]string{
		{"activate", "--mg", "my-mgmt-group", "--role", "Reader", "--scope", "my-sub", "-t", "1h", "-j", "test"},
		{"deactivate", "--mg", "my-mgmt-group"},
		{"status", "--mg", "my-mgmt-group"},
	}
	for _, args := range rejected {
		if _, err := Parse(args); err == nil {
			t.Errorf("Parse(%v) expected error, got nil", args)
		}
	}

	if _, err := Parse([]string{"search", "--mg", "my-mgmt-group"}); err != nil {
		t.Errorf("Parse(search --mg) unexpected error: %v", err)
	}
}

func TestTOMLOutputRejectedOutsideSearch(t *testing.T) {
	for _, args := range [][]string{
		{"status", "--headless", "--output", "toml"},
		{"status", "-o", "TOML"},
		{"--headless", "-o", "toml"},
		{"activate", "--headless", "-o", "toml"},
	} {
		if _, err := Parse(args); err == nil || !strings.Contains(err.Error(), "status supports table and json") {
			t.Errorf("Parse(%v) error = %v, want one that names the status formats", args, err)
		}
	}

	for _, args := range [][]string{
		{"search", "-o", "toml"},
		{"status", "--headless", "-o", "json"},
		{"status", "--headless", "-o", "table"},
	} {
		if _, err := Parse(args); err != nil {
			t.Errorf("Parse(%v) unexpected error: %v", args, err)
		}
	}
}

func TestParse_update(t *testing.T) {
	for _, args := range [][]string{
		{"update", "--role", "Reader"},
		{"update", "--output", "json"},
		{"update", "--config-dir", "x"},
		{"update", "--check", "-y"},
		{"update", "extra"},
		{"activate", "--check"},
		{"search", "--pre"},
		{"--check"},
	} {
		if _, err := Parse(args); err == nil {
			t.Errorf("Parse(%v) expected error, got nil", args)
		}
	}

	cfg, err := Parse([]string{"update"})
	if err != nil || cfg.UpdateCheck || cfg.UpdatePre {
		t.Errorf("Parse(update) = check %v, pre %v, %v; want both false", cfg.UpdateCheck, cfg.UpdatePre, err)
	}
	cfg, err = Parse([]string{"update", "--check", "--pre"})
	if err != nil || !cfg.UpdateCheck || !cfg.UpdatePre {
		t.Errorf("Parse(update --check --pre) = check %v, pre %v, %v; want both true", cfg.UpdateCheck, cfg.UpdatePre, err)
	}
}

func TestAllowWidenNeedsHeadlessActivate(t *testing.T) {
	for _, args := range [][]string{
		{"--allow-widen"},
		{"--headless", "--allow-widen"},
		{"activate", "--allow-widen"},
		{"deactivate", "--headless", "--allow-widen"},
		{"status", "--headless", "--allow-widen"},
		{"search", "--headless", "--allow-widen"},
	} {
		if _, err := Parse(args); err == nil || !strings.Contains(err.Error(), "--allow-widen is only valid") {
			t.Errorf("Parse(%v) error = %v, want a refused --allow-widen", args, err)
		}
	}

	cfg, err := Parse([]string{"activate", "--headless", "--allow-widen"})
	if err != nil || !cfg.AllowWiden {
		t.Errorf("Parse(activate --headless --allow-widen) = %v, %v; want AllowWiden", cfg.AllowWiden, err)
	}
	cfg, err = Parse([]string{"activate", "--headless", "--yes"})
	if err != nil || cfg.AllowWiden {
		t.Errorf("Parse(activate --headless --yes) = %v, %v; want no AllowWiden", cfg.AllowWiden, err)
	}
}

func TestParseRejectsBadTime(t *testing.T) {
	for _, value := range []string{"25h", "10m", "soon"} {
		if _, err := Parse([]string{"activate", "--time", value}); err == nil || !strings.HasPrefix(err.Error(), "--time: ") {
			t.Errorf("Parse(--time %s) error = %v, want a --time error", value, err)
		}
	}
}

func TestParseErrorPrintsNothing(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	orig := os.Stderr
	os.Stderr = w
	_, parseErr := Parse([]string{"activate", "--bogus"})
	os.Stderr = orig
	w.Close()
	printed, err := io.ReadAll(r)
	if err != nil {
		t.Fatal(err)
	}
	if parseErr == nil || len(printed) != 0 {
		t.Errorf("Parse(--bogus) = %v and printed %q, want an error and no output", parseErr, printed)
	}
}

func TestEveryFlagIsDocumentedAndCompleted(t *testing.T) {
	readme, err := os.ReadFile("../../README.md")
	if err != nil {
		t.Fatal(err)
	}
	_, reference, ok := strings.Cut(string(readme), "## 🚩 Flags\n")
	if !ok {
		t.Fatal("README.md has no Flags section")
	}
	reference, _, _ = strings.Cut(reference, "\n## ")
	texts := map[string]string{"pim help": helpText, "README.md Flags section": reference}
	for shell, write := range map[string]func(io.Writer){"bash": completion.Bash, "zsh": completion.Zsh, "fish": completion.Fish} {
		var sb strings.Builder
		write(&sb)
		texts[shell+" completion"] = sb.String()
	}

	newFlagSet(&Config{}).VisitAll(func(f *flag.Flag) {
		dash, fish := "--", "-l "
		if len(f.Name) == 1 {
			dash, fish = "-", "-s "
		}
		for name, text := range texts {
			want := dash + f.Name
			if name == "fish completion" {
				want = fish + f.Name
			}
			if !regexp.MustCompile(`(^|[^\w-])` + regexp.QuoteMeta(want) + `($|[^\w-])`).MatchString(text) {
				t.Errorf("%s does not list %s", name, want)
			}
		}
	})
}
