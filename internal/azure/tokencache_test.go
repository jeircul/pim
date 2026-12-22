package azure

import (
	"context"
	"errors"
	"io"
	"net/http"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/policy"
)

// countingCredential stands in for the Azure CLI: each call is one process start.
type countingCredential struct {
	calls atomic.Int32
	token string
	ttl   time.Duration
	err   error
	block chan struct{}
}

func (c *countingCredential) GetToken(ctx context.Context, _ policy.TokenRequestOptions) (azcore.AccessToken, error) {
	c.calls.Add(1)
	if c.block != nil {
		select {
		case <-c.block:
		case <-ctx.Done():
			return azcore.AccessToken{}, ctx.Err()
		}
	}
	if c.err != nil {
		return azcore.AccessToken{}, c.err
	}
	return azcore.AccessToken{Token: c.token, ExpiresOn: time.Now().Add(c.ttl)}, nil
}

func TestTokenCacheReuse(t *testing.T) {
	arm := policy.TokenRequestOptions{Scopes: []string{"arm"}}
	tests := []struct {
		name   string
		ttl    time.Duration
		err    error
		first  policy.TokenRequestOptions
		second policy.TokenRequestOptions
		want   int32
	}{
		{name: "same scope", ttl: time.Hour, first: arm, second: arm, want: 1},
		{name: "outside the refresh margin", ttl: 3 * time.Minute, first: arm, second: arm, want: 1},
		{name: "inside the refresh margin", ttl: time.Minute, first: arm, second: arm, want: 2},
		{name: "expired", ttl: -time.Minute, first: arm, second: arm, want: 2},
		{name: "other scope", ttl: time.Hour, first: arm, second: policy.TokenRequestOptions{Scopes: []string{"other"}}, want: 2},
		{name: "other tenant", ttl: time.Hour, first: arm, second: policy.TokenRequestOptions{Scopes: []string{"arm"}, TenantID: "other"}, want: 2},
		{name: "error", err: errors.New("not logged in"), first: arm, second: arm, want: 2},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			inner := &countingCredential{token: "token", ttl: tc.ttl, err: tc.err}
			cred := newCachingCredential(inner)
			for _, opts := range []policy.TokenRequestOptions{tc.first, tc.second} {
				tok, err := cred.GetToken(t.Context(), opts)
				if !errors.Is(err, tc.err) {
					t.Fatalf("GetToken err = %v, want %v", err, tc.err)
				}
				if err == nil && tok.Token != "token" {
					t.Errorf("GetToken = %q, want the inner token", tok.Token)
				}
			}
			if n := inner.calls.Load(); n != tc.want {
				t.Errorf("inner credential calls = %d, want %d", n, tc.want)
			}
		})
	}
}

func TestTokenCacheConcurrentCallersShareOneFetch(t *testing.T) {
	inner := &countingCredential{token: "token", ttl: time.Hour}
	cred := newCachingCredential(inner)
	var wg sync.WaitGroup
	for range 10 {
		wg.Go(func() {
			if _, err := cred.GetToken(t.Context(), policy.TokenRequestOptions{Scopes: []string{"arm"}}); err != nil {
				t.Errorf("GetToken: %v", err)
			}
		})
	}
	wg.Wait()
	if n := inner.calls.Load(); n != 1 {
		t.Errorf("inner credential calls = %d, want 1", n)
	}
}

func TestTokenCacheWaiterStopsOnCancel(t *testing.T) {
	inner := &countingCredential{token: "token", ttl: time.Hour, block: make(chan struct{})}
	cred := newCachingCredential(inner)
	opts := policy.TokenRequestOptions{Scopes: []string{"arm"}}
	var wg sync.WaitGroup
	wg.Go(func() { _, _ = cred.GetToken(context.Background(), opts) })
	for inner.calls.Load() == 0 {
		time.Sleep(time.Millisecond)
	}

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := cred.GetToken(ctx, opts); !errors.Is(err, context.Canceled) {
		t.Errorf("waiting GetToken err = %v, want context.Canceled", err)
	}
	close(inner.block)
	wg.Wait()
}

func TestTokenCacheWaiterFetchesWhenTheLeaderIsCancelled(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		inner := &countingCredential{token: "token", ttl: time.Hour, block: make(chan struct{})}
		cred := newCachingCredential(inner)
		opts := policy.TokenRequestOptions{Scopes: []string{"arm"}}
		leaderCtx, cancelLeader := context.WithCancel(t.Context())
		var leaderErr, waiterErr error
		var waiterTok azcore.AccessToken
		go func() { _, leaderErr = cred.GetToken(leaderCtx, opts) }()
		synctest.Wait()
		go func() { waiterTok, waiterErr = cred.GetToken(t.Context(), opts) }()
		synctest.Wait()

		cancelLeader()
		synctest.Wait()
		close(inner.block)
		synctest.Wait()

		if !errors.Is(leaderErr, context.Canceled) {
			t.Errorf("leader err = %v, want context.Canceled", leaderErr)
		}
		if waiterErr != nil || waiterTok.Token != "token" {
			t.Errorf("waiter = %q, %v; want its own token", waiterTok.Token, waiterErr)
		}
		if n := inner.calls.Load(); n != 2 {
			t.Errorf("inner credential calls = %d, want 2", n)
		}
	})
}

func TestActivationRunFetchesOneToken(t *testing.T) {
	const sub = "/subscriptions/00000000-0000-0000-0000-000000000000"
	inner := &countingCredential{token: fakeJWT(`{"oid":"p"}`), ttl: time.Hour}
	c := newTestClientWith(t, inner, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"properties":{"status":"Provisioned"}}`)
	}))
	pid, err := c.PrincipalID(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.GetEligibleRoles(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err := c.ActivateRole(t.Context(), Role{Scope: sub}, pid, "j", 60, sub); err != nil {
		t.Fatal(err)
	}
	if n := inner.calls.Load(); n != 1 {
		t.Errorf("inner credential calls = %d, want 1", n)
	}
}
