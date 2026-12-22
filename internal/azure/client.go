package azure

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/policy"
	"github.com/Azure/azure-sdk-for-go/sdk/azidentity"
)

const (
	apiVersion                       = "2020-10-01"
	eligibleChildResourcesAPIVersion = "2020-10-01"
	armHost                          = "management.azure.com"
	armEndpoint                      = "https://" + armHost
	armTokenScope                    = armEndpoint + "/.default"
	httpTimeout                      = 90 * time.Second
)

// Client handles Azure PIM operations.
type Client struct {
	cred       azcore.TokenCredential
	httpClient *http.Client
	userAgent  string
	mgSemOnce  sync.Once
	mgSem      chan struct{}
	mgMu       sync.Mutex
	mgNodes    map[string]*mgNode
}

// mgConcurrencyLimit caps the total number of concurrent ARM
// management-group requests a single Client issues, across both the
// per-node BFS in ListAllSubscriptionsUnderMG and any concurrent expansion
// of distinct MGs by callers (e.g. pim search). The semaphore is shared
// across all such calls so nested fan-out cannot multiply concurrency
// beyond this ceiling.
const mgConcurrencyLimit = 8

// managementGroupSemaphore returns the Client's shared management-group
// request semaphore, initializing it on first use.
func (c *Client) managementGroupSemaphore() chan struct{} {
	c.mgSemOnce.Do(func() {
		c.mgSem = make(chan struct{}, mgConcurrencyLimit)
	})
	return c.mgSem
}

type childResource struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Type       string `json:"type"`
	Properties struct {
		DisplayName string `json:"displayName"`
	} `json:"properties"`
}

// NewClient creates a PIM client using the best available delegated credential.
// Each request names version, the pim build, in its User-Agent header.
func NewClient(version string) (*Client, error) {
	tenantID := os.Getenv("AZURE_TENANT_ID")
	var chain []azcore.TokenCredential

	if c, err := azidentity.NewAzureCLICredential(&azidentity.AzureCLICredentialOptions{TenantID: tenantID}); err == nil {
		chain = append(chain, c)
	}
	if c, err := azidentity.NewAzurePowerShellCredential(&azidentity.AzurePowerShellCredentialOptions{TenantID: tenantID}); err == nil {
		chain = append(chain, c)
	}
	if allowDeviceLogin() {
		if c, err := azidentity.NewDeviceCodeCredential(&azidentity.DeviceCodeCredentialOptions{
			TenantID: tenantID,
			UserPrompt: func(_ context.Context, msg azidentity.DeviceCodeMessage) error {
				fmt.Fprintln(os.Stderr, msg.Message)
				return nil
			},
		}); err == nil {
			chain = append(chain, c)
		}
	}

	if len(chain) == 0 {
		return nil, ErrNoCredential
	}

	cred, err := azidentity.NewChainedTokenCredential(chain, nil)
	if err != nil {
		return nil, fmt.Errorf("create credential chain: %w", err)
	}

	c := newClient(cred, nil)
	c.userAgent = "pim/" + version
	return c, nil
}

func newClient(cred azcore.TokenCredential, rt http.RoundTripper) *Client {
	return &Client{
		cred:       newCachingCredential(cred),
		httpClient: newHTTPClient(rt),
		mgNodes:    map[string]*mgNode{},
		userAgent:  "pim/dev",
	}
}

// newHTTPClient checks every redirect hop against the host allowlist, because
// net/http keeps the Authorization header on a redirect to a subdomain.
func newHTTPClient(rt http.RoundTripper) *http.Client {
	return &http.Client{
		Transport: rt,
		Timeout:   httpTimeout,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 10 {
				return fmt.Errorf("stopped after %d redirects", len(via))
			}
			return checkRequestURL(req.URL.String())
		},
	}
}

// armToken returns an ARM token, from the in-memory cache while it is valid.
func (c *Client) armToken(ctx context.Context) (string, error) {
	tok, err := c.cred.GetToken(ctx, policy.TokenRequestOptions{Scopes: []string{armTokenScope}})
	if err != nil {
		return "", fmt.Errorf("acquire token for %s: %w", armTokenScope, err)
	}
	return tok.Token, nil
}

// PrincipalID returns the object ID of the signed-in account in the tenant of
// the ARM token. It sends no request.
func (c *Client) PrincipalID(ctx context.Context) (string, error) {
	tok, err := c.armToken(ctx)
	if err != nil {
		return "", err
	}
	return principalIDFromToken(tok)
}

// principalIDFromToken reads the oid claim without a signature check: the token
// is the caller's own, and ARM verifies it on every request. Errors never
// contain the token.
func principalIDFromToken(token string) (string, error) {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return "", fmt.Errorf("read access token: not a JWT")
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return "", fmt.Errorf("decode access token payload: %w", err)
	}
	var claims struct {
		OID string `json:"oid"`
	}
	if err := json.Unmarshal(payload, &claims); err != nil {
		return "", fmt.Errorf("parse access token claims: %w", err)
	}
	if claims.OID == "" {
		return "", fmt.Errorf("read access token: no oid claim")
	}
	return claims.OID, nil
}

const (
	maxThrottleRetries = 4
	maxGetTries        = 3
)

// doRequest executes an HTTP request and returns the response. It retries a
// throttled request of any method. It retries a server or transport error only
// for a GET, because a PUT that got no answer may have reached Azure.
// body is wrapped in a fresh reader on every attempt: a single io.Reader would
// be drained by the first send, so retries would resend an empty payload.
func (c *Client) doRequest(ctx context.Context, method, reqURL, token string, body []byte) (*http.Response, error) {
	if err := checkRequestURL(reqURL); err != nil {
		return nil, err
	}
	throttled, failed := 0, 0
	for {
		var payload io.Reader
		if body != nil {
			payload = bytes.NewReader(body)
		}
		req, err := http.NewRequestWithContext(ctx, method, reqURL, payload)
		if err != nil {
			return nil, fmt.Errorf("create request: %w", err)
		}
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("User-Agent", c.userAgent)

		resp, err := c.httpClient.Do(req)
		var wait time.Duration
		switch {
		case err != nil:
			err = fmt.Errorf("execute request: %w", err)
			failed++
			refusedRedirect := resp != nil
			if method != http.MethodGet || failed == maxGetTries || refusedRedirect || ctx.Err() != nil {
				return nil, err
			}
			wait = backoff(failed - 1)
		case resp.StatusCode == http.StatusTooManyRequests:
			err = errorFromResponse(resp)
			if throttled == maxThrottleRetries {
				return nil, err
			}
			wait = retryAfter(resp, throttled)
			throttled++
		case method == http.MethodGet && isTransientStatus(resp.StatusCode):
			err = errorFromResponse(resp)
			failed++
			if failed == maxGetTries {
				return nil, err
			}
			wait = retryAfter(resp, failed-1)
		case resp.StatusCode < 200 || resp.StatusCode >= 300:
			return nil, errorFromResponse(resp)
		default:
			return resp, nil
		}

		if deadline, ok := ctx.Deadline(); ok && time.Until(deadline) < wait {
			return nil, err
		}
		select {
		case <-ctx.Done():
			return nil, fmt.Errorf("wait to retry: %w; last error: %w", ctx.Err(), err)
		case <-time.After(wait):
		}
	}
}

func isTransientStatus(code int) bool {
	switch code {
	case http.StatusInternalServerError, http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
		return true
	default:
		return false
	}
}

// checkRequestURL refuses any URL that would carry the bearer token to a host
// other than ARM, such as a crafted scope or a hostile nextLink.
func checkRequestURL(reqURL string) error {
	u, err := url.Parse(reqURL)
	if err != nil {
		return fmt.Errorf("parse request url: %w", err)
	}
	if u.Scheme != "https" {
		return fmt.Errorf("refuse request to host %q: scheme %q is not https", u.Host, u.Scheme)
	}
	if u.User != nil {
		return fmt.Errorf("refuse request to host %q: url contains userinfo", u.Host)
	}
	if u.Host != armHost {
		return fmt.Errorf("refuse request to host %q: not an allowed Azure endpoint", u.Host)
	}
	return nil
}

// retryAfter returns the duration to wait before retrying a request that Azure
// answered. It reads the Retry-After header (seconds) and falls back to backoff.
func retryAfter(resp *http.Response, attempt int) time.Duration {
	if s := resp.Header.Get("Retry-After"); s != "" {
		if n, err := strconv.Atoi(s); err == nil && n > 0 {
			return time.Duration(n) * time.Second
		}
	}
	return backoff(attempt)
}

func backoff(attempt int) time.Duration {
	return time.Duration(1<<attempt) * time.Second
}

func allowDeviceLogin() bool {
	v := strings.ToLower(os.Getenv("PIM_ALLOW_DEVICE_LOGIN"))
	return v == "1" || v == "true" || v == "yes"
}
