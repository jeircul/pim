package resolve

import (
	"fmt"
	"strings"
)

// RoleRequiredError reports a request that selects no role.
type RoleRequiredError struct{}

func (e *RoleRequiredError) Error() string { return "--role is required" }

// ScopeRequiredError reports a request that names no scope.
type ScopeRequiredError struct {
	// Candidates lists the scopes the matching roles are eligible at.
	Candidates []string
}

func (e *ScopeRequiredError) Error() string {
	return fmt.Sprintf("--scope is required; eligible at: %s", strings.Join(e.Candidates, ", "))
}

// NotExactError reports a scope filter that only partly matches eligible scopes.
type NotExactError struct {
	Filter     string
	Candidates []string
}

func (e *NotExactError) Error() string {
	return fmt.Sprintf("--scope '%s' is not an exact match; use one of: %s", e.Filter, strings.Join(e.Candidates, ", "))
}

// BelowSubscriptionError reports a scope inside a subscription that only a
// management group eligibility could cover. Azure refuses that activation, so
// the user must name the subscription to get the role.
type BelowSubscriptionError struct {
	Filter string
	Role   string
	// Subscription is the ARM path of the subscription that holds the scope.
	Subscription string
	// Eligibilities lists the management groups that grant the role.
	Eligibilities []string
}

func (e *BelowSubscriptionError) Error() string {
	return fmt.Sprintf("--scope '%s' is below a subscription, and %s is eligible only at %s; Azure refuses this activation; to activate the whole subscription, use --scope %s",
		e.Filter, e.Role, strings.Join(e.Eligibilities, ", "), e.Subscription)
}

// NoMatchError reports a filter that no eligible role satisfies.
type NoMatchError struct {
	// Flag is the CLI flag the filter came from.
	Flag   string
	Filter string
	// Scopes is set when the role exists but covers none of these scope filters.
	Scopes []string
	// Warnings lists management groups that could not be searched, so the
	// absence of a match is not certain.
	Warnings []string
}

func (e *NoMatchError) Error() string {
	msg := fmt.Sprintf("no eligible roles match %s '%s'", e.Flag, e.Filter)
	if len(e.Scopes) > 0 {
		msg += fmt.Sprintf(" at --scope '%s'", strings.Join(e.Scopes, "', '"))
	}
	if e.Flag == flagScope {
		msg += "; use an ARM path or a subscription GUID from pim search"
	}
	if len(e.Warnings) > 0 {
		msg += fmt.Sprintf(" (management groups not searched: %d)", len(e.Warnings))
	}
	return msg
}

// AmbiguousError reports a filter that matches several values.
type AmbiguousError struct {
	// Flag is the CLI flag the filter came from.
	Flag       string
	Filter     string
	Candidates []string
	// Hint tells the user how to name one value.
	Hint string
}

func (e *AmbiguousError) Error() string {
	return fmt.Sprintf("%s '%s' is ambiguous: matched '%s'; %s",
		e.Flag, e.Filter, strings.Join(e.Candidates, "', '"), e.Hint)
}
