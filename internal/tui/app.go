package tui

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"golang.org/x/sync/errgroup"

	"github.com/jeircul/pim/internal/app"
	"github.com/jeircul/pim/internal/azure"
	"github.com/jeircul/pim/internal/state"
	"github.com/jeircul/pim/internal/tui/activate"
	"github.com/jeircul/pim/internal/tui/components"
	"github.com/jeircul/pim/internal/tui/dashboard"
	"github.com/jeircul/pim/internal/tui/deactivate"
	"github.com/jeircul/pim/internal/tui/favorites"
	"github.com/jeircul/pim/internal/tui/recent"
	"github.com/jeircul/pim/internal/tui/status"
)

// ErrSilent is returned by Run when activation or deactivation completed with
// failures that were already printed to stdout. The caller should exit 1
// without printing the error again.
var ErrSilent = errors.New("silent")

// Screen identifies which screen is active.
type Screen int

const (
	ScreenDashboard Screen = iota
	ScreenStatus
	ScreenActivate
	ScreenDeactivate
	ScreenFavorites
	ScreenRecent
)

// titleOf returns the header subtitle for a screen.
func titleOf(s Screen) string {
	switch s {
	case ScreenStatus:
		return "status"
	case ScreenActivate:
		return "activate"
	case ScreenDeactivate:
		return "deactivate"
	case ScreenFavorites:
		return "favorites"
	case ScreenRecent:
		return "recent"
	default:
		return "pim"
	}
}

// AppModel is the root Bubble Tea model.
type AppModel struct {
	a               *app.App
	ctx             context.Context
	cancel          context.CancelFunc
	theme           Theme
	keys            KeyMap
	screen          Screen
	dashboardModel  dashboard.Model
	statusModel     status.Model
	wizardModel     activate.Wizard
	deactivateModel deactivate.Model
	favoritesModel  favorites.Model
	recentModel     recent.Model
	principalID     string
	userReady       bool
	favoritePending bool
	width           int
	height          int
	showHelp        bool
	exitSummary     string
	exitErr         error
}

// userReadyMsg carries the principal ID resolved in the background.
type userReadyMsg struct {
	principalID string
	err         error
}

// New creates the root AppModel. Init() resolves the user identity.
func New(a *app.App, ctx context.Context, cancel context.CancelFunc) (AppModel, error) {
	keys := DefaultKeyMap
	theme := NewTheme(true)

	dash := dashboard.New(theme, keys, a.Store)
	favs := favorites.New(theme, keys, a.Store)
	rec := recent.New(theme, keys, a.Store)

	return AppModel{
		a:              a,
		ctx:            ctx,
		cancel:         cancel,
		theme:          theme,
		keys:           keys,
		screen:         ScreenDashboard,
		dashboardModel: dash,
		favoritesModel: favs,
		recentModel:    rec,
	}, nil
}

// withTheme returns a copy of m with theme on every screen.
func (m AppModel) withTheme(theme Theme) AppModel {
	m.theme = theme
	m.dashboardModel = m.dashboardModel.WithTheme(theme)
	m.statusModel = m.statusModel.WithTheme(theme)
	m.wizardModel = m.wizardModel.WithTheme(theme)
	m.deactivateModel = m.deactivateModel.WithTheme(theme)
	m.favoritesModel = m.favoritesModel.WithTheme(theme)
	m.recentModel = m.recentModel.WithTheme(theme)
	return m
}

// Init initialises the active screen, asks the terminal for its background color
// and resolves the user identity in the background.
func (m AppModel) Init() tea.Cmd {
	resolveUser := func() tea.Msg {
		callCtx, callCancel := context.WithTimeout(m.ctx, 30*time.Second)
		defer callCancel()
		principalID, err := m.a.Client.PrincipalID(callCtx)
		return userReadyMsg{principalID: principalID, err: err}
	}
	if m.a.Config.Command == "" {
		return tea.Batch(tea.RequestBackgroundColor, resolveUser, m.dashboardModel.Init())
	}
	return tea.Batch(tea.RequestBackgroundColor, resolveUser)
}

// Update routes messages to the active screen and handles global keys.
func (m AppModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width = msg.Width
		m.height = msg.Height

	case tea.BackgroundColorMsg:
		return m.withTheme(NewTheme(msg.IsDark())), nil

	case userReadyMsg:
		if msg.err != nil {
			m.dashboardModel.SetAuthErr(fmt.Sprintf("auth: %v", msg.err))
			return m, nil
		}
		m.principalID = msg.principalID
		m.userReady = true
		m.dashboardModel.SetReady()
		// If a headless command was pending, dispatch it now.
		switch m.a.Config.Command {
		case app.CmdActivate:
			return m, m.startWizard(nil, false)
		case app.CmdDeactivate:
			return m, m.startDeactivate()
		case app.CmdStatus:
			return m, m.startStatus()
		}
		return m, nil

	case status.CancelMsg:
		m.screen = ScreenDashboard
		return m, nil

	case activate.WizardDoneMsg:
		if m.favoritePending {
			m.favoritePending = false
			summary, err := buildActivationSummary(msg.Results)
			notice := strings.TrimRight(summary, "\n")
			m.dashboardModel.SetNotice(notice, err != nil)
			m.screen = ScreenDashboard
			return m, nil
		}
		m.exitSummary, m.exitErr = buildActivationSummary(msg.Results)
		return m, tea.Quit

	case activate.WizardFailedMsg:
		if m.favoritePending {
			m.favoritePending = false
			m.dashboardModel.SetNotice(fmt.Sprintf("favorite not activated: %v", msg.Err), true)
			m.screen = ScreenDashboard
			return m, nil
		}
		m.exitSummary = fmt.Sprintf("failed:  %v\n", msg.Err)
		m.exitErr = msg.Err
		return m, tea.Quit

	case activate.WizardCancelMsg:
		if m.favoritePending {
			m.dashboardModel.SetNotice("activation cancelled — verify role/scope in favorites (f)", true)
		}
		m.favoritePending = false
		m.screen = ScreenDashboard
		return m, nil

	case deactivate.DoneMsg:
		m.exitSummary, m.exitErr = buildDeactivationSummary(msg.Results)
		return m, tea.Quit

	case deactivate.CancelMsg:
		m.screen = ScreenDashboard
		return m, nil

	case favorites.DoneMsg:
		m.screen = ScreenDashboard
		return m, nil

	case favorites.ActivateMsg:
		fav := msg.Favorite
		return m, m.startWizard(&fav, false)

	case recent.DoneMsg:
		m.screen = ScreenDashboard
		return m, nil

	case recent.ActivateMsg:
		fav := msg.Favorite
		return m, m.startWizard(&fav, false)

	case dashboard.ActivateMsg:
		if !m.userReady {
			return m, nil
		}
		return m, m.startWizard(msg.Favorite, msg.Favorite != nil && msg.Favorite.Complete())

	case tea.KeyPressMsg:
		if msg.String() == "ctrl+c" {
			m.cancel()
			return m, tea.Quit
		}
		if m.showHelp {
			m.showHelp = false
			return m, nil
		}
		// Navigation shortcuts are only intercepted on the dashboard.
		// All other screens own their key handling, including esc/q for back/cancel.
		if m.screen == ScreenDashboard {
			switch {
			case key.Matches(msg, m.keys.Status):
				return m, m.startStatus()
			case key.Matches(msg, m.keys.Deactivate):
				if !m.userReady {
					return m, nil
				}
				return m, m.startDeactivate()
			case key.Matches(msg, m.keys.Favorites):
				m.screen = ScreenFavorites
				return m, m.favoritesModel.Init()
			case key.Matches(msg, m.keys.Recent):
				m.screen = ScreenRecent
				return m, m.recentModel.Init()
			}
		}
	}

	var cmd tea.Cmd
	editing := false
	switch m.screen {
	case ScreenActivate:
		m.wizardModel, cmd = m.wizardModel.Update(msg)
		editing = m.wizardModel.Editing()
	case ScreenStatus:
		m.statusModel, cmd = m.statusModel.Update(msg)
	case ScreenDeactivate:
		m.deactivateModel, cmd = m.deactivateModel.Update(msg)
	case ScreenFavorites:
		m.favoritesModel, cmd = m.favoritesModel.Update(msg)
		editing = m.favoritesModel.Editing()
	case ScreenRecent:
		m.recentModel, cmd = m.recentModel.Update(msg)
	default:
		m.dashboardModel, cmd = m.dashboardModel.Update(msg)
	}
	if !editing {
		if kp, ok := msg.(tea.KeyPressMsg); ok && key.Matches(kp, m.keys.Help) {
			m.showHelp = !m.showHelp
		}
	}
	return m, cmd
}

// startStatus constructs a fresh status model and switches to that screen.
func (m *AppModel) startStatus() tea.Cmd {
	client := m.a.Client
	ctx := m.ctx
	m.statusModel = status.New(m.theme, m.keys, func() ([]azure.ActiveAssignment, []azure.Role, error) {
		var (
			active   []azure.ActiveAssignment
			eligible []azure.Role
		)
		g, gCtx := errgroup.WithContext(ctx)
		g.Go(func() error {
			callCtx, callCancel := context.WithTimeout(gCtx, 30*time.Second)
			defer callCancel()
			a, err := client.GetActiveAssignments(callCtx)
			if err != nil {
				return err
			}
			active = a
			return nil
		})
		g.Go(func() error {
			callCtx, callCancel := context.WithTimeout(gCtx, 30*time.Second)
			defer callCancel()
			e, err := client.GetEligibleRoles(callCtx)
			if err != nil {
				return err
			}
			eligible = e
			return nil
		})
		if err := g.Wait(); err != nil {
			return nil, nil, err
		}
		return active, eligible, nil
	})
	m.screen = ScreenStatus
	return m.statusModel.Init()
}

// startWizard builds the Wizard deps and switches to the activate screen.
// fav may be nil (full wizard) or point to a pre-filled favorite.
// autoSubmit skips all interactive steps and submits immediately.
func (m *AppModel) startWizard(fav *state.Favorite, autoSubmit bool) tea.Cmd {
	if m.principalID == "" {
		m.exitSummary = "error: user identity not yet resolved — please retry\n"
		m.exitErr = errors.New("principal ID unavailable")
		return tea.Quit
	}
	deps := m.wizardDeps(fav)
	if autoSubmit {
		deps.AutoSubmit = true
		deps.Silent = true
		m.favoritePending = true
	}

	m.wizardModel = activate.New(m.theme, m.keys, deps).WithSize(m.width, m.height)
	m.screen = ScreenActivate
	return m.wizardModel.Init()
}

// wizardDeps takes the wizard input from fav, or from the CLI flags when fav is
// nil. A field that fav leaves blank stays blank, so the wizard asks for it.
func (m *AppModel) wizardDeps(fav *state.Favorite) activate.Deps {
	cfg := m.a.Config
	client := m.a.Client
	ctx := m.ctx

	deps := activate.Deps{
		PrincipalID: m.principalID,
		RoleFilter:  cfg.Roles,
		ScopeFilter: cfg.Scopes,
		TimeStr:     cfg.TimeStr,
		Justific:    cfg.Justification,
		AutoSubmit:  cfg.Yes,
		Store:       m.a.Store,
		LoadRoles: func() ([]azure.Role, error) {
			callCtx, callCancel := context.WithTimeout(ctx, 60*time.Second)
			defer callCancel()
			return client.GetEligibleRoles(callCtx)
		},
		LoadActive: func() ([]azure.ActiveAssignment, error) {
			callCtx, callCancel := context.WithTimeout(ctx, 30*time.Second)
			defer callCancel()
			return client.GetActiveAssignments(callCtx)
		},
		LoadSubs: func(mgID string) ([]azure.ManagementGroup, []azure.Subscription, error) {
			callCtx, callCancel := context.WithTimeout(ctx, 30*time.Second)
			defer callCancel()
			return client.ListManagementGroupChildren(callCtx, mgID)
		},
		LoadRGs: func(subID string) ([]azure.ResourceGroup, error) {
			callCtx, callCancel := context.WithTimeout(ctx, 30*time.Second)
			defer callCancel()
			return client.ListEligibleResourceGroups(callCtx, subID)
		},
		Activate: func(role azure.Role, pid, justification string, minutes int, targetScope string) (azure.Outcome, error) {
			callCtx, callCancel := context.WithTimeout(ctx, 60*time.Second)
			defer callCancel()
			return client.ActivateRole(callCtx, role, pid, justification, minutes, targetScope)
		},
	}

	if fav == nil {
		return deps
	}
	deps.RoleFilter = nil
	if fav.Role != "" {
		deps.RoleFilter = []string{fav.Role}
	}
	deps.ScopeFilter = nil
	if fav.Scope != "" {
		deps.ScopeFilter = []string{fav.Scope}
	}
	deps.TimeStr = fav.Duration
	deps.Justific = fav.Justification
	deps.EligibilityScope = fav.EligibilityScope
	deps.ScheduleID = fav.ScheduleID
	return deps
}

// startDeactivate constructs the deactivation model and switches to that screen.
func (m *AppModel) startDeactivate() tea.Cmd {
	if m.principalID == "" {
		m.exitSummary = "error: user identity not yet resolved — please retry\n"
		m.exitErr = errors.New("principal ID unavailable")
		return tea.Quit
	}
	principalID := m.principalID
	client := m.a.Client
	ctx := m.ctx

	m.deactivateModel = deactivate.New(
		m.theme,
		m.keys,
		principalID,
		func() ([]azure.ActiveAssignment, error) {
			callCtx, callCancel := context.WithTimeout(ctx, 30*time.Second)
			defer callCancel()
			return client.GetActiveAssignments(callCtx)
		},
		func(assignment azure.ActiveAssignment, pid string) error {
			callCtx, callCancel := context.WithTimeout(ctx, 60*time.Second)
			defer callCancel()
			_, err := client.DeactivateRole(callCtx, assignment, pid)
			return err
		},
	)
	m.screen = ScreenDeactivate
	return m.deactivateModel.Init()
}

// View renders the active screen inside a header/footer frame.
func (m AppModel) View() tea.View {
	if m.width == 0 {
		return tea.NewView("")
	}

	var sb strings.Builder

	sb.WriteString(components.RenderHeader(m.theme.Header, m.theme.Subtle, titleOf(m.screen), m.a.Version, m.width))
	sb.WriteString("\n")
	sb.WriteString(lipgloss.NewStyle().Foreground(m.theme.Muted).Render(strings.Repeat("─", m.width)))
	sb.WriteString("\n")

	bodyHeight := m.height - 3
	if bodyHeight < 1 {
		bodyHeight = 1
	}

	var body string
	if m.showHelp {
		body = components.RenderHelp(m.theme, m.keys, m.width)
	} else {
		switch m.screen {
		case ScreenActivate:
			body = m.wizardModel.View()
		case ScreenStatus:
			body = m.statusModel.View()
		case ScreenDeactivate:
			body = m.deactivateModel.View()
		case ScreenFavorites:
			body = m.favoritesModel.View()
		case ScreenRecent:
			body = m.recentModel.View()
		default:
			body = m.dashboardModel.View()
		}
	}

	lines := strings.Split(body, "\n")
	for len(lines) < bodyHeight {
		lines = append(lines, "")
	}
	sb.WriteString(strings.Join(lines[:bodyHeight], "\n"))

	v := tea.NewView(sb.String())
	v.AltScreen = true
	v.WindowTitle = "pim"
	return v
}

// Run starts the Bubble Tea program.
func Run(a *app.App) error {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	model, err := New(a, ctx, cancel)
	if err != nil {
		return err
	}
	p := tea.NewProgram(model)
	final, err := p.Run()
	if err != nil {
		return err
	}
	if m, ok := final.(AppModel); ok && m.exitSummary != "" {
		fmt.Print(m.exitSummary)
		if m.exitErr != nil {
			return ErrSilent
		}
		return nil
	}
	return nil
}

// buildActivationSummary formats per-item activation results for stdout.
// Returns the summary string and a combined error if any item failed.
func buildActivationSummary(results []activate.Result) (string, error) {
	var sb strings.Builder
	var errs []error
	granted := false
	for _, r := range results {
		if r.Err != nil {
			fmt.Fprintf(&sb, "failed:  %s @ %s — %v\n", r.RoleName, r.Scope, r.Err)
			errs = append(errs, r.Err)
		} else {
			fmt.Fprintf(&sb, "%s: %s @ %s\n", r.Outcome, r.RoleName, r.Scope)
			granted = granted || r.Outcome.Granted()
		}
	}
	if granted {
		sb.WriteString(azure.RefreshHint + "\n")
	}
	return sb.String(), errors.Join(errs...)
}

// buildDeactivationSummary formats per-item deactivation results for stdout.
func buildDeactivationSummary(results []deactivate.Result) (string, error) {
	var sb strings.Builder
	var errs []error
	for _, r := range results {
		if r.Err != nil {
			fmt.Fprintf(&sb, "failed:      %s @ %s — %v\n", r.RoleName, r.Scope, r.Err)
			errs = append(errs, r.Err)
		} else {
			fmt.Fprintf(&sb, "deactivated: %s @ %s\n", r.RoleName, r.Scope)
		}
	}
	return sb.String(), errors.Join(errs...)
}
