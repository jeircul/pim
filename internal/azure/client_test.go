package azure

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/policy"
)

type staticCredential struct{}

func (staticCredential) GetToken(context.Context, policy.TokenRequestOptions) (azcore.AccessToken, error) {
	return azcore.AccessToken{Token: "token"}, nil
}

// newTestClient returns a Client whose every connection, whatever the URL host,
// lands on a TLS test server, so allowed ARM URLs reach it and refused ones
// would be counted if the guard let them through.
func newTestClient(t *testing.T, h http.Handler) *Client {
	t.Helper()
	return newTestClientWith(t, staticCredential{}, h)
}

func newTestClientWith(t *testing.T, cred azcore.TokenCredential, h http.Handler) *Client {
	t.Helper()
	srv := httptest.NewTLSServer(h)
	t.Cleanup(srv.Close)
	tr := srv.Client().Transport.(*http.Transport).Clone()
	addr := srv.Listener.Addr().String()
	tr.DialContext = func(ctx context.Context, network, _ string) (net.Conn, error) {
		var d net.Dialer
		return d.DialContext(ctx, network, addr)
	}
	tr.TLSClientConfig.ServerName = "example.com"
	return newClient(cred, tr)
}

func TestRedirectToForeignHostIsRefused(t *testing.T) {
	for _, target := range []string{
		"https://sub.management.azure.com/steal",
		"https://evil.example/steal",
	} {
		t.Run(target, func(t *testing.T) {
			var hits atomic.Int32
			c := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				hits.Add(1)
				http.Redirect(w, r, target, http.StatusFound)
			}))
			_, err := c.doRequest(t.Context(), http.MethodGet, armEndpoint+"/start", "token", nil)
			if err == nil || !strings.Contains(err.Error(), "refuse request") {
				t.Fatalf("doRequest err = %v; want refused redirect", err)
			}
			if n := hits.Load(); n != 1 {
				t.Fatalf("server saw %d requests; want 1", n)
			}
		})
	}
}

func TestRequestNamesTheVersionInTheUserAgent(t *testing.T) {
	t.Setenv("AZURE_TENANT_ID", "")
	c, err := NewClient("1.2.3")
	if err != nil {
		t.Fatal(err)
	}
	var got string
	c.httpClient = newHTTPClient(roundTripFunc(func(r *http.Request) (*http.Response, error) {
		got = r.Header.Get("User-Agent")
		return &http.Response{StatusCode: http.StatusOK, Body: http.NoBody}, nil
	}))
	if _, err := c.doRequest(t.Context(), http.MethodGet, armEndpoint+"/start", "token", nil); err != nil {
		t.Fatal(err)
	}
	if want := "pim/1.2.3"; got != want {
		t.Errorf("User-Agent = %q, want %q", got, want)
	}
}

func TestDoRequestResendsBodyOnRetry(t *testing.T) {
	var mu sync.Mutex
	var bodies []string

	c := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, err := io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("read request body: %v", err)
		}
		mu.Lock()
		bodies = append(bodies, string(b))
		n := len(bodies)
		mu.Unlock()

		if n == 1 {
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{}`))
	}))
	payload := []byte(`{"justification":"incident response"}`)

	resp, err := c.doRequest(context.Background(), http.MethodPut, armEndpoint+"/", "token", payload)
	if err != nil {
		t.Fatalf("doRequest: %v", err)
	}
	defer resp.Body.Close()

	mu.Lock()
	defer mu.Unlock()
	if len(bodies) != 2 {
		t.Fatalf("server saw %d requests, want 2", len(bodies))
	}
	for i, got := range bodies {
		if got != string(payload) {
			t.Errorf("attempt %d body = %q, want %q", i+1, got, payload)
		}
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func jsonResponse(status int, body string) *http.Response {
	return &http.Response{StatusCode: status, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body))}
}

func TestDoRequestRetriesOnlyGetOnServerAndTransportErrors(t *testing.T) {
	const dropped = 0
	tests := []struct {
		name      string
		method    string
		answers   []int
		wantTries int
		wantWait  time.Duration
		wantErr   string
	}{
		{"GET 503 then 200", http.MethodGet, []int{503, 200}, 2, time.Second, ""},
		{"GET 500, 502 then 200", http.MethodGet, []int{500, 502, 200}, 3, 3 * time.Second, ""},
		{"GET 504 three times", http.MethodGet, []int{504, 504, 504}, 3, 3 * time.Second, "HTTP 504"},
		{"GET dropped then 200", http.MethodGet, []int{dropped, 200}, 2, time.Second, ""},
		{"GET dropped three times", http.MethodGet, []int{dropped, dropped, dropped}, 3, 3 * time.Second, "connection reset"},
		{"GET 429 does not use up the tries", http.MethodGet, []int{429, 503, 503, 200}, 4, 4 * time.Second, ""},
		{"GET 501", http.MethodGet, []int{501}, 1, 0, "HTTP 501"},
		{"GET 403", http.MethodGet, []int{403}, 1, 0, "HTTP 403"},
		{"PUT 503", http.MethodPut, []int{503}, 1, 0, "HTTP 503"},
		{"PUT dropped", http.MethodPut, []int{dropped}, 1, 0, "connection reset"},
		{"PUT 429 then 200", http.MethodPut, []int{429, 200}, 2, time.Second, ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				tries := 0
				c := newClient(staticCredential{}, roundTripFunc(func(*http.Request) (*http.Response, error) {
					if tries == len(tc.answers) {
						t.Fatalf("more than %d tries", tries)
					}
					status := tc.answers[tries]
					tries++
					if status == dropped {
						return nil, errors.New("connection reset")
					}
					return jsonResponse(status, `{}`), nil
				}))
				start := time.Now()
				resp, err := c.doRequest(t.Context(), tc.method, armEndpoint+"/", "token", nil)
				if err == nil {
					resp.Body.Close()
				}
				if (err != nil) != (tc.wantErr != "") || err != nil && !strings.Contains(err.Error(), tc.wantErr) {
					t.Errorf("err = %v, want %q", err, tc.wantErr)
				}
				if tries != tc.wantTries {
					t.Errorf("tries = %d, want %d", tries, tc.wantTries)
				}
				if waited := time.Since(start); waited != tc.wantWait {
					t.Errorf("waited %v, want %v", waited, tc.wantWait)
				}
			})
		})
	}
}

func TestDoRequestFailsAtOnceWhenRetryAfterPassesTheDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		tries := 0
		c := newClient(staticCredential{}, roundTripFunc(func(*http.Request) (*http.Response, error) {
			tries++
			resp := jsonResponse(http.StatusServiceUnavailable, `{}`)
			resp.Header.Set("Retry-After", "60")
			return resp, nil
		}))
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		start := time.Now()
		_, err := c.doRequest(ctx, http.MethodGet, armEndpoint+"/", "token", nil)
		if err == nil || !strings.Contains(err.Error(), "HTTP 503") {
			t.Errorf("err = %v, want HTTP 503", err)
		}
		if tries != 1 {
			t.Errorf("tries = %d, want 1", tries)
		}
		if waited := time.Since(start); waited != 0 {
			t.Errorf("waited %v, want 0", waited)
		}
	})
}

func TestDoRequestNilBodySendsNothing(t *testing.T) {
	var mu sync.Mutex
	var lengths []int64

	c := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		lengths = append(lengths, r.ContentLength)
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{}`))
	}))
	resp, err := c.doRequest(context.Background(), http.MethodGet, armEndpoint+"/", "token", nil)
	if err != nil {
		t.Fatalf("doRequest: %v", err)
	}
	defer resp.Body.Close()

	mu.Lock()
	defer mu.Unlock()
	if len(lengths) != 1 || lengths[0] != 0 {
		t.Fatalf("content lengths = %v, want [0]", lengths)
	}
}

func TestCheckRequestURL(t *testing.T) {
	tests := []struct {
		name    string
		url     string
		wantErr string
	}{
		{"arm", armEndpoint + "/subscriptions/x/providers/Microsoft.Authorization/roleAssignmentSchedules?api-version=1", ""},
		{"graph", "https://graph.microsoft.com/v1.0/me", "graph.microsoft.com"},
		{"userinfo via scope", armEndpoint + "@evil.example/resourceGroups/x", "evil.example"},
		{"plain http", "http://management.azure.com/subscriptions/x", "not https"},
		{"other host", "https://evil.example/subscriptions/x", "evil.example"},
		{"lookalike host", "https://management.azure.com.evil.example/x", "management.azure.com.evil.example"},
		{"explicit port", "https://management.azure.com:8443/x", "management.azure.com:8443"},
		{"malicious nextLink", "https://evil.example/providers/Microsoft.Authorization/roleEligibilitySchedules?$skiptoken=x", "evil.example"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := checkRequestURL(tt.url)
			if tt.wantErr == "" {
				if err != nil {
					t.Fatalf("checkRequestURL(%q) = %v; want nil", tt.url, err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("checkRequestURL(%q) = %v; want error containing %q", tt.url, err, tt.wantErr)
			}
		})
	}
}

func TestPaginationRefusesForeignNextLink(t *testing.T) {
	for _, next := range []string{
		"https://evil.example/next",
		"https://management.azure.com@evil.example/next",
		"http://management.azure.com/next",
	} {
		t.Run(next, func(t *testing.T) {
			var hits atomic.Int32
			c := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				hits.Add(1)
				_, _ = io.WriteString(w, `{"value":[],"nextLink":"`+next+`"}`)
			}))
			_, err := c.GetActiveAssignments(t.Context())
			if err == nil || !strings.Contains(err.Error(), "refuse request") {
				t.Fatalf("GetActiveAssignments err = %v; want refused request", err)
			}
			if n := hits.Load(); n != 1 {
				t.Fatalf("server saw %d requests; want 1", n)
			}
		})
	}
}

func TestGetEligibleRolesListsInstancesAndKeepsTheScheduleID(t *testing.T) {
	const (
		sub      = "/subscriptions/00000000-0000-0000-0000-000000000000"
		provider = sub + "/providers/Microsoft.Authorization/"
		schedule = provider + "roleEligibilitySchedules/00000000-0000-0000-0000-000000000001"
	)
	var paths []string
	c := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.Path)
		_, _ = io.WriteString(w, `{"value":[{
			"id":"`+provider+`roleEligibilityScheduleInstances/00000000-0000-0000-0000-000000000002",
			"properties":{
				"scope":"`+sub+`",
				"roleDefinitionId":"my-role-definition",
				"roleEligibilityScheduleId":"`+schedule+`",
				"expandedProperties":{"scope":{"displayName":"my-subscription"},"roleDefinition":{"displayName":"Reader"}}}},{
			"id":"`+provider+`roleEligibilityScheduleInstances/00000000-0000-0000-0000-000000000003",
			"properties":{
				"scope":"`+sub+`",
				"roleDefinitionId":"my-role-definition",
				"expandedProperties":{"scope":{"displayName":"my-subscription"},"roleDefinition":{"displayName":"Owner"}}}}]}`)
	}))
	roles, err := c.GetEligibleRoles(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"/providers/Microsoft.Authorization/roleEligibilityScheduleInstances"}; !slices.Equal(paths, want) {
		t.Errorf("paths = %q, want %q", paths, want)
	}
	want := []Role{{
		Scope: sub, ScopeDisplay: "my-subscription", RoleName: "Reader",
		RoleDefinitionID: "my-role-definition", EligibilityScheduleID: schedule,
	}}
	if !slices.Equal(roles, want) {
		t.Errorf("roles = %+v, want %+v", roles, want)
	}
}

func TestGetActiveAssignmentsFillsEveryField(t *testing.T) {
	const (
		sub  = "/subscriptions/00000000-0000-0000-0000-000000000000"
		name = "00000000-0000-0000-0000-000000000001"
	)
	c := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"value":[{
			"name":"`+name+`",
			"properties":{
				"scope":"`+sub+`",
				"roleDefinitionId":"my-role-definition",
				"memberType":"Direct",
				"endDateTime":"2030-01-01T00:00:00Z",
				"expandedProperties":{"scope":{"displayName":"my-subscription"},"roleDefinition":{"displayName":"Reader"}}}}]}`)
	}))
	got, err := c.GetActiveAssignments(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	want := []ActiveAssignment{{
		Name: name, Scope: sub, ScopeDisplay: "my-subscription", RoleName: "Reader",
		RoleDefinitionID: "my-role-definition", EndDateTime: "2030-01-01T00:00:00Z", MemberType: "Direct",
	}}
	if !slices.Equal(got, want) {
		t.Errorf("assignments = %+v, want %+v", got, want)
	}
}

func TestActivateRoleRejectsCraftedScope(t *testing.T) {
	var hits atomic.Int32
	c := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
	}))
	_, err := c.ActivateRole(t.Context(), Role{Scope: "/subscriptions/x"}, "p", "j", 60, "@evil.example/resourceGroups/x")
	if err == nil || !strings.Contains(err.Error(), "invalid scope") {
		t.Fatalf("ActivateRole err = %v; want invalid scope", err)
	}
	if n := hits.Load(); n != 0 {
		t.Fatalf("server saw %d requests; want 0", n)
	}
}

func TestActivateRoleNeverWidensARefusedScope(t *testing.T) {
	const (
		sub = "/subscriptions/00000000-0000-0000-0000-000000000000"
		rg  = sub + "/resourcegroups/my-rg"
		vm  = rg + "/providers/Microsoft.Compute/virtualMachines/my-vm"
	)
	tests := []struct {
		name      string
		scope     string
		status    int
		code      string
		wantWiden bool
		elig      string
	}{
		{"resource group, 403 AuthorizationFailed", rg, 403, "AuthorizationFailed", true, ""},
		{"resource group, 400 InsufficientPermissions", rg, 400, "InsufficientPermissions", true, ""},
		{"resource, 403 AuthorizationFailed", vm, 403, "AuthorizationFailed", true, ""},
		{"resource group under an MG eligibility, 403 AuthorizationFailed", rg, 403, "AuthorizationFailed", true, "/providers/Microsoft.Management/managementGroups/my-mgmt-group"},
		{"resource group, 403 RequestDisallowedByPolicy", rg, 403, "RequestDisallowedByPolicy", false, ""},
		{"resource group, 404 ResourceGroupNotFound", rg, 404, "ResourceGroupNotFound", false, ""},
		{"resource under a resource group eligibility, 403 AuthorizationFailed", vm, 403, "AuthorizationFailed", false, rg},
		{"subscription, 403 AuthorizationFailed", sub, 403, "AuthorizationFailed", false, ""},
		{"subscription, 400 InsufficientPermissions", sub, 400, "InsufficientPermissions", false, ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var mu sync.Mutex
			var puts []string
			c := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				puts = append(puts, strings.Split(r.URL.Path, "/providers/Microsoft.Authorization/")[0])
				mu.Unlock()
				w.WriteHeader(tc.status)
				_, _ = io.WriteString(w, `{"error":{"code":"`+tc.code+`","message":"refused"}}`)
			}))
			elig := sub
			if tc.elig != "" {
				elig = tc.elig
			}
			_, err := c.ActivateRole(t.Context(), Role{Scope: elig}, "p", "j", 60, tc.scope)

			var widen *WidenRequiredError
			if got := errors.As(err, &widen); got != tc.wantWiden {
				t.Fatalf("err = %v; is a WidenRequiredError = %v, want %v", err, got, tc.wantWiden)
			}
			if tc.wantWiden && (widen.Requested != tc.scope || widen.Wider != sub) {
				t.Errorf("Requested, Wider = %q, %q; want %q, %q", widen.Requested, widen.Wider, tc.scope, sub)
			}
			var apiErr *APIError
			if !errors.As(err, &apiErr) || !strings.Contains(err.Error(), tc.code) {
				t.Errorf("err = %v; want the API error with code %s", err, tc.code)
			}
			if len(puts) != 1 || puts[0] != tc.scope {
				t.Errorf("PUT scopes = %q; want only %q", puts, tc.scope)
			}
		})
	}
}

func TestActivateRoleSendsOnlyOneSelfActivate(t *testing.T) {
	const sub = "/subscriptions/00000000-0000-0000-0000-000000000000"
	var mu sync.Mutex
	var requests []string
	c := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req ScheduleRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		mu.Lock()
		requests = append(requests, r.Method+" "+req.Properties.RequestType)
		mu.Unlock()
		_, _ = io.WriteString(w, `{"value":[{}],"properties":{"status":"Provisioned"}}`)
	}))
	if _, err := c.ActivateRole(t.Context(), Role{Scope: sub}, "p", "j", 60, sub); err != nil {
		t.Fatal(err)
	}
	if want := []string{"PUT SelfActivate"}; !slices.Equal(requests, want) {
		t.Errorf("requests = %q, want %q", requests, want)
	}
}

func TestActivateRoleOutcome(t *testing.T) {
	const sub = "/subscriptions/00000000-0000-0000-0000-000000000000"
	accepted := func(status string) string { return `{"properties":{"status":"` + status + `"}}` }
	refused := func(code string) string { return `{"error":{"code":"` + code + `","message":"m"}}` }
	tests := []struct {
		status  int
		body    string
		want    Outcome
		wantErr string
	}{
		{201, accepted("Provisioned"), Outcome{OutcomeActivated, "Provisioned"}, ""},
		{201, accepted("provisioned"), Outcome{OutcomeActivated, "provisioned"}, ""},
		{201, accepted("Accepted"), Outcome{OutcomePending, "Accepted"}, ""},
		{201, accepted("PendingEvaluation"), Outcome{OutcomePending, "PendingEvaluation"}, ""},
		{201, accepted("Granted"), Outcome{OutcomePending, "Granted"}, ""},
		{201, accepted("AdminApproved"), Outcome{OutcomePending, "AdminApproved"}, ""},
		{201, accepted("PendingProvisioning"), Outcome{OutcomePending, "PendingProvisioning"}, ""},
		{201, accepted("ProvisioningStarted"), Outcome{OutcomePending, "ProvisioningStarted"}, ""},
		{201, accepted("PendingExternalProvisioning"), Outcome{OutcomePending, "PendingExternalProvisioning"}, ""},
		{201, accepted("PendingScheduleCreation"), Outcome{OutcomePending, "PendingScheduleCreation"}, ""},
		{201, accepted("ScheduleCreated"), Outcome{OutcomePending, "ScheduleCreated"}, ""},
		{201, accepted("PendingApproval"), Outcome{OutcomePendingApproval, "PendingApproval"}, ""},
		{201, accepted("PendingApprovalProvisioning"), Outcome{OutcomePendingApproval, "PendingApprovalProvisioning"}, ""},
		{201, accepted("PendingAdminDecision"), Outcome{OutcomePendingApproval, "PendingAdminDecision"}, ""},
		{201, accepted("SomethingNew"), Outcome{OutcomeOther, "SomethingNew"}, ""},
		{201, "", Outcome{}, ""},
		{201, accepted("Denied"), Outcome{}, "Denied"},
		{201, accepted("AdminDenied"), Outcome{}, "AdminDenied"},
		{201, accepted("Failed"), Outcome{}, "Failed"},
		{201, accepted("FailedAsResourceIsLocked"), Outcome{}, "FailedAsResourceIsLocked"},
		{201, accepted("Canceled"), Outcome{}, "Canceled"},
		{201, accepted("TimedOut"), Outcome{}, "TimedOut"},
		{201, accepted("Invalid"), Outcome{}, "Invalid"},
		{201, accepted("PendingRevocation"), Outcome{}, "PendingRevocation"},
		{201, accepted("Revoked"), Outcome{}, "Revoked"},
		{400, refused("RoleAssignmentExists"), Outcome{Kind: OutcomeAlreadyActive}, ""},
		{400, refused("PendingRoleAssignmentRequest"), Outcome{Kind: OutcomeAlreadyRequested}, ""},
		{400, refused("BadRequest"), Outcome{}, "BadRequest"},
	}
	for _, tc := range tests {
		t.Run(tc.body, func(t *testing.T) {
			c := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tc.status)
				_, _ = io.WriteString(w, tc.body)
			}))
			got, err := c.ActivateRole(t.Context(), Role{Scope: sub}, "p", "j", 60, sub)
			if got != tc.want {
				t.Errorf("outcome = %+v, want %+v", got, tc.want)
			}
			if (err != nil) != (tc.wantErr != "") || err != nil && !strings.Contains(err.Error(), tc.wantErr) {
				t.Errorf("err = %v, want %q", err, tc.wantErr)
			}
		})
	}
}

// fakeJWT returns an unsigned token with the given JSON claims.
func fakeJWT(claims string) string {
	return "e30." + base64.RawURLEncoding.EncodeToString([]byte(claims)) + ".sig"
}

func TestPrincipalID(t *testing.T) {
	const oid = "00000000-0000-0000-0000-000000000000"
	tests := []struct {
		name    string
		token   string
		want    string
		wantErr string
	}{
		{"oid claim", fakeJWT(`{"aud":"arm","oid":"` + oid + `"}`), oid, ""},
		{"base64url characters", fakeJWT(`{"name":"~~~???>>>","oid":"` + oid + `"}`), oid, ""},
		{"no oid claim", fakeJWT(`{"sub":"my-secret-sub"}`), "", "no oid claim"},
		{"not a JWT", "my-secret-token", "", "not a JWT"},
		{"payload is not base64url", "e30.my-secret-!!.sig", "", "decode access token payload"},
		{"payload is not JSON", "e30." + base64.RawURLEncoding.EncodeToString([]byte("my-secret")) + ".sig", "", "parse access token claims"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var hits atomic.Int32
			c := newTestClientWith(t, &countingCredential{token: tc.token, ttl: time.Hour}, http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
				hits.Add(1)
			}))
			got, err := c.PrincipalID(t.Context())
			if got != tc.want {
				t.Errorf("PrincipalID = %q, want %q", got, tc.want)
			}
			if tc.wantErr == "" && err != nil {
				t.Errorf("PrincipalID err = %v, want nil", err)
			}
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("PrincipalID err = %v, want %q", err, tc.wantErr)
				}
				if strings.Contains(err.Error(), "my-secret") {
					t.Errorf("error %q contains token content", err)
				}
			}
			if n := hits.Load(); n != 0 {
				t.Errorf("server saw %d requests, want 0", n)
			}
		})
	}
}
