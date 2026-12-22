package activate

import (
	"context"
	"errors"
	"fmt"
	"path"
	"slices"
	"strings"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"
	"github.com/jeircul/pim/internal/azure"
	"github.com/jeircul/pim/internal/resolve"
	"github.com/jeircul/pim/internal/tui/components"
	"github.com/jeircul/pim/internal/tui/styles"
)

// RoleListDoneMsg is sent when roles are selected and their scopes are still open.
type RoleListDoneMsg struct {
	Selected []azure.Role
}

// RoleListResolvedMsg is sent when the scope filters name every activation target.
type RoleListResolvedMsg struct {
	Targets []resolve.Target
}

// WizardFailedMsg is sent when an auto-submit run cannot load the roles, has
// filters that name no target, or has an invalid duration. The wizard activates
// nothing.
type WizardFailedMsg struct {
	Err error
}

// RoleList is Step 1 of the activation wizard: filterable single-select role list.
type RoleList struct {
	theme            styles.Theme
	keys             styles.KeyMap
	spinner          components.Spinner
	roles            []azure.Role    // list before the "/" filter
	visible          []int           // indices into roles matching filter
	active           map[string]bool // activeKey of each active assignment
	filter           string
	filtering        bool
	cursor           int
	loading          bool
	err              error
	notice           error // why the filters did not select a target
	width            int
	height           int
	loadFunc         func() ([]azure.Role, error)
	loadActiveFn     func() ([]azure.ActiveAssignment, error)
	roleFilter       []string
	scopeFilter      []string
	eligibilityScope string
	scheduleID       string
	autoSubmit       bool
}

// NewRoleList creates a RoleList model.
func NewRoleList(
	theme styles.Theme,
	keys styles.KeyMap,
	loadActive func() ([]azure.ActiveAssignment, error),
	roleFilter []string,
	scopeFilter []string,
	loadFunc func() ([]azure.Role, error),
	eligibilityScope string,
	scheduleID string,
	autoSubmit bool,
) RoleList {
	return RoleList{
		theme:            theme,
		keys:             keys,
		spinner:          components.NewSpinner(theme.Active),
		active:           map[string]bool{},
		loading:          true,
		loadFunc:         loadFunc,
		loadActiveFn:     loadActive,
		roleFilter:       roleFilter,
		scopeFilter:      scopeFilter,
		eligibilityScope: eligibilityScope,
		scheduleID:       scheduleID,
		autoSubmit:       autoSubmit,
	}
}

// Init starts the spinner and loads eligible roles plus active assignments
// in parallel. The active set is used to render an "(active)" indicator.
func (m RoleList) Init() tea.Cmd {
	return tea.Batch(
		m.spinner.Init(),
		func() tea.Msg {
			var (
				roles    []azure.Role
				active   []azure.ActiveAssignment
				rolesErr error
			)
			done := make(chan struct{}, 2)
			go func() {
				roles, rolesErr = m.loadFunc()
				done <- struct{}{}
			}()
			go func() {
				if m.loadActiveFn != nil {
					active, _ = m.loadActiveFn()
				}
				done <- struct{}{}
			}()
			<-done
			<-done
			return roleListLoadMsg{roles: roles, active: active, err: rolesErr}
		},
	)
}

type roleListLoadMsg struct {
	roles  []azure.Role
	active []azure.ActiveAssignment
	err    error
}

// Update handles messages.
func (m RoleList) Update(msg tea.Msg) (RoleList, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width = msg.Width
		m.height = msg.Height

	case roleListLoadMsg:
		m.loading = false
		m.err = msg.err
		m.roles = msg.roles
		for _, a := range msg.active {
			m.active[activeKey(a.RoleDefinitionID, a.Scope)] = true
		}
		m.applyFilter()
		if m.err != nil {
			if m.autoSubmit {
				return m, failedCmd(m.err)
			}
			return m, nil
		}
		cmd := m.autoAdvance()
		return m, cmd

	case tea.KeyPressMsg:
		if m.loading || m.err != nil {
			break
		}
		if m.filtering {
			return m.updateFilter(msg)
		}
		switch {
		case key.Matches(msg, m.keys.Up):
			if m.cursor > 0 {
				m.cursor--
			}
		case key.Matches(msg, m.keys.Down):
			if m.cursor < len(m.visible)-1 {
				m.cursor++
			}
		case msg.String() == "/":
			m.filtering = true
		case msg.String() == "esc":
			if m.filter != "" {
				m.filter = ""
				m.applyFilter()
				m.cursor = 0
			}
		case key.Matches(msg, m.keys.Enter), msg.String() == "right", msg.String() == "l":
			if len(m.visible) > 0 {
				cmd := m.pick(m.roles[m.visible[m.cursor]])
				return m, cmd
			}
		}

	default:
		var cmd tea.Cmd
		m.spinner, cmd = m.spinner.Update(msg)
		return m, cmd
	}

	return m, nil
}

func (m RoleList) updateFilter(msg tea.KeyPressMsg) (RoleList, tea.Cmd) {
	switch msg.String() {
	case "enter":
		m.filtering = false
	case "esc":
		m.filter = ""
		m.filtering = false
		m.applyFilter()
		m.cursor = 0
	case "backspace":
		if len(m.filter) > 0 {
			m.filter = m.filter[:len(m.filter)-1]
			m.applyFilter()
			m.cursor = 0
		}
	case "space":
		m.filter += " "
		m.applyFilter()
		m.cursor = 0
	default:
		if r := msg.String(); len(r) == 1 {
			m.filter += r
			m.applyFilter()
			m.cursor = 0
		}
	}
	return m, nil
}

// applyFilter rebuilds the visible index list based on current filter.
func (m *RoleList) applyFilter() {
	m.visible = m.visible[:0]
	lower := strings.ToLower(m.filter)
	for i, r := range m.roles {
		if lower == "" || strings.Contains(strings.ToLower(r.RoleName), lower) ||
			strings.Contains(strings.ToLower(r.ScopeDisplay), lower) {
			m.visible = append(m.visible, i)
		}
	}
	if m.cursor >= len(m.visible) {
		m.cursor = max(0, len(m.visible)-1)
	}
}

// autoAdvance skips the manual pick when the filters are enough. With scope
// filters it resolves them to targets. Without, it selects a single role and
// leaves the scope to the user.
func (m *RoleList) autoAdvance() tea.Cmd {
	if len(m.scopeFilter) == 0 {
		return m.autoSelect()
	}
	targets, err := m.resolveFilters()
	if err == nil {
		return resolvedCmd(targets)
	}
	if m.autoSubmit {
		m.err = err
		return failedCmd(err)
	}
	var roleRequired *resolve.RoleRequiredError
	if !errors.As(err, &roleRequired) {
		m.notice = err
	}
	m.narrow()
	return nil
}

// autoSelect selects the role with the schedule ID, else the only role with an
// exact --role name. A resource group role has no scope step, so an auto-submit
// run leaves it to a manual pick.
func (m *RoleList) autoSelect() tea.Cmd {
	matches := slices.DeleteFunc(slices.Clone(m.roles), func(r azure.Role) bool { return !m.hasSchedule(r) })
	if len(matches) == 0 {
		matches = slices.DeleteFunc(slices.Clone(m.roles), func(r azure.Role) bool { return !m.hasRoleName(r) })
	}
	if len(matches) != 1 {
		return nil
	}
	if m.autoSubmit && !hasScopeTree(matches[0]) {
		return nil
	}
	return selectedCmd(matches[0])
}

// pick handles a manual selection. Scope filters must name a scope that r
// covers. A partial or blank name leaves the scope to the user.
func (m *RoleList) pick(r azure.Role) tea.Cmd {
	if len(m.scopeFilter) == 0 {
		return selectedCmd(r)
	}
	targets, err := m.resolveRole(r)
	if err == nil {
		return resolvedCmd(targets)
	}
	if !m.autoSubmit && namesNoScope(err) {
		return selectedCmd(r)
	}
	m.notice = err
	return nil
}

// resolveFilters resolves all filters. It tries the roles at the recorded
// eligibility scope first, because that scope tells management groups apart.
func (m *RoleList) resolveFilters() ([]resolve.Target, error) {
	req := resolve.Request{Roles: m.roleFilter, Scopes: m.scopeFilter, ScheduleID: m.scheduleID}
	if m.eligibilityScope != "" {
		recorded := slices.DeleteFunc(slices.Clone(m.roles), func(r azure.Role) bool {
			return !m.hasSchedule(r) && (!strings.EqualFold(r.Scope, m.eligibilityScope) || !m.hasRoleName(r))
		})
		if targets, err := resolve.Resolve(context.Background(), recorded, req, nil); err == nil {
			return targets, nil
		}
	}
	return resolve.Resolve(context.Background(), m.roles, req, nil)
}

func (m *RoleList) resolveRole(r azure.Role) ([]resolve.Target, error) {
	req := resolve.Request{Roles: []string{r.RoleName}, Scopes: m.scopeFilter}
	return resolve.Resolve(context.Background(), []azure.Role{r}, req, nil)
}

// narrow keeps the roles that partly match --role and that a manual pick can
// take further. It keeps all roles when none do.
func (m *RoleList) narrow() {
	kept := slices.DeleteFunc(slices.Clone(m.roles), func(r azure.Role) bool {
		if len(m.roleFilter) > 0 && !slices.ContainsFunc(m.roleFilter, func(f string) bool {
			return strings.Contains(strings.ToLower(r.RoleName), strings.ToLower(strings.TrimSpace(f)))
		}) {
			return true
		}
		_, err := m.resolveRole(r)
		return err != nil && !namesNoScope(err)
	})
	if len(kept) == 0 {
		return
	}
	m.roles = kept
	m.applyFilter()
}

func (m *RoleList) hasSchedule(r azure.Role) bool {
	return m.scheduleID != "" && strings.EqualFold(r.EligibilityScheduleID, m.scheduleID)
}

func (m *RoleList) hasRoleName(r azure.Role) bool {
	return slices.ContainsFunc(m.roleFilter, func(f string) bool { return strings.EqualFold(r.RoleName, f) })
}

// namesNoScope reports whether err means that a scope filter was partial or blank.
func namesNoScope(err error) bool {
	var notExact *resolve.NotExactError
	var required *resolve.ScopeRequiredError
	return errors.As(err, &notExact) || errors.As(err, &required)
}

// hasScopeTree reports whether the user can pick a scope below r. Other roles
// are already at leaf scope.
func hasScopeTree(r azure.Role) bool {
	kind := r.ScopeKind()
	return kind == azure.ScopeManagementGroup || kind == azure.ScopeSubscription
}

func selectedCmd(r azure.Role) tea.Cmd {
	return func() tea.Msg { return RoleListDoneMsg{Selected: []azure.Role{r}} }
}

func resolvedCmd(targets []resolve.Target) tea.Cmd {
	return func() tea.Msg { return RoleListResolvedMsg{Targets: targets} }
}

func failedCmd(err error) tea.Cmd {
	return func() tea.Msg { return WizardFailedMsg{Err: err} }
}

// activeKey joins the role GUID and the scope, because Azure prefixes role
// definition IDs with a scope.
func activeKey(roleDefinitionID, scope string) string {
	return strings.ToLower(path.Base(roleDefinitionID) + "|" + strings.TrimRight(scope, "/"))
}

// Editing reports whether the filter text field is active.
func (m RoleList) Editing() bool { return m.filtering }

// View renders the role list step.
func (m RoleList) View() string {
	var sb strings.Builder

	if m.loading {
		sb.WriteString(m.spinner.View() + " loading roles…\n")
		return sb.String()
	}
	if m.err != nil {
		sb.WriteString(m.theme.Subtle.Width(m.width).Render("error: "+m.err.Error()) + "\n")
		return sb.String()
	}

	sb.WriteString(m.theme.Title.Render("Select role to activate:") + "\n")

	if m.notice != nil {
		sb.WriteString(m.theme.DangerText.Width(m.width).Render(m.notice.Error()) + "\n\n")
	}

	// Filter bar
	if m.filtering {
		sb.WriteString(m.theme.Subtle.Render("/ ") + m.filter + "█\n\n")
	} else if m.filter != "" {
		sb.WriteString(m.theme.Subtle.Render("/ "+m.filter+"  (esc clear)") + "\n\n")
	} else {
		sb.WriteString(m.theme.Subtle.Render("/ filter") + "\n\n")
	}

	for pos, ri := range m.visible {
		r := m.roles[ri]
		scope := azure.DefaultScopeDisplay(r.Scope, r.ScopeDisplay)
		line := fmt.Sprintf("  %-40s %s", r.RoleName, m.theme.Subtle.Render(scope))
		if m.active[activeKey(r.RoleDefinitionID, r.Scope)] {
			line += " " + m.theme.Subtle.Render("(active)")
		}
		if pos == m.cursor {
			line = m.theme.TableRowSelected.Render("▸") + line[1:]
		}
		sb.WriteString(line + "\n")
	}

	sb.WriteString("\n")
	hints := []key.Binding{m.keys.Up, m.keys.Down, m.keys.Enter, m.keys.Back, m.keys.Quit}
	sb.WriteString(components.RenderStatusBar(m.theme.HelpKey, m.theme.HelpDesc, m.theme.Subtle, hints,
		"/ filter  → activate"))

	return sb.String()
}
