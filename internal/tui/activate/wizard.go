package activate

import (
	"context"
	"fmt"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/jeircul/pim/internal/azure"
	"github.com/jeircul/pim/internal/resolve"
	"github.com/jeircul/pim/internal/state"
	"github.com/jeircul/pim/internal/tui/styles"
)

// WizardDoneMsg is sent to the root model when the wizard has finished.
type WizardDoneMsg struct {
	Results []Result
}

// WizardCancelMsg is sent when the user cancels the wizard.
type WizardCancelMsg struct{}

type wizardStep int

const (
	stepRoleList wizardStep = iota
	stepScopeTree
	stepOptions
	stepConfirm
)

// Deps groups external dependencies injected into the Wizard.
type Deps struct {
	PrincipalID      string
	RoleFilter       []string // from --role flags
	ScopeFilter      []string // from --scope flags
	TimeStr          string   // from --time flag
	Justific         string   // from --justification flag
	AutoSubmit       bool     // from --yes flag
	Silent           bool     // suppress role-list render during direct favorite activation
	Store            *state.Store
	LoadRoles        func() ([]azure.Role, error)
	LoadActive       func() ([]azure.ActiveAssignment, error)
	LoadSubs         func(mgID string) ([]azure.ManagementGroup, []azure.Subscription, error)
	LoadRGs          func(subID string) ([]azure.ResourceGroup, error)
	Activate         func(role azure.Role, principalID, justification string, minutes int, targetScope string) (azure.Outcome, error)
	EligibilityScope string
	ScheduleID       string
}

// autoConfirmMsg triggers auto-submission on the confirm step (--yes flag).
type autoConfirmMsg struct{}

// Wizard is the root model for the 4-step activation flow.
type Wizard struct {
	theme  styles.Theme
	keys   styles.KeyMap
	deps   Deps
	step   wizardStep
	width  int
	height int

	// step models
	roleList  RoleList
	scopeTree ScopeTree
	options   Options
	confirm   Confirm

	// accumulation across steps
	treeRoles         []azure.Role // roles whose scope the user picks in the tree
	scopeQueue        []azure.Role // treeRoles that still need a scope
	items             []activationItem
	lastMinutes       int
	lastJustification string
}

// New creates a Wizard. Call Init() to start.
func New(theme styles.Theme, keys styles.KeyMap, deps Deps) Wizard {
	w := Wizard{theme: theme, keys: keys, deps: deps}
	w.roleList = NewRoleList(theme, keys, deps.LoadActive, deps.RoleFilter, deps.ScopeFilter, deps.LoadRoles, deps.EligibilityScope, deps.ScheduleID, deps.AutoSubmit)
	return w
}

// WithSize returns a copy of w with width and height propagated to all step models.
func (w Wizard) WithSize(width, height int) Wizard {
	w.width = width
	w.height = height
	w.roleList.width = width
	w.roleList.height = height
	w.scopeTree.width = width
	w.scopeTree.height = height
	w.options.width = width
	w.options.height = height
	w.confirm.width = width
	w.confirm.height = height
	return w
}

// WithTheme returns a copy of w with theme on all step models.
func (w Wizard) WithTheme(theme styles.Theme) Wizard {
	w.theme = theme
	w.roleList.theme = theme
	w.roleList.spinner = w.roleList.spinner.WithStyle(theme.Active)
	w.scopeTree.theme = theme
	w.scopeTree.spinner = w.scopeTree.spinner.WithStyle(theme.Active)
	w.options.theme = theme
	w.confirm.theme = theme
	w.confirm.spinner = w.confirm.spinner.WithStyle(theme.Active)
	return w
}

// Init starts the first step (or fast-forwards if flags allow).
func (w Wizard) Init() tea.Cmd {
	return w.roleList.Init()
}

// Editing reports whether the active step is in a text-input mode.
func (w Wizard) Editing() bool {
	switch w.step {
	case stepRoleList:
		return w.roleList.Editing()
	case stepScopeTree:
		return w.scopeTree.Editing()
	case stepOptions:
		return w.options.Editing()
	}
	return false
}

// Update routes messages to the active step.
func (w Wizard) Update(msg tea.Msg) (Wizard, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		w = w.WithSize(msg.Width, msg.Height)

	case RoleListDoneMsg:
		return w.advanceFromRoles(msg.Selected)

	case RoleListResolvedMsg:
		w.treeRoles = nil
		w.items = nil
		for _, t := range msg.Targets {
			w.items = append(w.items, activationItem{role: t.Role, targetScope: t.Scope})
		}
		return w.startOptions()

	case ScopeTreeDoneMsg:
		items, err := resolvePicks(msg.Role, msg.Scopes)
		if err != nil {
			w.scopeTree = w.scopeTree.withNotice(err)
			return w, nil
		}
		w.items = append(w.items, items...)
		if len(w.scopeQueue) > 0 {
			w.scopeQueue = w.scopeQueue[1:]
		}
		if len(w.scopeQueue) > 0 {
			return w.startNextScopeTree()
		}
		return w.startOptions()

	case OptionsDoneMsg:
		w.lastMinutes = msg.Minutes
		w.lastJustification = msg.Justification
		w.deps.Store.AddRecentJustification(msg.Justification)
		_ = w.deps.Store.SaveState()
		return w.startConfirm(msg.Minutes, msg.Justification)

	case ConfirmDoneMsg:
		for _, r := range msg.Results {
			if r.Err != nil || !r.Outcome.Granted() {
				continue
			}
			w.deps.Store.AddRecentActivation(state.RecentActivation{
				Role:             r.RoleName,
				Scope:            r.Scope,
				ScopeDisplay:     azure.DefaultScopeDisplay(r.Scope, ""),
				EligibilityScope: r.EligibilityScope,
				ScheduleID:       r.ScheduleID,
				Duration:         azure.HumanDuration(w.lastMinutes),
				Justification:    w.lastJustification,
				ActivatedAt:      time.Now(),
			})
		}
		_ = w.deps.Store.SaveState()
		done := WizardDoneMsg{Results: msg.Results}
		return w, func() tea.Msg { return done }

	case autoConfirmMsg:
		return w.handleAutoConfirm()
	}

	// Delegate to active step first so sub-models (e.g. filter mode in rolelist)
	// can consume the key before the wizard interprets it as back/cancel.
	var cmd tea.Cmd
	var consumed bool
	switch w.step {
	case stepRoleList:
		consumed = filterConsumes(msg, w.roleList.filtering, w.roleList.filter)
		w.roleList, cmd = w.roleList.Update(msg)
	case stepScopeTree:
		consumed = filterConsumes(msg, w.scopeTree.filtering, w.scopeTree.filter)
		w.scopeTree, cmd = w.scopeTree.Update(msg)
	case stepOptions:
		w.options, cmd = w.options.Update(msg)
	case stepConfirm:
		w.confirm, cmd = w.confirm.Update(msg)
	}
	if cmd != nil || consumed {
		return w, cmd
	}

	// Sub-model did not consume the key; handle wizard-level back/cancel.
	if kp, ok := msg.(tea.KeyPressMsg); ok {
		if kp.String() == "esc" || kp.String() == "q" {
			return w.handleBack()
		}
	}
	return w, cmd
}

// resolvePicks checks the scopes picked in the tree of role with the resolver. A
// management group skips it: a child group path does not show its parent, but the
// tree lists only groups under role.
func resolvePicks(role azure.Role, scopes []string) ([]activationItem, error) {
	var items []activationItem
	var rest []string
	for _, scope := range scopes {
		if azure.IsManagementGroupScope(scope) {
			items = append(items, activationItem{role: role, targetScope: scope})
			continue
		}
		rest = append(rest, scope)
	}
	if len(rest) == 0 {
		return items, nil
	}
	targets, err := resolve.Resolve(context.Background(), []azure.Role{role}, resolve.Request{Roles: []string{role.RoleName}, Scopes: rest}, nil)
	if err != nil {
		return nil, err
	}
	for _, t := range targets {
		items = append(items, activationItem{role: t.Role, targetScope: t.Scope})
	}
	return items, nil
}

// handleBack navigates one step back or cancels the wizard. It does nothing
// after submission, because leaving would drop the results and allow a second submit.
func (w Wizard) handleBack() (Wizard, tea.Cmd) {
	switch w.step {
	case stepRoleList:
		return w, func() tea.Msg { return WizardCancelMsg{} }
	case stepScopeTree:
		w.step = stepRoleList
		return w, nil
	case stepOptions:
		if len(w.treeRoles) > 0 {
			w.items = nil
			w.scopeQueue = w.treeRoles
			w.step = stepScopeTree
			return w, w.scopeTree.Init()
		}
		w.step = stepRoleList
		return w, nil
	case stepConfirm:
		if w.confirm.submitted {
			return w, nil
		}
		w.step = stepOptions
		return w, w.options.Init()
	}
	return w, nil
}

// handleAutoConfirm executes the --yes submission on the confirm step.
func (w Wizard) handleAutoConfirm() (Wizard, tea.Cmd) {
	if w.step != stepConfirm || w.confirm.submitted {
		return w, nil
	}
	w.confirm.submitted = true
	cmds := make([]tea.Cmd, len(w.confirm.items))
	for i := range w.confirm.items {
		w.confirm.items[i].status = statusRunning
		cmds[i] = w.confirm.runActivation(i)
	}
	return w, tea.Batch(append([]tea.Cmd{w.confirm.spinner.Init()}, cmds...)...)
}

// filterConsumes reports whether a step with a "/" filter consumes msg. It takes
// the filter state from before the key: every key goes to an open filter, and esc
// clears an applied one.
func filterConsumes(msg tea.Msg, filtering bool, filter string) bool {
	kp, ok := msg.(tea.KeyPressMsg)
	if !ok {
		return false
	}
	return filtering || kp.String() == "esc" && filter != ""
}

// View renders the current step with a wizard header.
func (w Wizard) View() string {
	if w.deps.Silent && w.step == stepRoleList && w.roleList.loading {
		return w.roleList.spinner.View() + " activating…\n"
	}
	var sb strings.Builder
	sb.WriteString(w.renderStepIndicator() + "\n\n")

	switch w.step {
	case stepRoleList:
		sb.WriteString(w.roleList.View())
	case stepScopeTree:
		sb.WriteString(w.scopeTree.View())
	case stepOptions:
		sb.WriteString(w.options.View())
	case stepConfirm:
		sb.WriteString(w.confirm.View())
	}

	return sb.String()
}

// advanceFromRoles shows a scope tree for each management group and subscription
// role. Other roles are already at leaf scope, so they go to options.
func (w Wizard) advanceFromRoles(selected []azure.Role) (Wizard, tea.Cmd) {
	w.treeRoles = nil
	w.items = nil
	for _, r := range selected {
		if hasScopeTree(r) {
			w.treeRoles = append(w.treeRoles, r)
			continue
		}
		w.items = append(w.items, activationItem{role: r, targetScope: r.Scope})
	}

	if len(w.treeRoles) > 0 {
		w.scopeQueue = w.treeRoles
		return w.startNextScopeTree()
	}
	return w.startOptions()
}

func (w Wizard) startNextScopeTree() (Wizard, tea.Cmd) {
	role := w.scopeQueue[0]
	if role.ScopeKind() == azure.ScopeSubscription {
		w.scopeTree = NewScopeTreeForSub(w.theme, w.keys, role, w.deps.LoadRGs)
	} else {
		w.scopeTree = NewScopeTree(w.theme, w.keys, role, w.deps.LoadSubs, w.deps.LoadRGs)
	}
	w.scopeTree.width = w.width
	w.scopeTree.height = w.height
	w.step = stepScopeTree
	return w, w.scopeTree.Init()
}

func (w Wizard) startOptions() (Wizard, tea.Cmd) {
	minutes := w.deps.Store.DefaultDurationMinutes()
	timeSet := false
	if w.deps.TimeStr != "" {
		m, err := azure.ParseDurationMinutes(w.deps.TimeStr)
		if err != nil && w.deps.AutoSubmit {
			return w, failedCmd(err)
		}
		if err == nil {
			minutes, timeSet = m, true
		}
	}
	w.options = NewOptions(
		w.theme, w.keys,
		minutes,
		w.deps.Store.RecentJustifications(),
		w.deps.Justific,
	)
	w.step = stepOptions

	// Flag acceleration: if --time and --justification both provided, skip options step.
	if timeSet && w.deps.Justific != "" {
		w.lastMinutes = minutes
		w.lastJustification = w.deps.Justific
		return w.startConfirm(minutes, w.deps.Justific)
	}

	return w, w.options.Init()
}

func (w Wizard) startConfirm(minutes int, justification string) (Wizard, tea.Cmd) {
	w.confirm = NewConfirm(
		w.theme, w.keys,
		w.items,
		minutes,
		justification,
		w.deps.PrincipalID,
		w.deps.Activate,
	)
	w.confirm.width = w.width
	w.confirm.height = w.height
	w.step = stepConfirm

	// --yes: auto-submit immediately via a typed message so Confirm.Update handles it.
	if w.deps.AutoSubmit {
		return w, func() tea.Msg { return autoConfirmMsg{} }
	}

	return w, w.confirm.Init()
}

func (w Wizard) renderStepIndicator() string {
	steps := []struct {
		label string
		s     wizardStep
	}{
		{"roles", stepRoleList},
		{"scope", stepScopeTree},
		{"options", stepOptions},
		{"confirm", stepConfirm},
	}

	var parts []string
	for i, st := range steps {
		n := i + 1
		var label string
		switch {
		case st.s == w.step:
			label = w.theme.TableRowSelected.Render(fmt.Sprintf("%d. %s", n, st.label))
		case int(st.s) < int(w.step):
			label = w.theme.Subtle.Render(fmt.Sprintf("✓ %s", st.label))
		default:
			label = w.theme.Subtle.Render(fmt.Sprintf("%d. %s", n, st.label))
		}
		parts = append(parts, label)
	}
	return strings.Join(parts, w.theme.Subtle.Render("  ›  "))
}
