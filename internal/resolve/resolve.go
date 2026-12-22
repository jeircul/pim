// Package resolve maps role and scope filters to activation targets.
//
// The target scope is always the scope the user named, never the scope of the
// eligibility that covers it.
package resolve

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/jeircul/pim/internal/azure"
)

const (
	flagRole  = "--role"
	flagScope = "--scope"
)

// Request holds the user's filters.
type Request struct {
	Roles  []string
	Scopes []string
	// ScheduleID selects one eligibility and overrides Roles when it is found.
	ScheduleID string
}

// Target is one activation: the eligibility to link and the scope to activate.
type Target struct {
	Role  azure.Role
	Scope string
	// Trusted is true when Role is the only management group eligibility left
	// and nothing confirmed that the subscription in Scope lies under it.
	Trusted bool
}

// MGLookup returns the lowercased IDs of all subscriptions under a management
// group, and a warning for each child group it could not read.
type MGLookup func(ctx context.Context, mgID string) (subs map[string]struct{}, warnings []string, err error)

// Resolve returns the activation targets for req. Each scope filter must name
// one scope that an eligible role covers, and each role filter must yield a
// target, else Resolve returns a typed error and no targets. The result does not
// depend on the order of roles. A nil lookup disables management group
// membership checks.
func Resolve(ctx context.Context, roles []azure.Role, req Request, lookup MGLookup) ([]Target, error) {
	picks, err := selectRoles(sortedRoles(roles), req)
	if err != nil {
		return nil, err
	}
	candidates := slices.Compact(sortedRoles(slices.Concat(picks...)))
	if len(req.Scopes) == 0 {
		return nil, &ScopeRequiredError{Candidates: describe(candidates)}
	}

	groups := groupByDefinition(candidates)
	members := &membership{lookup: lookup, cache: map[string]mgResult{}}
	seen := map[string]struct{}{}
	granted := map[string]struct{}{}
	var targets []Target
	for _, filter := range req.Scopes {
		named, err := nameScope(filter, candidates)
		if err != nil {
			return nil, err
		}
		covered := false
		for _, group := range groups {
			role, trusted, err := members.cover(ctx, group, named, filter)
			if err != nil {
				return nil, err
			}
			if role == nil {
				continue
			}
			covered = true
			granted[definitionKey(*role)] = struct{}{}
			key := definitionKey(*role) + "|" + strings.ToLower(named)
			if _, ok := seen[key]; ok {
				continue
			}
			seen[key] = struct{}{}
			targets = append(targets, Target{Role: *role, Scope: named, Trusted: trusted})
		}
		if !covered {
			return nil, &NoMatchError{Flag: flagScope, Filter: filter, Warnings: members.warnings}
		}
	}
	for i, pick := range picks {
		if !slices.ContainsFunc(pick, func(r azure.Role) bool { _, ok := granted[definitionKey(r)]; return ok }) {
			return nil, &NoMatchError{Flag: flagRole, Filter: req.Roles[i], Scopes: req.Scopes, Warnings: members.warnings}
		}
	}
	return targets, nil
}

// Select returns the indices of candidates that match any filter. An exact match
// wins over a substring match. A substring that hits several distinct values
// returns an *AmbiguousError. A blank filter matches nothing. No filters select
// every candidate.
func Select(candidates, filters []string, flag string) ([]int, error) {
	selected := make([]bool, len(candidates))
	for _, filter := range filters {
		f := strings.ToLower(strings.TrimSpace(filter))
		if f == "" {
			continue
		}
		var exact, partial []int
		var names []string
		for i, c := range candidates {
			switch lower := strings.ToLower(c); {
			case lower == f:
				exact = append(exact, i)
			case strings.Contains(lower, f):
				partial = append(partial, i)
				names = appendDistinct(names, c)
			}
		}
		hits := exact
		if len(hits) == 0 {
			if len(names) > 1 {
				return nil, &AmbiguousError{Flag: flag, Filter: filter, Candidates: names, Hint: "use the exact name"}
			}
			hits = partial
		}
		for _, i := range hits {
			selected[i] = true
		}
	}

	var out []int
	for i := range candidates {
		if len(filters) == 0 || selected[i] {
			out = append(out, i)
		}
	}
	return out, nil
}

func sortedRoles(roles []azure.Role) []azure.Role {
	return slices.SortedFunc(slices.Values(roles), func(a, b azure.Role) int {
		return cmp.Or(
			cmp.Compare(strings.ToLower(a.RoleName), strings.ToLower(b.RoleName)),
			cmp.Compare(strings.ToLower(a.Scope), strings.ToLower(b.Scope)),
			cmp.Compare(a.EligibilityScheduleID, b.EligibilityScheduleID),
			cmp.Compare(a.RoleDefinitionID, b.RoleDefinitionID),
		)
	})
}

func selectRoles(roles []azure.Role, req Request) ([][]azure.Role, error) {
	if req.ScheduleID != "" {
		for _, r := range roles {
			if strings.EqualFold(r.EligibilityScheduleID, req.ScheduleID) {
				return [][]azure.Role{{r}}, nil
			}
		}
	}
	if len(req.Roles) == 0 {
		return nil, &RoleRequiredError{}
	}
	names := make([]string, len(roles))
	for i, r := range roles {
		names[i] = r.RoleName
	}
	picks := make([][]azure.Role, len(req.Roles))
	for i, filter := range req.Roles {
		idx, err := Select(names, []string{filter}, flagRole)
		if err != nil {
			return nil, err
		}
		if len(idx) == 0 {
			return nil, &NoMatchError{Flag: flagRole, Filter: filter}
		}
		for _, j := range idx {
			picks[i] = append(picks[i], roles[j])
		}
	}
	return picks, nil
}

func nameScope(filter string, candidates []azure.Role) (string, error) {
	f := trimScope(filter)
	if f == "" {
		return "", &ScopeRequiredError{Candidates: describe(candidates)}
	}
	if guid := azure.BareSubscriptionGUID(f); guid != "" {
		return azure.NormalizeScope("/subscriptions/" + guid), nil
	}
	if strings.HasPrefix(f, "/") {
		return azure.NormalizeScope(f), nil
	}

	lower := strings.ToLower(f)
	var exact, partial []azure.Role
	var scopes []string
	for _, r := range candidates {
		switch {
		case strings.EqualFold(azure.ManagementGroupIDFromScope(r.Scope), f),
			strings.EqualFold(strings.TrimSpace(r.ScopeDisplay), f):
			exact = append(exact, r)
			scopes = appendDistinct(scopes, trimScope(r.Scope))
		case strings.Contains(strings.ToLower(r.ScopeDisplay), lower),
			strings.Contains(strings.ToLower(r.Scope), lower):
			partial = append(partial, r)
		}
	}
	switch {
	case len(scopes) == 1:
		return azure.NormalizeScope(scopes[0]), nil
	case len(scopes) > 1:
		return "", &AmbiguousError{Flag: flagScope, Filter: filter, Candidates: describe(exact), Hint: "use the ARM path"}
	case len(partial) > 0:
		return "", &NotExactError{Filter: filter, Candidates: describe(partial)}
	default:
		return "", &NoMatchError{Flag: flagScope, Filter: filter}
	}
}

type mgResult struct {
	subs map[string]struct{}
	err  error
}

type membership struct {
	lookup   MGLookup
	cache    map[string]mgResult
	warnings []string
}

func (m *membership) cover(ctx context.Context, eligibilities []azure.Role, named, filter string) (role *azure.Role, trusted bool, err error) {
	var direct *azure.Role
	var groups []azure.Role
	var groupIDs []string
	for i, e := range eligibilities {
		if azure.ScopeIsChildOf(named, e.Scope) && (direct == nil || len(e.Scope) > len(direct.Scope)) {
			direct = &eligibilities[i]
		}
		if id := azure.ManagementGroupIDFromScope(e.Scope); id != "" {
			if ids := appendDistinct(groupIDs, id); len(ids) > len(groupIDs) {
				groupIDs = ids
				groups = append(groups, e)
			}
		}
	}
	if direct != nil {
		return direct, false, nil
	}

	subID := strings.ToLower(azure.SubscriptionIDFromScope(named))
	if subID == "" || len(groups) == 0 {
		return nil, false, nil
	}
	if subscription := "/subscriptions/" + subID; !strings.EqualFold(named, subscription) {
		return nil, false, &BelowSubscriptionError{
			Filter: filter, Role: groups[0].RoleName, Subscription: subscription, Eligibilities: describe(groups),
		}
	}
	if len(groups) == 1 {
		return &groups[0], true, nil
	}
	if m.lookup == nil {
		return nil, false, &AmbiguousError{
			Flag: flagScope, Filter: filter, Candidates: describe(groups),
			Hint: "several management groups grant this role; use a favorite with a schedule_id from pim search",
		}
	}
	var errs []error
	for i, id := range groupIDs {
		res := m.subscriptions(ctx, id)
		if _, ok := res.subs[subID]; ok {
			return &groups[i], false, nil
		}
		if res.err != nil {
			errs = append(errs, fmt.Errorf("list subscriptions under management group %s: %w", id, res.err))
		}
	}
	return nil, false, errors.Join(errs...)
}

func (m *membership) subscriptions(ctx context.Context, mgID string) mgResult {
	key := strings.ToLower(mgID)
	if res, ok := m.cache[key]; ok {
		return res
	}
	subs, warnings, err := m.lookup(ctx, mgID)
	m.warnings = append(m.warnings, warnings...)
	res := mgResult{subs: subs, err: err}
	m.cache[key] = res
	return res
}

func groupByDefinition(roles []azure.Role) [][]azure.Role {
	index := map[string]int{}
	var groups [][]azure.Role
	for _, r := range roles {
		key := definitionKey(r)
		i, ok := index[key]
		if !ok {
			i = len(groups)
			index[key] = i
			groups = append(groups, nil)
		}
		groups[i] = append(groups[i], r)
	}
	return groups
}

func definitionKey(r azure.Role) string {
	id := r.RoleDefinitionID[strings.LastIndex(r.RoleDefinitionID, "/")+1:]
	return strings.ToLower(cmp.Or(id, r.RoleName))
}

func trimScope(s string) string {
	return strings.TrimRight(strings.TrimSpace(s), "/")
}

func describe(roles []azure.Role) []string {
	var out []string
	for _, r := range roles {
		s := r.Scope
		if r.ScopeDisplay != "" {
			s = fmt.Sprintf("%s (%s)", r.ScopeDisplay, r.Scope)
		}
		out = appendDistinct(out, s)
	}
	return out
}

func appendDistinct(list []string, s string) []string {
	if slices.ContainsFunc(list, func(have string) bool { return strings.EqualFold(have, s) }) {
		return list
	}
	return append(list, s)
}
