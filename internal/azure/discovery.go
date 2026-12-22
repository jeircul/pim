package azure

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"
)

// ListManagementGroupChildren returns the direct eligible children of a management group.
// Children may be management groups or subscriptions.
func (c *Client) ListManagementGroupChildren(ctx context.Context, mgID string) ([]ManagementGroup, []Subscription, error) {
	mgID = strings.TrimSpace(mgID)
	if mgID == "" {
		return nil, nil, fmt.Errorf("management group id cannot be empty")
	}

	scope := fmt.Sprintf("/providers/Microsoft.Management/managementGroups/%s", url.PathEscape(mgID))
	resources, err := c.fetchEligibleChildResources(ctx, scope)
	if err != nil {
		return nil, nil, err
	}

	mgs, subs := classifyChildResources(resources)
	return mgs, subs, nil
}

func classifyChildResources(resources []childResource) ([]ManagementGroup, []Subscription) {
	var mgs []ManagementGroup
	var subs []Subscription
	for _, item := range resources {
		lower := strings.ToLower(item.Type)
		switch {
		case strings.Contains(lower, "resourcegroup"):
		case strings.Contains(lower, "managementgroup"):
			mgs = append(mgs, ManagementGroup{ID: item.Name, DisplayName: displayOr(item)})
		case strings.Contains(lower, "subscription"):
			subID := SubscriptionIDFromScope(item.ID)
			if subID != "" {
				subs = append(subs, Subscription{ID: subID, DisplayName: displayOr(item)})
			}
		}
	}
	return mgs, subs
}

// mgNodeTimeoutDefault bounds each management-group node lookup so one stalled
// node does not delay its siblings. Override with PIM_MG_NODE_TIMEOUT (e.g. "15s"
// for faster failure on small tenants). Nodes run concurrently under a shared
// semaphore, so this budget does not multiply linearly across the tree.
const mgNodeTimeoutDefault = 45 * time.Second

func mgNodeTimeout() time.Duration {
	if v := os.Getenv("PIM_MG_NODE_TIMEOUT"); v != "" {
		if d, err := time.ParseDuration(v); err == nil && d > 0 {
			return d
		}
	}
	return mgNodeTimeoutDefault
}

// mgNode holds the direct children of one management group. The other fields
// are set before done is closed.
type mgNode struct {
	done chan struct{}
	mgs  []ManagementGroup
	subs []Subscription
	err  error
	// aborted is true when the caller that sent the request gave up, so err says
	// nothing about the management group.
	aborted bool
}

// managementGroupNode returns the children of a management group and sends at
// most one request for each group while the Client lives. Callers that ask for
// the same group at the same time share that request. A failure is not kept, so
// a later call tries again.
func (c *Client) managementGroupNode(ctx context.Context, mgID string) *mgNode {
	key := strings.ToLower(mgID)
	for {
		c.mgMu.Lock()
		node, found := c.mgNodes[key]
		if !found {
			node = &mgNode{done: make(chan struct{})}
			c.mgNodes[key] = node
		}
		c.mgMu.Unlock()

		if !found {
			c.loadManagementGroupNode(ctx, mgID, node)
			return node
		}
		select {
		case <-node.done:
		case <-ctx.Done():
			return &mgNode{err: ctx.Err()}
		}
		if !node.aborted {
			return node
		}
	}
}

func (c *Client) loadManagementGroupNode(ctx context.Context, mgID string, node *mgNode) {
	defer close(node.done)
	node.mgs, node.subs, node.err = c.listChildrenBounded(ctx, mgID)
	if node.err == nil {
		return
	}
	node.aborted = ctx.Err() != nil
	c.mgMu.Lock()
	defer c.mgMu.Unlock()
	delete(c.mgNodes, strings.ToLower(mgID))
}

func (c *Client) listChildrenBounded(ctx context.Context, mgID string) ([]ManagementGroup, []Subscription, error) {
	sem := c.managementGroupSemaphore()
	select {
	case sem <- struct{}{}:
	case <-ctx.Done():
		return nil, nil, ctx.Err()
	}
	defer func() { <-sem }()

	nodeCtx, cancel := context.WithTimeout(ctx, mgNodeTimeout())
	defer cancel()
	return c.ListManagementGroupChildren(nodeCtx, mgID)
}

// ListAllSubscriptionsUnderMG returns all subscriptions reachable under a
// management group by recursively expanding child management groups. Each
// subscription is in the result once.
// Sibling nodes are expanded concurrently, drawing from the Client's shared
// management-group semaphore (mgConcurrencyLimit) so a stalled node does not
// delay its siblings, and so concurrent calls to ListAllSubscriptionsUnderMG
// from multiple goroutines (e.g. pim search expanding several MGs at once)
// never push total in-flight ARM requests past the shared ceiling. Calls share
// node results, so nested management groups are queried once.
// Inaccessible intermediate nodes are skipped; their paths are returned as
// warnings so callers can surface them without aborting.
// parents maps lowercased subscription ID to the MG that directly contained it
// during the BFS walk.
func (c *Client) ListAllSubscriptionsUnderMG(ctx context.Context, mgID string) (subs []Subscription, parents map[string]string, warnings []string, err error) {
	parents = map[string]string{}

	var (
		mu      sync.Mutex
		wg      sync.WaitGroup
		visited = map[string]struct{}{}
	)

	var enqueue func(id string, depth int)
	enqueue = func(id string, depth int) {
		key := strings.ToLower(id)
		if _, seen := visited[key]; seen {
			return
		}
		visited[key] = struct{}{}

		wg.Go(func() {
			node := c.managementGroupNode(ctx, id)

			mu.Lock()
			defer mu.Unlock()
			if node.err != nil {
				if depth == 0 {
					err = fmt.Errorf("list children of management group %s: %w", id, node.err)
					return
				}
				warnings = append(warnings, fmt.Sprintf("skip MG %s: %v", id, node.err))
				return
			}
			for _, s := range node.subs {
				k := strings.ToLower(s.ID)
				existing, exists := parents[k]
				if !exists {
					subs = append(subs, s)
				}
				if !exists || id < existing {
					parents[k] = id
				}
			}
			for _, child := range node.mgs {
				enqueue(child.ID, depth+1)
			}
		})
	}

	mu.Lock()
	enqueue(mgID, 0)
	mu.Unlock()

	wg.Wait()
	return subs, parents, warnings, err
}

func (c *Client) fetchEligibleChildResources(ctx context.Context, scope string) ([]childResource, error) {
	if err := validateScope(scope); err != nil {
		return nil, err
	}
	token, err := c.armToken(ctx)
	if err != nil {
		return nil, err
	}
	reqURL := fmt.Sprintf("%s%s/providers/Microsoft.Authorization/eligibleChildResources?api-version=%s&$getAllChildren=true",
		armEndpoint, scope, eligibleChildResourcesAPIVersion)

	var out []childResource
	for reqURL != "" {
		resp, err := c.doRequest(ctx, http.MethodGet, reqURL, token, nil)
		if err != nil {
			return nil, fmt.Errorf("eligible child resources for %s: %w", scope, err)
		}
		var result struct {
			Value    []childResource `json:"value"`
			NextLink string          `json:"nextLink"`
		}
		if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
			resp.Body.Close()
			return nil, fmt.Errorf("decode child resources: %w", err)
		}
		resp.Body.Close()
		out = append(out, result.Value...)
		reqURL = result.NextLink
	}
	return out, nil
}

// ListEligibleResourceGroups lists resource groups the caller is eligible to
// manage via PIM under the given subscription. Uses the PIM
// eligibleChildResources API so it works before any RBAC is granted.
func (c *Client) ListEligibleResourceGroups(ctx context.Context, subscriptionID string) ([]ResourceGroup, error) {
	if strings.TrimSpace(subscriptionID) == "" {
		return nil, fmt.Errorf("subscription id cannot be empty")
	}
	scope := "/subscriptions/" + subscriptionID
	resources, err := c.fetchEligibleChildResources(ctx, scope)
	if err != nil {
		return nil, err
	}
	out := make([]ResourceGroup, 0, len(resources))
	for _, item := range resources {
		if !strings.Contains(strings.ToLower(item.Type), "resourcegroup") {
			continue
		}
		_, name := ResourceGroupNameFromScope(item.ID)
		if name == "" {
			continue
		}
		out = append(out, ResourceGroup{SubscriptionID: subscriptionID, Name: name, ID: item.ID})
	}
	return out, nil
}

func displayOr(item childResource) string {
	if item.Properties.DisplayName != "" {
		return item.Properties.DisplayName
	}
	return item.Name
}
