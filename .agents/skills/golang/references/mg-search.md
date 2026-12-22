# Management group expansion and pim search

Read this before you change `internal/headless/search.go` or `internal/azure/discovery.go`.

## Expansion

`eligibleChildResources` returns only the direct children of a management group. Live test on 2026-12-22, at a group whose subscriptions are all below child groups:

| Request | Result |
|---|---|
| plain | the child groups, no subscriptions, no `nextLink`, about 1.3 s |
| `$getAllChildren=true` | the same body as the plain request |
| `$filter=resourceType eq 'subscription'` | 0 items |

No single request lists the subtree, so `ListAllSubscriptionsUnderMG` walks it with one request per group:

- At most 8 requests run at the same time per `Client` (`mgConcurrencyLimit`), over all walks.
- Each request has a 45 s limit (`mgNodeTimeoutDefault`, override with `PIM_MG_NODE_TIMEOUT`), within the parent deadline.
- `managementGroupNode` keeps each result in memory. Walks that meet the same group share one request. A failure is not kept, so a later walk tries again.
- The TUI tree calls `ListManagementGroupChildren`, which does not use this memory.

It returns `(subs, parents, warnings, err)`:

- `subs` holds each subscription once.
- `parents` maps the lowercase subscription ID to its **physical parent group**. With several parents, the smallest ID wins, so the output is stable.
- `warnings` names each child group that it could not read. A failure at the root group is `err`.

| Caller | Allowed |
|---|---|
| `pim search` | yes |
| `pim activate --headless` | yes; only when several management group eligibilities could cover the subscription |
| TUI render, dashboard key, favorite activation | no: a slow group blocks for up to 45 s |

## Pipeline

```
GetEligibleRoles
  buildSearchHits     mgIDsToExpand, parallel expansion, merge in role order
  filterSearchHits    query: subscription GUID or display name
  filterHitsByMG      --mg
  jsonOut | tomlFromHits | table
```

- `buildSearchHits` returns `([]SearchHit, map[string]map[string]azure.Role, error)`. A group that fails gives a warning, not an error.
- Eligibilities at a resource group are not in the result.

### SearchHit

| Field | Content |
|---|---|
| `ManagementGroup` | physical parent group ID. Empty for a direct role when no walk met the subscription; the table then shows `(direct)` |
| `EligibilityScope` | scope of the first role that reached the subscription; other roles can have another scope |
| `EligibleRoles` | sorted role names |
| `eligibilityMGs` | ID and display name of every management group eligibility; only for `--mg` |

### subRoleMap

`subRoleMap[strings.ToLower(subscriptionID)][strings.ToLower(roleName)]` is the `azure.Role` that granted the role. The `add` closure records it during the merge.

- The first role wins. `GetEligibleRoles` sorts by scope, so a management group eligibility comes before one at the subscription.
- It is the only way to get the granting role. `SearchHit` cannot give it: the physical parent and the eligibility group differ when the eligibility is at an ancestor.

## --mg

`filterHitsByMG` compares the filter with every eligibility group (ID and display name) and with the physical parent (ID). An exact match on any hit wins over substring matches.

`mgIDsToExpand` runs before the expansion:

- The filter is exactly the ID or display name of an eligible group: pim expands only that group. Roles from other management group eligibilities are then not in the result.
- Any other filter: pim expands every eligible group, because only the walk finds a child group.

## --output toml

`tomlFromHits` writes one `[[favorites]]` block for each subscription and role.

| Field | Value |
|---|---|
| `label` | `<role> @ <subscription>` |
| `role`, `scope` | role name, `/subscriptions/<guid>` |
| `eligibility_scope` | `role.Scope`, only for a management group eligibility |
| `schedule_id` | `role.EligibilityScheduleID` |
| `duration`, `justification`, `key` | placeholders `"1h"`, `""`, `0` for the user to set |

A role that is not in `subRoleMap` gives no block. Never guess one.

## Add an output format

1. Add the constant in `internal/app/config.go`, and accept it in `Parse`.
2. Update `helpText`, the README and the completion scripts.
3. Add a branch in `runSearchWithErr` before the table. Use `hits` and `subRoleMap`; do not expand again.
4. Add a test in `search_test.go` with a `searchMock` that has `mgSubs`.
