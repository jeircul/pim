package headless

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/jeircul/pim/internal/app"
	"github.com/jeircul/pim/internal/azure"
	"github.com/jeircul/pim/internal/resolve"
	"github.com/jeircul/pim/internal/state"
)

// ClientAPI is the subset of azure.Client methods used by headless execution.
type ClientAPI interface {
	PrincipalID(ctx context.Context) (string, error)
	GetActiveAssignments(ctx context.Context) ([]azure.ActiveAssignment, error)
	GetEligibleRoles(ctx context.Context) ([]azure.Role, error)
	ActivateRole(ctx context.Context, role azure.Role, principalID, justification string, minutes int, targetScope string) (azure.Outcome, error)
	DeactivateRole(ctx context.Context, assignment azure.ActiveAssignment, principalID string) (*azure.ScheduleResponse, error)
	ListAllSubscriptionsUnderMG(ctx context.Context, mgID string) ([]azure.Subscription, map[string]string, []string, error)
}

var _ ClientAPI = (*azure.Client)(nil)

// Run executes the requested command without a TUI and returns an exit error if any.
func Run(ctx context.Context, a *app.App) error {
	return dispatch(ctx, a, a.Client, os.Stdout, os.Stderr)
}

// dispatch resolves the caller's identity only for commands that send it.
func dispatch(ctx context.Context, a *app.App, client ClientAPI, out, errOut io.Writer) error {
	switch a.Config.Command {
	case app.CmdActivate:
		return runActivate(ctx, a, client, out)
	case app.CmdDeactivate:
		principalID, err := client.PrincipalID(ctx)
		if err != nil {
			return fmt.Errorf("resolve identity: %w", err)
		}
		return runDeactivate(ctx, a, client, principalID, out)
	case app.CmdSearch:
		return runSearchWithErr(ctx, a, client, out, errOut)
	default:
		return runStatus(ctx, a, client, out)
	}
}

func runStatus(ctx context.Context, a *app.App, client ClientAPI, out io.Writer) error {
	assignments, err := client.GetActiveAssignments(ctx)
	if err != nil {
		return fmt.Errorf("get active assignments: %w", err)
	}

	if a.Config.Output == app.OutputJSON {
		return jsonOut(assignments, out)
	}

	if len(assignments) == 0 {
		fmt.Fprintln(out, "No active PIM elevations.")
		return nil
	}

	tw := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "ROLE\tSCOPE\tEXPIRES")
	for _, a := range assignments {
		fmt.Fprintf(tw, "%s\t%s\t%s\n", a.RoleName, a.ScopeDisplay, a.ExpiryDisplay())
	}
	return tw.Flush()
}

func runDeactivate(ctx context.Context, a *app.App, client ClientAPI, principalID string, out io.Writer) error {
	if len(a.Config.Roles) == 0 && len(a.Config.Scopes) == 0 && !a.Config.Yes {
		return fmt.Errorf("--headless deactivate requires --role or --scope; use --yes to deactivate all")
	}

	assignments, err := client.GetActiveAssignments(ctx)
	if err != nil {
		return fmt.Errorf("get active assignments: %w", err)
	}

	all, inherited, permanent := partitionDeactivatable(assignments)
	for _, inh := range inherited {
		fmt.Fprintf(os.Stderr, "skipping inherited assignment: %s @ %s (cannot self-deactivate group-inherited roles)\n",
			inh.RoleName, inh.ScopeDisplay)
	}
	for _, p := range permanent {
		fmt.Fprintf(os.Stderr, "skipping permanent assignment: %s @ %s (no expiry; not PIM-activated)\n",
			p.RoleName, p.ScopeDisplay)
	}

	targets, err := filterAssignments(all, a.Config.Roles, a.Config.Scopes)
	if err != nil {
		return err
	}
	if len(targets) == 0 {
		if len(a.Config.Roles) > 0 || len(a.Config.Scopes) > 0 {
			return fmt.Errorf("no active assignments match --role / --scope filters")
		}
		fmt.Fprintln(out, "No matching active assignments.")
		return nil
	}

	var lastErr error
	for _, assignment := range targets {
		if _, err := client.DeactivateRole(ctx, assignment, principalID); err != nil {
			fmt.Fprintf(os.Stderr, "deactivate %s@%s: %v\n", assignment.RoleName, assignment.ScopeDisplay, err)
			lastErr = err
			continue
		}
		fmt.Fprintf(out, "Deactivated: %s @ %s\n", assignment.RoleName, assignment.ScopeDisplay)
	}
	return lastErr
}

// activationMinutes returns the --time value, else default_duration.
func activationMinutes(a *app.App) (int, error) {
	if a.Config.TimeStr != "" {
		return azure.ParseDurationMinutes(a.Config.TimeStr)
	}
	minutes, err := azure.ParseDurationMinutes(a.Store.DefaultDuration())
	if err != nil {
		return 0, fmt.Errorf("default_duration in config.toml: %w", err)
	}
	return minutes, nil
}

func runActivate(ctx context.Context, a *app.App, client ClientAPI, out io.Writer) error {
	cfg := a.Config
	if !cfg.HasRoleFilter() {
		return fmt.Errorf("--headless activate requires --role")
	}

	minutes, err := activationMinutes(a)
	if err != nil {
		return err
	}
	duration := azure.HumanDuration(minutes)

	principalID, err := client.PrincipalID(ctx)
	if err != nil {
		return fmt.Errorf("resolve identity: %w", err)
	}

	progressf(os.Stderr, "loading eligible roles")
	roles, err := client.GetEligibleRoles(ctx)
	if err != nil {
		return fmt.Errorf("get eligible roles: %w", err)
	}

	targets, err := resolve.Resolve(ctx, roles, resolve.Request{Roles: cfg.Roles, Scopes: cfg.Scopes}, subscriptionLookup(client))
	if err != nil {
		return err
	}

	var lastErr error
	granted := false
	for i, target := range targets {
		scope := target.Scope
		progressf(os.Stderr, "activating %s @ %s (%d/%d)", target.Role.RoleName, scope, i+1, len(targets))
		outcome, err := client.ActivateRole(ctx, target.Role, principalID, cfg.Justification, minutes, scope)
		var widen *azure.WidenRequiredError
		if errors.As(err, &widen) {
			if cfg.AllowWiden {
				scope = widen.Wider
				outcome, err = client.ActivateRole(ctx, target.Role, principalID, cfg.Justification, minutes, scope)
			} else {
				err = fmt.Errorf("%w; to activate the whole subscription, rerun with --allow-widen", err)
			}
		}
		if err != nil {
			if target.Trusted && isCoverageError(err) {
				err = fmt.Errorf("subscription not confirmed under management group %s, check with pim search: %w",
					azure.ManagementGroupIDFromScope(target.Role.Scope), err)
			}
			fmt.Fprintf(os.Stderr, "activate %s@%s: %v\n", target.Role.RoleName, scope, err)
			lastErr = err
			continue
		}
		if widen != nil {
			fmt.Fprintf(os.Stderr, "widened: requested %s, %s at %s\n", widen.Requested, outcome, scope)
		}
		fmt.Fprintln(out, outcomeLine(outcome, target.Role.RoleName, scope, duration))
		if !outcome.Granted() {
			continue
		}
		granted = true
		a.Store.AddRecentActivation(state.RecentActivation{
			Role:             target.Role.RoleName,
			Scope:            scope,
			ScopeDisplay:     azure.DefaultScopeDisplay(scope, ""),
			EligibilityScope: target.Role.Scope,
			ScheduleID:       target.Role.EligibilityScheduleID,
			Duration:         duration,
			Justification:    cfg.Justification,
			ActivatedAt:      time.Now(),
		})
	}

	if granted {
		fmt.Fprintln(os.Stderr, azure.RefreshHint)
	}
	if lastErr != nil {
		a.Store.AddRecentJustification(cfg.Justification)
		_ = a.Store.SaveState()
		return lastErr
	}

	a.Store.AddRecentJustification(cfg.Justification)
	return a.Store.SaveState()
}

func outcomeLine(outcome azure.Outcome, roleName, scope, duration string) string {
	phrase := outcome.String()
	line := fmt.Sprintf("%s%s: %s @ %s", strings.ToUpper(phrase[:1]), phrase[1:], roleName, scope)
	switch outcome.Kind {
	case azure.OutcomeAlreadyActive:
		return line + "; see pim status"
	case azure.OutcomeAlreadyRequested:
		return line
	default:
		return line + " for " + duration
	}
}

func isCoverageError(err error) bool {
	var apiErr *azure.APIError
	if !errors.As(err, &apiErr) {
		return false
	}
	switch strings.ToLower(apiErr.Code) {
	case "insufficientpermissions", "authorizationfailed", "subscriptionnotfound":
		return true
	case "roleassignmentrequestpolicyvalidationfailed":
		return strings.Contains(apiErr.Message, "EligibilityRule")
	default:
		return false
	}
}

func subscriptionLookup(client ClientAPI) resolve.MGLookup {
	return func(ctx context.Context, mgID string) (map[string]struct{}, []string, error) {
		progressf(os.Stderr, "expanding management group %s", mgID)
		list, _, warnings, err := client.ListAllSubscriptionsUnderMG(ctx, mgID)
		for _, w := range warnings {
			fmt.Fprintf(os.Stderr, "warning: %s\n", w)
		}
		subs := make(map[string]struct{}, len(list))
		for _, s := range list {
			subs[strings.ToLower(s.ID)] = struct{}{}
		}
		return subs, warnings, err
	}
}

func filterAssignments(assignments []azure.ActiveAssignment, roleFilters, scopeFilters []string) ([]azure.ActiveAssignment, error) {
	roleNames := make([]string, len(assignments))
	displays := make([]string, len(assignments))
	for i, a := range assignments {
		roleNames[i] = a.RoleName
		displays[i] = a.ScopeDisplay
	}

	roleIdx, err := resolve.Select(roleNames, roleFilters, "--role")
	if err != nil {
		return nil, err
	}

	inScope := make([]bool, len(assignments))
	for _, sf := range scopeFilters {
		expanded, _ := azure.ExpandScopeFilter(sf)
		named := azure.SubscriptionIDFromScope(expanded) != "" || azure.ManagementGroupIDFromScope(expanded) != ""
		if !named && strings.HasPrefix(expanded, "/") {
			continue
		}
		armMatch := false
		for i, a := range assignments {
			if named && azure.ScopeIsChildOf(a.Scope, expanded) {
				inScope[i] = true
				armMatch = true
			}
		}
		if armMatch {
			continue
		}
		idx, err := resolve.Select(displays, []string{sf}, "--scope")
		if err != nil {
			return nil, err
		}
		for _, i := range idx {
			inScope[i] = true
		}
	}

	var out []azure.ActiveAssignment
	for _, i := range roleIdx {
		if len(scopeFilters) == 0 || inScope[i] {
			out = append(out, assignments[i])
		}
	}
	return out, nil
}

// matchesAny reports whether s contains any filter as a substring (case-insensitive).
func matchesAny(s string, filters []string) bool {
	if len(filters) == 0 {
		return true
	}
	sl := strings.ToLower(s)
	for _, f := range filters {
		if strings.Contains(sl, strings.ToLower(f)) {
			return true
		}
	}
	return false
}

// matchBest returns true if s matches any filter using exact-first, substring-fallback policy.
// Returns an ambiguity error if multiple substring matches exist and no exact match was found.
// This is a per-candidate check; for global policy use resolve.Select.
func matchBest(s string, filters []string) (bool, error) {
	if len(filters) == 0 {
		return true, nil
	}
	sl := strings.ToLower(s)
	for _, f := range filters {
		if sl == strings.ToLower(f) {
			return true, nil
		}
	}
	var subHits []string
	for _, f := range filters {
		if strings.Contains(sl, strings.ToLower(f)) {
			subHits = append(subHits, f)
		}
	}
	if len(subHits) == 0 {
		return false, nil
	}
	if len(subHits) > 1 {
		return false, fmt.Errorf("'%s' is ambiguous: matched '%s' — use exact name",
			subHits[0], strings.Join(subHits, "', '"))
	}
	return true, nil
}

// partitionDeactivatable splits assignments into ones safe to deactivate
// versus ones that should be skipped: inherited (group membership, cannot
// self-deactivate) and permanent (no expiry, not PIM-activated).
func partitionDeactivatable(assignments []azure.ActiveAssignment) (deactivatable, inherited, permanent []azure.ActiveAssignment) {
	for _, a := range assignments {
		switch {
		case strings.EqualFold(a.MemberType, "Inherited"):
			inherited = append(inherited, a)
		case a.IsPermanent():
			permanent = append(permanent, a)
		default:
			deactivatable = append(deactivatable, a)
		}
	}
	return deactivatable, inherited, permanent
}

func jsonOut(v any, out io.Writer) error {
	enc := json.NewEncoder(out)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}
