package app

import (
	"errors"
	"flag"
	"strings"
	"testing"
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
		{[]string{"completion", "bash"}, CmdCompletion, false, false},
		{[]string{"help"}, "", false, true},
		{[]string{"-h"}, "", false, true},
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
		"--role", "Owner",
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
	if len(cfg.Roles) != 2 {
		t.Errorf("Roles = %v, want 2", cfg.Roles)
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
