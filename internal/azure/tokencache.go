package azure

import (
	"context"
	"strings"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/policy"
)

// tokenRefreshMargin is how long before expiry a cached token is replaced, so
// that a token never expires while a request that carries it is in flight.
const tokenRefreshMargin = 2 * time.Minute

// cachingCredential keeps access tokens in memory, because the Azure CLI and
// PowerShell credentials start a process on every call. It never writes a token
// to disk. Concurrent callers wait for one fetch instead of starting their own.
type cachingCredential struct {
	inner  azcore.TokenCredential
	lock   chan struct{}
	tokens map[string]azcore.AccessToken
}

var _ azcore.TokenCredential = (*cachingCredential)(nil)

func newCachingCredential(inner azcore.TokenCredential) *cachingCredential {
	return &cachingCredential{
		inner:  inner,
		lock:   make(chan struct{}, 1),
		tokens: map[string]azcore.AccessToken{},
	}
}

// GetToken returns the cached token for the scopes and tenant in opts, or
// fetches one. A claims challenge always fetches, because it rejects the token
// that the cache holds.
func (c *cachingCredential) GetToken(ctx context.Context, opts policy.TokenRequestOptions) (azcore.AccessToken, error) {
	if opts.Claims != "" {
		return c.inner.GetToken(ctx, opts)
	}
	select {
	case c.lock <- struct{}{}:
	case <-ctx.Done():
		return azcore.AccessToken{}, ctx.Err()
	}
	defer func() { <-c.lock }()

	key := opts.TenantID + " " + strings.Join(opts.Scopes, " ")
	if tok, ok := c.tokens[key]; ok && time.Until(tok.ExpiresOn) > tokenRefreshMargin {
		return tok, nil
	}
	tok, err := c.inner.GetToken(ctx, opts)
	if err != nil {
		return azcore.AccessToken{}, err
	}
	c.tokens[key] = tok
	return tok, nil
}
