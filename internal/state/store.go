package state

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/BurntSushi/toml"
	"github.com/jeircul/pim/internal/azure"
)

const (
	configFile     = "config.toml"
	stateFile      = "state.toml"
	maxRecentJusts = 10
	maxRecentActs  = 10
)

// Favorite is a saved role+scope+duration combo.
type Favorite struct {
	Label            string `toml:"label"`
	Role             string `toml:"role"`
	Scope            string `toml:"scope"`
	Duration         string `toml:"duration"`
	Justification    string `toml:"justification"`
	EligibilityScope string `toml:"eligibility_scope,omitempty"`
	ScheduleID       string `toml:"schedule_id,omitempty"`
	Key              int    `toml:"key"`
}

// Complete reports whether all four required activation fields are set.
func (f Favorite) Complete() bool {
	return f.Role != "" && f.Scope != "" && f.Duration != "" && f.Justification != ""
}

// MissingFields returns a comma-separated list of unset required fields.
func (f Favorite) MissingFields() string {
	var missing []string
	if f.Role == "" {
		missing = append(missing, "role")
	}
	if f.Scope == "" {
		missing = append(missing, "scope")
	}
	if f.Duration == "" {
		missing = append(missing, "duration")
	}
	if f.Justification == "" {
		missing = append(missing, "justification")
	}
	return strings.Join(missing, ", ")
}

// RecentActivation records a successfully completed role activation.
type RecentActivation struct {
	Role             string    `toml:"role"`
	Scope            string    `toml:"scope"`
	ScopeDisplay     string    `toml:"scope_display"`
	EligibilityScope string    `toml:"eligibility_scope,omitempty"`
	ScheduleID       string    `toml:"schedule_id,omitempty"`
	Duration         string    `toml:"duration"`
	Justification    string    `toml:"justification"`
	ActivatedAt      time.Time `toml:"activated_at"`
}

// Preferences holds user-editable preferences.
type Preferences struct {
	DefaultDuration string `toml:"default_duration"`
}

// Config is the hand-editable config.toml in the config directory.
type Config struct {
	Preferences Preferences `toml:"preferences"`
	Favorites   []Favorite  `toml:"favorites"`
}

// State is the auto-managed runtime state, state.toml in the config directory.
type State struct {
	Version              int                `toml:"version"`
	RecentJustifications []string           `toml:"recent_justifications"`
	RecentActivations    []RecentActivation `toml:"recent_activations"`
}

// Store manages persistent config and state files.
type Store struct {
	mu     sync.Mutex
	dir    string
	Config Config
	State  State
}

// New opens (or initialises) the store at the given directory.
// Pass an empty string to use the platform default: $XDG_CONFIG_HOME/pim on Linux
// (falls back to ~/.config/pim), ~/Library/Application Support/pim on macOS,
// %APPDATA%\pim on Windows.
func New(dir string) (*Store, error) {
	if dir == "" {
		cfgDir, err := os.UserConfigDir()
		if err != nil {
			return nil, fmt.Errorf("locate config dir: %w", err)
		}
		dir = filepath.Join(cfgDir, "pim")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("create config dir: %w", err)
	}

	s := &Store{
		dir: dir,
		Config: Config{
			Preferences: Preferences{DefaultDuration: "1h"},
		},
		State: State{Version: 1},
	}

	if err := s.loadConfig(); err != nil && !os.IsNotExist(err) {
		return nil, fmt.Errorf("load config: %w", err)
	}
	if s.Config.Preferences.DefaultDuration == "" {
		s.Config.Preferences.DefaultDuration = "1h"
	}
	if err := s.loadState(); err != nil && !os.IsNotExist(err) {
		return nil, fmt.Errorf("load state: %w", err)
	}
	return s, nil
}

// Favorites returns a copy of the configured favorites slice.
func (s *Store) Favorites() []Favorite {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]Favorite, len(s.Config.Favorites))
	copy(out, s.Config.Favorites)
	return out
}

// RecentJustifications returns a copy of the recent justifications slice.
func (s *Store) RecentJustifications() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]string, len(s.State.RecentJustifications))
	copy(out, s.State.RecentJustifications)
	return out
}

// DefaultDuration returns the configured default duration string.
func (s *Store) DefaultDuration() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	d := s.Config.Preferences.DefaultDuration
	if d == "" {
		return "1h"
	}
	return d
}

// SaveConfig persists config.toml.
func (s *Store) SaveConfig() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.write(configFile, s.Config)
}

// SaveState persists state.toml.
func (s *Store) SaveState() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.write(stateFile, s.State)
}

// AddRecentJustification prepends a justification to the recent list (deduped, max 10).
func (s *Store) AddRecentJustification(j string) {
	if j == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]string, 0, maxRecentJusts)
	out = append(out, j)
	for _, existing := range s.State.RecentJustifications {
		if existing == j {
			continue
		}
		out = append(out, existing)
		if len(out) >= maxRecentJusts {
			break
		}
	}
	s.State.RecentJustifications = out
}

// RecentActivations returns a copy of the recent activations slice.
func (s *Store) RecentActivations() []RecentActivation {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]RecentActivation, len(s.State.RecentActivations))
	copy(out, s.State.RecentActivations)
	return out
}

// AddRecentActivation prepends an activation record, deduped on role+scope+duration (max 10).
// Duplicate entries (same role, scope, and duration, case-insensitive) are moved to front
// with a refreshed ActivatedAt.
func (s *Store) AddRecentActivation(a RecentActivation) {
	s.mu.Lock()
	defer s.mu.Unlock()
	key := recentKey(a)
	out := make([]RecentActivation, 0, maxRecentActs)
	out = append(out, a)
	for _, existing := range s.State.RecentActivations {
		if recentKey(existing) == key {
			continue
		}
		out = append(out, existing)
		if len(out) >= maxRecentActs {
			break
		}
	}
	s.State.RecentActivations = out
}

func recentKey(a RecentActivation) string {
	dur := strings.ToLower(a.Duration)
	if minutes, err := azure.ParseDurationMinutes(a.Duration); err == nil {
		dur = azure.HumanDuration(minutes)
	}
	return strings.ToLower(a.Role) + "|" + strings.ToLower(a.Scope) + "|" + dur
}

// FavoriteByKey returns the favorite assigned to a number key (1-9).
func (s *Store) FavoriteByKey(key int) (Favorite, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, f := range s.Config.Favorites {
		if f.Key == key {
			return f, true
		}
	}
	return Favorite{}, false
}

// AddFavorite appends f. It refuses a label that another favorite has.
func (s *Store) AddFavorite(f Favorite) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.checkLabel(f.Label); err != nil {
		return err
	}
	s.Config.Favorites = append(s.Config.Favorites, f)
	return nil
}

func (s *Store) checkLabel(label string) error {
	if slices.ContainsFunc(s.Config.Favorites, func(f Favorite) bool { return f.Label == label }) {
		return fmt.Errorf("label %q is in use by another favorite", label)
	}
	return nil
}

// ReplaceFavorite replaces the favorite at index i of Favorites with f. It
// refuses a new label that another favorite has, and then changes nothing. A new
// role clears ScheduleID and EligibilityScope, because they name the eligibility
// of the old one. A new scope clears them too, except for a management group
// eligibility: scope strings do not show what is under it, and ARM validates that.
func (s *Store) ReplaceFavorite(i int, f Favorite) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if i < 0 || i >= len(s.Config.Favorites) {
		return fmt.Errorf("replace favorite %d of %d: no such favorite", i, len(s.Config.Favorites))
	}
	old := s.Config.Favorites[i]
	if f.Label != old.Label {
		if err := s.checkLabel(f.Label); err != nil {
			return err
		}
	}
	if f.Role != old.Role || f.Scope != old.Scope && !azure.IsManagementGroupScope(old.EligibilityScope) {
		f.ScheduleID = ""
		f.EligibilityScope = ""
	}
	s.Config.Favorites[i] = f
	return nil
}

// RemoveFavorite deletes the favorite at index i of Favorites.
func (s *Store) RemoveFavorite(i int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if i < 0 || i >= len(s.Config.Favorites) {
		return fmt.Errorf("remove favorite %d of %d: no such favorite", i, len(s.Config.Favorites))
	}
	s.Config.Favorites = slices.Delete(s.Config.Favorites, i, i+1)
	return nil
}

// DefaultDurationMinutes returns the configured default duration in minutes.
func (s *Store) DefaultDurationMinutes() int {
	d := s.DefaultDuration()
	minutes, err := azure.ParseDurationMinutes(d)
	if err != nil {
		return 60
	}
	return minutes
}

func (s *Store) loadConfig() error {
	_, err := toml.DecodeFile(filepath.Join(s.dir, configFile), &s.Config)
	return err
}

func (s *Store) loadState() error {
	_, err := toml.DecodeFile(filepath.Join(s.dir, stateFile), &s.State)
	return err
}

func (s *Store) write(name string, v any) error {
	path := filepath.Join(s.dir, name)
	tmp := path + ".tmp." + fmt.Sprintf("%d", time.Now().UnixNano())
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return fmt.Errorf("open %s: %w", name, err)
	}
	if err := toml.NewEncoder(f).Encode(v); err != nil {
		f.Close()
		os.Remove(tmp)
		return fmt.Errorf("encode %s: %w", name, err)
	}
	if err := f.Close(); err != nil {
		os.Remove(tmp)
		return fmt.Errorf("close %s: %w", name, err)
	}
	if err := os.Rename(tmp, path); err != nil {
		os.Remove(tmp)
		return fmt.Errorf("rename %s: %w", name, err)
	}
	return nil
}
