package app

import (
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/jeircul/pim/internal/azure"
)

// Command names.
const (
	CmdActivate   = "activate"
	CmdDeactivate = "deactivate"
	CmdStatus     = "status"
	CmdCompletion = "completion"
	CmdSearch     = "search"
	CmdUpdate     = "update"
)

// OutputFormat controls headless output style.
type OutputFormat string

const (
	OutputTable OutputFormat = "table"
	OutputJSON  OutputFormat = "json"
	OutputTOML  OutputFormat = "toml"
)

// Config holds all parsed CLI configuration.
type Config struct {
	// Command is the subcommand (one of the Cmd constants, or "" for the TUI dashboard).
	Command string

	// TUI mode flags
	Headless bool
	Version  bool

	// Activation flags
	Roles         []string
	Scopes        []string
	TimeStr       string
	Justification string
	Yes           bool
	// AllowWiden lets headless activate use the whole subscription when Azure
	// refuses a resource group or a resource in one.
	AllowWiden bool

	// Output
	Output OutputFormat

	// Config dir override. Empty means pim in os.UserConfigDir: ~/.config/pim on
	// Linux, ~/Library/Application Support/pim on macOS, %APPDATA%\pim on Windows.
	ConfigDir string

	// CompletionShell is set when Command == CmdCompletion (bash | zsh | fish).
	CompletionShell string

	// SearchQuery is the optional filter passed to pim search.
	SearchQuery string

	// MGFilter limits pim search to a specific management group (exact name or substring).
	MGFilter string

	// UpdateCheck makes pim update report the newest release and change nothing.
	UpdateCheck bool

	// UpdatePre makes pim update consider pre-releases too.
	UpdatePre bool
}

// Parse parses os.Args[1:] into a Config.
func Parse(args []string) (Config, error) {
	cfg := Config{Output: OutputTable}

	if len(args) == 0 {
		return cfg, nil
	}

	// First arg may be a subcommand.
	switch strings.ToLower(args[0]) {
	case CmdActivate, "a":
		cfg.Command = CmdActivate
		args = args[1:]
	case CmdDeactivate, "deact", "off", "d":
		cfg.Command = CmdDeactivate
		args = args[1:]
	case CmdStatus, "st", "s":
		cfg.Command = CmdStatus
		args = args[1:]
	case CmdCompletion:
		cfg.Command = CmdCompletion
		if len(args) > 1 {
			cfg.CompletionShell = strings.ToLower(args[1])
		}
		return cfg, nil
	case CmdSearch:
		cfg.Command = CmdSearch
		args = args[1:]
	case CmdUpdate:
		cfg.Command = CmdUpdate
		args = args[1:]
	case "version", "v":
		cfg.Version = true
		return cfg, nil
	case "help", "-h", "--help":
		return cfg, flag.ErrHelp
	}

	fs := newFlagSet(&cfg)
	remaining := args
	for {
		if err := fs.Parse(remaining); err != nil {
			return cfg, err
		}
		rest := fs.Args()
		if len(rest) == 0 {
			break
		}
		if cfg.Command != CmdSearch {
			return cfg, fmt.Errorf("unexpected argument: %q", rest[0])
		}
		if cfg.SearchQuery != "" {
			return cfg, fmt.Errorf("unexpected extra argument: %q", rest[0])
		}
		cfg.SearchQuery = rest[0]
		remaining = rest[1:]
	}

	if cfg.Command == CmdUpdate {
		return cfg, checkUpdateFlags(fs)
	}
	if cfg.UpdateCheck || cfg.UpdatePre {
		return cfg, fmt.Errorf("--check and --pre are only valid for the update command")
	}

	output := OutputFormat(strings.ToLower(strings.TrimSpace(string(cfg.Output))))
	switch output {
	case OutputTable, OutputJSON, OutputTOML:
	default:
		return cfg, fmt.Errorf("invalid --output %q: must be table, json, or toml", cfg.Output)
	}
	cfg.Output = output

	if cfg.TimeStr != "" {
		if _, err := azure.ParseDurationMinutes(cfg.TimeStr); err != nil {
			return cfg, fmt.Errorf("--time: %w", err)
		}
	}

	if cfg.Command == CmdSearch && (len(cfg.Roles) > 0 || len(cfg.Scopes) > 0 || cfg.TimeStr != "" || cfg.Justification != "" || cfg.Yes) {
		return cfg, fmt.Errorf("search: --role, --scope, --time, --justification, --yes are not valid for this command")
	}

	if cfg.Command != CmdSearch && cfg.MGFilter != "" {
		return cfg, fmt.Errorf("--mg is only valid for the search command")
	}

	if cfg.Command != CmdSearch && cfg.Output == OutputTOML {
		return cfg, fmt.Errorf("--output toml is only valid for the search command; status supports table and json")
	}

	if cfg.AllowWiden && (cfg.Command != CmdActivate || !cfg.Headless) {
		return cfg, fmt.Errorf("--allow-widen is only valid for activate --headless; the TUI asks before it widens a scope")
	}

	return cfg, nil
}

// checkUpdateFlags returns an error when fs has a flag that pim update does not use.
func checkUpdateFlags(fs *flag.FlagSet) error {
	var err error
	fs.Visit(func(f *flag.Flag) {
		if f.Name != "check" && f.Name != "pre" {
			err = fmt.Errorf("update: only --check and --pre are valid for this command")
		}
	})
	return err
}

// newFlagSet binds every pim flag to cfg. It prints nothing, because main reports
// the parse error.
func newFlagSet(cfg *Config) *flag.FlagSet {
	fs := flag.NewFlagSet("pim", flag.ContinueOnError)
	fs.SetOutput(io.Discard)

	roles, scopes := (*multiFlag)(&cfg.Roles), (*multiFlag)(&cfg.Scopes)
	output := (*string)(&cfg.Output)
	fs.Var(roles, "role", "role name filter (repeatable)")
	fs.Var(roles, "r", "role name filter (shorthand)")
	fs.Var(scopes, "scope", "scope filter (repeatable)")
	fs.StringVar(&cfg.TimeStr, "time", "", "activation duration (e.g. 1h, 30m, 1h30m)")
	fs.StringVar(&cfg.TimeStr, "t", "", "activation duration (shorthand)")
	fs.StringVar(&cfg.Justification, "justification", "", "justification text")
	fs.StringVar(&cfg.Justification, "j", "", "justification (shorthand)")
	fs.BoolVar(&cfg.Yes, "yes", false, "skip confirmation prompt")
	fs.BoolVar(&cfg.Yes, "y", false, "skip confirmation (shorthand)")
	fs.BoolVar(&cfg.Headless, "headless", false, "non-TUI mode; exit with code 0/1")
	fs.BoolVar(&cfg.AllowWiden, "allow-widen", false, "activate at the whole subscription when Azure refuses a resource group (activate --headless only)")
	fs.StringVar(output, "output", string(OutputTable), "output format: table | json | toml")
	fs.StringVar(output, "o", string(OutputTable), "output format (shorthand)")
	fs.StringVar(&cfg.ConfigDir, "config-dir", "", "override config directory")
	fs.StringVar(&cfg.MGFilter, "mg", "", "filter by management group (matches eligibility scope or physical parent)")
	fs.BoolVar(&cfg.UpdateCheck, "check", false, "report the newest release, change nothing (update only)")
	fs.BoolVar(&cfg.UpdatePre, "pre", false, "include pre-releases (update only)")
	fs.BoolVar(&cfg.Version, "version", false, "print version")
	fs.BoolVar(&cfg.Version, "V", false, "print version (shorthand)")
	return fs
}

// IsHeadless reports whether the run should skip the TUI entirely.
func (c Config) IsHeadless() bool {
	return c.Headless
}

// HasRoleFilter reports whether role filters were provided.
func (c Config) HasRoleFilter() bool { return len(c.Roles) > 0 }

// HasScopeFilter reports whether scope filters were provided.
func (c Config) HasScopeFilter() bool { return len(c.Scopes) > 0 }

// CanAutoAdvance reports whether enough flags are set to auto-advance the wizard.
func (c Config) CanAutoAdvance() bool {
	return c.HasRoleFilter() && c.HasScopeFilter() && c.TimeStr != "" && c.Justification != ""
}

// multiFlag is a flag.Value that accumulates repeated values.
type multiFlag []string

func (m *multiFlag) String() string { return strings.Join(*m, ",") }
func (m *multiFlag) Set(v string) error {
	*m = append(*m, v)
	return nil
}

// PrintHelp writes usage to stderr.
func PrintHelp() {
	fmt.Fprint(os.Stderr, helpText)
}

const helpText = `pim: Azure PIM role elevation manager

Usage:
  pim                                  open the TUI dashboard
  pim activate [flags]                 activate roles in the TUI; flags pre-fill the wizard
  pim activate --headless [flags]      activate without a TUI; needs --role and --scope
  pim deactivate                       deactivate roles in the TUI
  pim deactivate --headless [flags]    deactivate without a TUI; needs --role, --scope or --yes
  pim status                           show active and eligible roles in the TUI
  pim status --headless [flags]        print active roles only
  pim search [query] [flags]           list eligible subscriptions, filtered by name or GUID
  pim update [--check] [--pre]         update pim to the newest release
  pim completion <bash|zsh|fish>       print a shell completion script
  pim version                          print the version
  pim help                             print this help

Aliases:
  activate: a    deactivate: deact, off, d    status: st, s    version: v

Role and scope flags (activate, deactivate --headless):
  --role, -r <name>         role name, exact or a substring of one role name (repeatable)
  --scope <scope>           activate: ARM path, subscription GUID, management group ID, or exact
                            display name; a partial name never activates (repeatable)
                            deactivate: ARM path, GUID, or display name

Activation flags (activate):
  --time, -t <duration>     30m to 24h, rounded to 30 minutes: 30m, 1h30m, 1.5h
                            (default: default_duration in config.toml, else 1h)
  --justification, -j <text>
                            reason for the activation
  --allow-widen             activate the whole subscription when Azure refuses a resource group
                            (activate --headless only)

Search flags (search):
  --mg <name>               limit the search to a management group (ID or display name)

Update flags (update):
  --check                   report the newest release, change nothing
  --pre                     include pre-releases

General flags:
  --headless                run without the TUI (activate, deactivate, status)
  --yes, -y                 activate: submit without the confirm step
                            deactivate --headless: deactivate all when no filter is set
  --output, -o <format>     search: table, json or toml; status --headless: table or json
  --config-dir <dir>        directory of config.toml and state.toml
  --version, -V             print the version
  --help, -h                print this help

Examples:
  pim activate --role Reader --scope my-subscription
  pim activate --headless -r Reader --scope 00000000-0000-0000-0000-000000000000 -t 1h -j "Deploy"
  pim deactivate --headless --role Reader
  pim status --headless --output json
  pim search my-subscription --output toml
  pim update --check

Exit codes:
  0  success; also a request that waits for approval, and a role that is already active
  1  error
`
