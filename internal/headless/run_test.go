package headless

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/jeircul/pim/internal/app"
	"github.com/jeircul/pim/internal/azure"
	"github.com/jeircul/pim/internal/state"
)

type mockClient struct {
	principalErr  error
	principalHits int
	principals    []string
	active        []azure.ActiveAssignment
	activeErr     error
	eligible      []azure.Role
	eligibleErr   error
	activateErr   error
	outcome       azure.Outcome
	refuseRG      bool
	activated     []string
	deactivateErr error
	mgSubs        map[string][]azure.Subscription
	mgSubsErr     error
	mgSubsCalls   int
	mgWarnings    map[string][]string
	mgParents     map[string]map[string]string
}

func (m *mockClient) PrincipalID(_ context.Context) (string, error) {
	m.principalHits++
	return "uid-1", m.principalErr
}

func (m *mockClient) GetActiveAssignments(_ context.Context) ([]azure.ActiveAssignment, error) {
	return m.active, m.activeErr
}

func (m *mockClient) GetEligibleRoles(_ context.Context) ([]azure.Role, error) {
	return m.eligible, m.eligibleErr
}

func (m *mockClient) ActivateRole(_ context.Context, role azure.Role, principalID, justification string, minutes int, targetScope string) (azure.Outcome, error) {
	m.activated = append(m.activated, targetScope)
	m.principals = append(m.principals, principalID)
	if m.activateErr != nil {
		return azure.Outcome{}, m.activateErr
	}
	if m.refuseRG && azure.IsResourceGroupScope(targetScope) {
		return azure.Outcome{}, &azure.WidenRequiredError{
			Requested: targetScope,
			Wider:     "/subscriptions/" + azure.SubscriptionIDFromScope(targetScope),
			Err:       &azure.APIError{StatusCode: 403, Code: "AuthorizationFailed", Message: "refused"},
		}
	}
	if m.outcome == (azure.Outcome{}) {
		return azure.Outcome{Kind: azure.OutcomeActivated}, nil
	}
	return m.outcome, nil
}

func (m *mockClient) DeactivateRole(_ context.Context, assignment azure.ActiveAssignment, principalID string) (*azure.ScheduleResponse, error) {
	m.principals = append(m.principals, principalID)
	if m.deactivateErr != nil {
		return nil, m.deactivateErr
	}
	return &azure.ScheduleResponse{}, nil
}

func (m *mockClient) ListAllSubscriptionsUnderMG(_ context.Context, mgID string) ([]azure.Subscription, map[string]string, []string, error) {
	m.mgSubsCalls++
	if m.mgSubsErr != nil {
		return nil, nil, nil, m.mgSubsErr
	}
	var warnings []string
	if m.mgWarnings != nil {
		warnings = m.mgWarnings[mgID]
	}
	var parents map[string]string
	if m.mgParents != nil {
		parents = m.mgParents[mgID]
	}
	return m.mgSubs[mgID], parents, warnings, nil
}

func newTestApp(t *testing.T, cfg app.Config) *app.App {
	t.Helper()
	store, err := state.New(t.TempDir())
	if err != nil {
		t.Fatalf("state.New: %v", err)
	}
	return &app.App{Store: store, Config: cfg}
}

func captureOutput(t *testing.T, fn func(w io.Writer) error) (string, error) {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe: %v", err)
	}
	fnErr := fn(w)
	w.Close()
	out, err := io.ReadAll(r)
	r.Close()
	if err != nil {
		t.Fatalf("read pipe: %v", err)
	}
	return string(out), fnErr
}

func TestDispatchResolvesIdentityOnlyWhenACommandSendsIt(t *testing.T) {
	errIdentity := errors.New("no identity")
	tests := []struct {
		name           string
		cfg            app.Config
		principalErr   error
		wantHits       int
		wantPrincipals []string
	}{
		{"status", app.Config{Command: app.CmdStatus}, errIdentity, 0, nil},
		{"no command", app.Config{}, errIdentity, 0, nil},
		{"search", app.Config{Command: app.CmdSearch}, errIdentity, 0, nil},
		{"activate", app.Config{Command: app.CmdActivate, Roles: []string{"Reader"}, Scopes: []string{testSub}}, nil, 1, []string{"uid-1"}},
		{"deactivate", app.Config{Command: app.CmdDeactivate, Roles: []string{"Reader"}}, nil, 1, []string{"uid-1"}},
		{"activate without identity", app.Config{Command: app.CmdActivate, Roles: []string{"Reader"}, Scopes: []string{testSub}}, errIdentity, 1, nil},
		{"deactivate without identity", app.Config{Command: app.CmdDeactivate, Roles: []string{"Reader"}}, errIdentity, 1, nil},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			client := &mockClient{
				principalErr: tc.principalErr,
				eligible:     []azure.Role{eligibleRole("Reader", testSub, "my-subscription")},
				active:       []azure.ActiveAssignment{{RoleName: "Reader", Scope: testSub, EndDateTime: "2099-01-01T00:00:00Z"}},
			}
			err := dispatch(t.Context(), newTestApp(t, tc.cfg), client, io.Discard, io.Discard)
			wantErr := tc.wantHits > 0 && tc.principalErr != nil
			if errors.Is(err, errIdentity) != wantErr || (!wantErr && err != nil) {
				t.Errorf("err = %v, want identity error = %v", err, wantErr)
			}
			if client.principalHits != tc.wantHits {
				t.Errorf("PrincipalID calls = %d, want %d", client.principalHits, tc.wantHits)
			}
			if !slices.Equal(client.principals, tc.wantPrincipals) {
				t.Errorf("principals sent = %q, want %q", client.principals, tc.wantPrincipals)
			}
		})
	}
}

func TestRunActivate(t *testing.T) {
	eligibleRole := azure.Role{
		RoleName:              "Contributor",
		Scope:                 "/subscriptions/sub-1",
		RoleDefinitionID:      "rd-1",
		EligibilityScheduleID: "/sched/1",
	}

	tests := []struct {
		name    string
		cfg     app.Config
		client  *mockClient
		wantErr string
		wantOut string
	}{
		{
			name: "missing required flags no role",
			cfg: app.Config{
				Command:       app.CmdActivate,
				Scopes:        []string{"/subscriptions/sub-1"},
				TimeStr:       "1h",
				Justification: "need access",
			},
			client:  &mockClient{},
			wantErr: "requires",
		},
		{
			name: "no matching eligible roles",
			cfg: app.Config{
				Command:       app.CmdActivate,
				Roles:         []string{"Owner"},
				Scopes:        []string{"/subscriptions/sub-1"},
				TimeStr:       "1h",
				Justification: "need access",
			},
			client: &mockClient{
				eligible: []azure.Role{eligibleRole},
			},
			wantErr: "no eligible roles",
		},
		{
			name: "successful activation",
			cfg: app.Config{
				Command:       app.CmdActivate,
				Roles:         []string{"Contributor"},
				Scopes:        []string{"/subscriptions/sub-1"},
				TimeStr:       "1h",
				Justification: "need access",
			},
			client: &mockClient{
				eligible: []azure.Role{eligibleRole},
			},
			wantOut: "Activated:",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			a := newTestApp(t, tc.cfg)
			out, err := captureOutput(t, func(w io.Writer) error {
				return runActivate(context.Background(), a, tc.client, w)
			})
			if tc.wantErr != "" {
				if err == nil {
					t.Fatalf("want error containing %q, got nil", tc.wantErr)
				}
				if !strings.Contains(err.Error(), tc.wantErr) {
					t.Errorf("error %q does not contain %q", err.Error(), tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if tc.wantOut != "" && !strings.Contains(out, tc.wantOut) {
				t.Errorf("output %q does not contain %q", out, tc.wantOut)
			}
		})
	}
}

func TestRunDeactivate(t *testing.T) {
	activeAssignment := azure.ActiveAssignment{
		RoleName:         "Contributor",
		Scope:            "/subscriptions/sub-1",
		ScopeDisplay:     "My Sub",
		RoleDefinitionID: "rd-1",
		EndDateTime:      "2099-01-01T00:00:00Z",
	}

	tests := []struct {
		name    string
		cfg     app.Config
		client  *mockClient
		wantErr string
		wantOut string
	}{
		{
			name: "no filters no yes flag",
			cfg: app.Config{
				Command: app.CmdDeactivate,
			},
			client:  &mockClient{active: []azure.ActiveAssignment{activeAssignment}},
			wantErr: "--headless deactivate requires",
		},
		{
			name: "no matching active assignments with filter returns error",
			cfg: app.Config{
				Command: app.CmdDeactivate,
				Roles:   []string{"Owner"},
			},
			client: &mockClient{
				active: []azure.ActiveAssignment{activeAssignment},
			},
			wantErr: "no active assignments match",
		},
		{
			name: "successful deactivation",
			cfg: app.Config{
				Command: app.CmdDeactivate,
				Roles:   []string{"Contributor"},
			},
			client: &mockClient{
				active: []azure.ActiveAssignment{activeAssignment},
			},
			wantOut: "Deactivated:",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			a := newTestApp(t, tc.cfg)
			out, err := captureOutput(t, func(w io.Writer) error {
				return runDeactivate(context.Background(), a, tc.client, "uid-1", w)
			})
			if tc.wantErr != "" {
				if err == nil {
					t.Fatalf("want error containing %q, got nil", tc.wantErr)
				}
				if !strings.Contains(err.Error(), tc.wantErr) {
					t.Errorf("error %q does not contain %q", err.Error(), tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if tc.wantOut != "" && !strings.Contains(out, tc.wantOut) {
				t.Errorf("output %q does not contain %q", out, tc.wantOut)
			}
		})
	}
}

func TestRunDeactivateYesFlag(t *testing.T) {
	activeAssignment := azure.ActiveAssignment{
		RoleName:         "Contributor",
		Scope:            "/subscriptions/sub-1",
		ScopeDisplay:     "My Sub",
		RoleDefinitionID: "rd-1",
		EndDateTime:      "2099-01-01T00:00:00Z",
	}

	a := newTestApp(t, app.Config{
		Command: app.CmdDeactivate,
		Yes:     true,
	})
	client := &mockClient{
		active: []azure.ActiveAssignment{activeAssignment},
	}

	out, err := captureOutput(t, func(w io.Writer) error {
		return runDeactivate(context.Background(), a, client, "uid-1", w)
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !strings.Contains(out, "Deactivated:") {
		t.Errorf("output %q does not contain %q", out, "Deactivated:")
	}
}

func TestRunDeactivateClientError(t *testing.T) {
	a := newTestApp(t, app.Config{
		Command: app.CmdDeactivate,
		Roles:   []string{"Contributor"},
	})
	client := &mockClient{
		activeErr: fmt.Errorf("network error"),
	}

	_, err := captureOutput(t, func(w io.Writer) error {
		return runDeactivate(context.Background(), a, client, "uid-1", w)
	})
	if err == nil {
		t.Fatal("want error, got nil")
	}
	if !strings.Contains(err.Error(), "get active assignments") {
		t.Errorf("error %q does not contain %q", err.Error(), "get active assignments")
	}
}

func TestRunStatus(t *testing.T) {
	activeAssignment := azure.ActiveAssignment{
		RoleName:     "Contributor",
		Scope:        "/subscriptions/sub-1",
		ScopeDisplay: "My Sub",
		EndDateTime:  "",
	}

	tests := []struct {
		name    string
		cfg     app.Config
		client  *mockClient
		wantOut string
	}{
		{
			name: "no active assignments",
			cfg:  app.Config{Command: app.CmdStatus},
			client: &mockClient{
				active: nil,
			},
			wantOut: "No active PIM",
		},
		{
			name: "json output",
			cfg: app.Config{
				Command: app.CmdStatus,
				Output:  app.OutputJSON,
			},
			client: &mockClient{
				active: []azure.ActiveAssignment{activeAssignment},
			},
			wantOut: "[",
		},
		{
			name: "table output contains ROLE header",
			cfg: app.Config{
				Command: app.CmdStatus,
				Output:  app.OutputTable,
			},
			client: &mockClient{
				active: []azure.ActiveAssignment{activeAssignment},
			},
			wantOut: "ROLE",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			a := newTestApp(t, tc.cfg)
			out, err := captureOutput(t, func(w io.Writer) error {
				return runStatus(context.Background(), a, tc.client, w)
			})
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if tc.wantOut != "" && !strings.Contains(out, tc.wantOut) {
				t.Errorf("output %q does not contain %q", out, tc.wantOut)
			}
		})
	}
}

func TestRunStatusJSONValid(t *testing.T) {
	a := newTestApp(t, app.Config{Command: app.CmdStatus, Output: app.OutputJSON})
	client := &mockClient{
		active: []azure.ActiveAssignment{
			{RoleName: "Owner", Scope: "/subscriptions/sub-1", ScopeDisplay: "Sub 1"},
		},
	}

	out, err := captureOutput(t, func(w io.Writer) error {
		return runStatus(context.Background(), a, client, w)
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	var result []azure.ActiveAssignment
	if err := json.Unmarshal([]byte(out), &result); err != nil {
		t.Errorf("output is not valid JSON array: %v\noutput: %s", err, out)
	}
	if len(result) != 1 {
		t.Errorf("want 1 element, got %d", len(result))
	}
}

func TestFilterAssignmentsBareGUID(t *testing.T) {
	const guid = "00000000-0000-0000-0000-000000000000"
	assignments := []azure.ActiveAssignment{
		{RoleName: "Owner", Scope: "/subscriptions/" + guid, ScopeDisplay: "My Sub"},
		{RoleName: "Owner", Scope: "/subscriptions/other-sub", ScopeDisplay: "Other Sub"},
	}

	out, err := filterAssignments(assignments, []string{"Owner"}, []string{guid})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(out) != 1 {
		t.Fatalf("want 1 assignment, got %d", len(out))
	}
	if out[0].Scope != "/subscriptions/"+guid {
		t.Errorf("assignment scope = %q; want /subscriptions/%s", out[0].Scope, guid)
	}
}

const (
	testSub     = "/subscriptions/00000000-0000-0000-0000-000000000000"
	testMGScope = "/providers/Microsoft.Management/managementGroups/my-mgmt-group"
)

func eligibleRole(name, scope, display string) azure.Role {
	return azure.Role{
		RoleName:              name,
		Scope:                 scope,
		ScopeDisplay:          display,
		RoleDefinitionID:      scope + "/providers/Microsoft.Authorization/roleDefinitions/" + name,
		EligibilityScheduleID: scope + "/sched/" + name,
	}
}

func TestRunActivateTargetsOnlyTheNamedScope(t *testing.T) {
	mgReader := eligibleRole("Reader", testMGScope, "My Mgmt Group")
	subReader := eligibleRole("Reader", testSub, "my-subscription")
	otherReader := eligibleRole("Reader", "/subscriptions/00000000-0000-0000-0000-000000000001", "my-other-subscription")

	tests := []struct {
		name     string
		eligible []azure.Role
		role     string
		scopes   []string
		want     []string
		wantErr  string
	}{
		{"substring of a management group display", []azure.Role{mgReader}, "Reader", []string{"mgmt"}, nil, "My Mgmt Group (" + testMGScope + ")"},
		{"substring of a subscription display", []azure.Role{subReader}, "Reader", []string{"subscr"}, nil, "my-subscription (" + testSub + ")"},
		{"no scope", []azure.Role{mgReader, subReader}, "Reader", nil, nil, "--scope"},
		{"blank scope", []azure.Role{subReader}, "Reader", []string{""}, nil, "--scope"},
		{"one bad scope blocks the good one", []azure.Role{subReader}, "Reader", []string{testSub, "nope"}, nil, "nope"},
		{"role substring over two rows of one role", []azure.Role{subReader, otherReader}, "Read", []string{testSub}, []string{testSub}, ""},
		{"resource group under a management group", []azure.Role{mgReader}, "Reader", []string{testSub + "/resourceGroups/my-rg"}, []string{azure.NormalizeScope(testSub + "/resourceGroups/my-rg")}, ""},
		{"exact management group ID", []azure.Role{mgReader}, "Reader", []string{"my-mgmt-group"}, []string{azure.NormalizeScope(testMGScope)}, ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			a := newTestApp(t, app.Config{
				Command: app.CmdActivate, Roles: []string{tc.role}, Scopes: tc.scopes, TimeStr: "1h", Justification: "test",
			})
			client := &mockClient{eligible: tc.eligible}
			err := runActivate(t.Context(), a, client, io.Discard)
			if !slices.Equal(client.activated, tc.want) {
				t.Errorf("activated %q, want %q", client.activated, tc.want)
			}
			if tc.wantErr == "" {
				if err != nil {
					t.Errorf("unexpected error: %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Errorf("error %v does not contain %q", err, tc.wantErr)
			}
		})
	}
}

func TestRunActivateLooksUpSubscriptionAcrossManagementGroups(t *testing.T) {
	const otherMG = "/providers/Microsoft.Management/managementGroups/my-other-mgmt-group"
	a := newTestApp(t, app.Config{
		Command: app.CmdActivate, Roles: []string{"Reader"}, Scopes: []string{testSub}, TimeStr: "1h", Justification: "test",
	})
	client := &mockClient{
		eligible: []azure.Role{eligibleRole("Reader", testMGScope, "A"), eligibleRole("Reader", otherMG, "B")},
		mgSubs: map[string][]azure.Subscription{
			"my-other-mgmt-group": {{ID: "00000000-0000-0000-0000-000000000000"}},
		},
	}
	if err := runActivate(t.Context(), a, client, io.Discard); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if want := []string{testSub}; !slices.Equal(client.activated, want) {
		t.Errorf("activated %q, want %q", client.activated, want)
	}
	recents := a.Store.RecentActivations()
	if len(recents) != 1 || recents[0].EligibilityScope != otherMG {
		t.Errorf("recents = %+v, want one entry with eligibility scope %s", recents, otherMG)
	}
}

func TestRunActivateTrustedFailureHintsAtManagementGroup(t *testing.T) {
	const hint = "subscription not confirmed under management group my-mgmt-group, check with pim search: "
	tests := []struct {
		name     string
		code     string
		message  string
		eligible string
		wantHint bool
	}{
		{"insufficient permissions", "InsufficientPermissions", "", testMGScope, true},
		{"authorization failed", "AuthorizationFailed", "", testMGScope, true},
		{"subscription not found", "SubscriptionNotFound", "", testMGScope, true},
		{"no valid eligibility", "RoleAssignmentRequestPolicyValidationFailed", `The following policy rules failed: ["EligibilityRule"]`, testMGScope, true},
		{"unrelated policy rule", "RoleAssignmentRequestPolicyValidationFailed", `The following policy rules failed: ["ExpirationRule"]`, testMGScope, false},
		{"direct eligibility", "InsufficientPermissions", "", testSub, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			apiErr := &azure.APIError{StatusCode: 400, Code: tc.code, Message: tc.message}
			a := newTestApp(t, app.Config{
				Command: app.CmdActivate, Roles: []string{"Reader"}, Scopes: []string{testSub}, TimeStr: "1h", Justification: "test",
			})
			client := &mockClient{eligible: []azure.Role{eligibleRole("Reader", tc.eligible, "A")}, activateErr: apiErr}
			err := runActivate(t.Context(), a, client, io.Discard)
			if !errors.Is(err, apiErr) {
				t.Fatalf("error %v does not wrap the API error", err)
			}
			want := apiErr.Error()
			if tc.wantHint {
				want = hint + want
			}
			if err.Error() != want {
				t.Errorf("error = %q, want %q", err, want)
			}
			if client.mgSubsCalls != 0 {
				t.Errorf("mgSubsCalls = %d, want 0 for a single management group", client.mgSubsCalls)
			}
		})
	}
}

func captureActivate(t *testing.T, a *app.App, client *mockClient) (stdout, stderr string, err error) {
	t.Helper()
	stderr, _ = captureOutput(t, func(w io.Writer) error {
		orig := os.Stderr
		os.Stderr = w.(*os.File)
		defer func() { os.Stderr = orig }()
		stdout, err = captureOutput(t, func(w io.Writer) error { return runActivate(t.Context(), a, client, w) })
		return nil
	})
	return stdout, stderr, err
}

func TestRunActivateChecksDefaultDurationFirst(t *testing.T) {
	a := newTestApp(t, app.Config{Command: app.CmdActivate, Roles: []string{"Reader"}, Scopes: []string{testSub}})
	a.Store.Config.Preferences.DefaultDuration = "15m"
	client := &mockClient{principalErr: errors.New("identity resolved"), eligibleErr: errors.New("roles loaded")}
	err := dispatch(t.Context(), a, client, io.Discard, io.Discard)
	const want = `default_duration in config.toml: parse "15m": duration out of range; use 30m to 24h`
	if err == nil || err.Error() != want {
		t.Errorf("error = %v, want %s", err, want)
	}
	if client.principalHits != 0 {
		t.Errorf("PrincipalID calls = %d, want 0", client.principalHits)
	}
}

func TestRunActivatePrintsTheEffectiveDuration(t *testing.T) {
	a := newTestApp(t, app.Config{
		Command: app.CmdActivate, Roles: []string{"Reader"}, Scopes: []string{testSub}, TimeStr: "45m", Justification: "test",
	})
	client := &mockClient{eligible: []azure.Role{eligibleRole("Reader", testSub, "A")}, outcome: azure.Outcome{Kind: azure.OutcomeActivated}}
	out, _, err := captureActivate(t, a, client)
	if want := "Activated: Reader @ " + testSub + " for 1h\n"; err != nil || out != want {
		t.Errorf("output = %q, %v, want %q", out, err, want)
	}
	if recents := a.Store.RecentActivations(); len(recents) != 1 || recents[0].Duration != "1h" {
		t.Errorf("recents = %+v, want one entry for 1h", recents)
	}
}

func TestRunActivateWidensOnlyWithAllowWiden(t *testing.T) {
	const rg = "/subscriptions/00000000-0000-0000-0000-000000000000/resourcegroups/my-rg"
	tests := []struct {
		name          string
		eligibility   string
		allowWiden    bool
		refuseRG      bool
		wantActivated []string
		wantRecorded  []string
		wantOut       string
		wantStderr    string
		wantErr       string
	}{
		{name: "refused", refuseRG: true, wantActivated: []string{rg}, wantStderr: "activate Reader@" + rg, wantErr: "rerun with --allow-widen"},
		{name: "refused, --allow-widen", allowWiden: true, refuseRG: true, wantActivated: []string{rg, testSub}, wantRecorded: []string{testSub},
			wantOut: "Activated: Reader @ " + testSub + " for 1h\n", wantStderr: "widened: requested " + rg + ", activated at " + testSub + "\n" + azure.RefreshHint + "\n"},
		{name: "accepted, --allow-widen", allowWiden: true, wantActivated: []string{rg}, wantRecorded: []string{rg},
			wantOut: "Activated: Reader @ " + rg + " for 1h\n", wantStderr: azure.RefreshHint + "\n"},
		{name: "management group eligibility, refused", eligibility: testMGScope, refuseRG: true, wantActivated: []string{rg},
			wantStderr: "activate Reader@" + rg + ": subscription not confirmed under management group my-mgmt-group", wantErr: "rerun with --allow-widen"},
		{name: "management group eligibility, refused, --allow-widen", eligibility: testMGScope, allowWiden: true, refuseRG: true,
			wantActivated: []string{rg, testSub}, wantRecorded: []string{testSub},
			wantOut: "Activated: Reader @ " + testSub + " for 1h\n", wantStderr: "widened: requested " + rg + ", activated at " + testSub + "\n" + azure.RefreshHint + "\n"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			a := newTestApp(t, app.Config{
				Command: app.CmdActivate, Roles: []string{"Reader"}, Scopes: []string{rg}, TimeStr: "1h", Justification: "test",
				Yes: true, AllowWiden: tc.allowWiden,
			})
			client := &mockClient{eligible: []azure.Role{eligibleRole("Reader", cmp.Or(tc.eligibility, testSub), "A")}, refuseRG: tc.refuseRG}

			out, stderr, err := captureActivate(t, a, client)

			if !slices.Equal(client.activated, tc.wantActivated) {
				t.Errorf("activated %q, want %q", client.activated, tc.wantActivated)
			}
			var recorded []string
			for _, r := range a.Store.RecentActivations() {
				recorded = append(recorded, r.Scope)
			}
			if !slices.Equal(recorded, tc.wantRecorded) {
				t.Errorf("recorded %q, want %q", recorded, tc.wantRecorded)
			}
			if out != tc.wantOut {
				t.Errorf("stdout = %q, want %q", out, tc.wantOut)
			}
			if !strings.HasPrefix(stderr, tc.wantStderr) {
				t.Errorf("stderr = %q, want %q", stderr, tc.wantStderr)
			}
			if tc.wantErr == "" {
				if err != nil {
					t.Errorf("unexpected error: %v", err)
				}
				return
			}
			if strings.Contains(stderr, azure.RefreshHint) {
				t.Errorf("stderr = %q, want no refresh hint after a refusal", stderr)
			}
			var widen *azure.WidenRequiredError
			if !errors.As(err, &widen) || !strings.Contains(err.Error(), tc.wantErr) {
				t.Errorf("error = %v, want a WidenRequiredError with %q", err, tc.wantErr)
			}
		})
	}
}

func TestRunActivateReportsTheOutcome(t *testing.T) {
	const rg = testSub + "/resourcegroups/my-rg"
	hint := azure.RefreshHint + "\n"
	at := ": Reader @ " + testSub
	tests := []struct {
		name       string
		scope      string
		outcome    azure.Outcome
		wantOut    string
		wantStderr string
		wantRecord bool
	}{
		{"activated", testSub, azure.Outcome{Kind: azure.OutcomeActivated}, "Activated" + at + " for 1h\n", hint, true},
		{"pending", testSub, azure.Outcome{Kind: azure.OutcomePending}, "Requested, not active yet" + at + " for 1h\n", hint, true},
		{"pending approval", testSub, azure.Outcome{Kind: azure.OutcomePendingApproval}, "Requested, awaiting approval" + at + " for 1h\n", "", false},
		{"already active", testSub, azure.Outcome{Kind: azure.OutcomeAlreadyActive}, "Already active, no change" + at + "; see pim status\n", "", false},
		{"already requested", testSub, azure.Outcome{Kind: azure.OutcomeAlreadyRequested}, "Already requested, no change" + at + "\n", "", false},
		{"unknown status", testSub, azure.Outcome{Status: "New"}, `Requested, unknown Azure status "New"` + at + " for 1h\n", "", false},
		{"widened, pending approval", rg, azure.Outcome{Kind: azure.OutcomePendingApproval}, "Requested, awaiting approval" + at + " for 1h\n",
			"widened: requested " + rg + ", requested, awaiting approval at " + testSub + "\n", false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			a := newTestApp(t, app.Config{
				Command: app.CmdActivate, Roles: []string{"Reader"}, Scopes: []string{tc.scope}, TimeStr: "1h", Justification: "test", AllowWiden: true,
			})
			client := &mockClient{eligible: []azure.Role{eligibleRole("Reader", testSub, "my-subscription")},
				refuseRG: true, outcome: tc.outcome}
			out, stderr, err := captureActivate(t, a, client)
			if err != nil {
				t.Errorf("unexpected error: %v", err)
			}
			if out != tc.wantOut {
				t.Errorf("stdout = %q, want %q", out, tc.wantOut)
			}
			if stderr != tc.wantStderr {
				t.Errorf("stderr = %q, want %q", stderr, tc.wantStderr)
			}
			if n := len(a.Store.RecentActivations()); (n == 1) != tc.wantRecord {
				t.Errorf("recorded %d activations, want a record = %v", n, tc.wantRecord)
			}
		})
	}
}
