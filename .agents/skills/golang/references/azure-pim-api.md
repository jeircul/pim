# Azure PIM REST API Reference

All requests use `https://management.azure.com` (ARM endpoint). API version for PIM
role-schedule endpoints: **`2020-10-01`**.

## Endpoints summary

| Purpose | Method | Path |
|---|---|---|
| Fetch eligible roles | GET | `/providers/Microsoft.Authorization/roleEligibilityScheduleInstances` |
| Fetch active assignments | GET | `/providers/Microsoft.Authorization/roleAssignmentScheduleInstances` |
| Activate / deactivate | PUT | `{scope}/providers/Microsoft.Authorization/roleAssignmentScheduleRequests/{uuid}` |
| List eligible child resources | GET | `{scope}/providers/Microsoft.Authorization/eligibleChildResources?$getAllChildren=true` |
| List RGs for subscription | GET | `/subscriptions/{subID}/resourceGroups` |

`doRequest` (`internal/azure/client.go`) retries a 429 of any method, at most 4 times. It sends a GET
at most 3 times on 500, 502, 503, 504 or a transport error. It never repeats a PUT after those errors,
because Azure may have accepted the request. It waits for `Retry-After`, else 1 s, 2 s, 4 s, ... When the wait would pass the context deadline, it returns the last error at once.

---

## 1. Fetch eligible roles

```
GET https://management.azure.com/providers/Microsoft.Authorization/roleEligibilityScheduleInstances
    ?api-version=2020-10-01
    &$filter=asTarget()
```

No `{scope}` prefix — this is a **tenant-wide** call. `asTarget()` filters to the
calling user's eligibilities only.

Use the instances, not `roleEligibilitySchedules`: an instance is active now, and the schedule list
also includes eligibilities that start in the future. A live check on 2026-12-22 found the same set
of schedule IDs in both lists, so a stored `schedule_id` still matches.

### Key response fields

```json
{
  "value": [{
    "id": "/providers/Microsoft.Management/managementGroups/{mgID}/providers/Microsoft.Authorization/roleEligibilityScheduleInstances/{guid}",
    "properties": {
      "roleEligibilityScheduleId": "/providers/Microsoft.Management/managementGroups/{mgID}/providers/Microsoft.Authorization/roleEligibilitySchedules/{guid}",
      "scope": "/providers/Microsoft.Management/managementGroups/{mgID}",
      "roleDefinitionId": "/providers/Microsoft.Management/managementGroups/{mgID}/providers/Microsoft.Authorization/roleDefinitions/{guid}",
      "expandedProperties": {
        "scope": { "displayName": "example-subscription" },
        "roleDefinition": { "displayName": "Reader" }
      }
    }
  }]
}
```

- `properties.roleEligibilityScheduleId` → stored as `Role.EligibilityScheduleID` — **full ARM resource path**, never strip. The `id` names the instance, not the schedule: never link it
- `properties.scope` → stored as `Role.Scope`
- `properties.roleDefinitionId` → stored as `Role.RoleDefinitionID` — full scope-prefixed path, pass verbatim

> **Stable sort:** `GetEligibleRoles` returns roles sorted by `(Scope, RoleName)`
> (`internal/azure/roles.go`). The TUI role list shows this order — do not
> remove it. `internal/resolve` does not depend on it.

---

## 2. Fetch active assignments

```
GET https://management.azure.com/providers/Microsoft.Authorization/roleAssignmentScheduleInstances
    ?api-version=2020-10-01
    &$filter=asTarget()
```

Tenant-wide, `asTarget()` filter. Filter client-side by `properties.principalId` to
get only the calling user's assignments.

---

## 3. No active check before activation

`ActivateRole` does not ask whether the role is active. It sends `SelfActivate`, and Azure answers
`RoleAssignmentExists` when the role is already active at the scope.

Do not bring back a GET on `{scope}/…/roleAssignmentSchedules`:

- Its `principalId eq` filter also returns schedules above and below the scope.
- It fails with 400, 403 or 500 when the caller has no read access at the scope yet.
- `SelfExtend` is an extension request for an assignment, not a new activation.

---

## 4. Activate / deactivate a role

```
PUT https://management.azure.com{scopePath}/providers/Microsoft.Authorization/roleAssignmentScheduleRequests/{new-uuid}
    ?api-version=2020-10-01
```

`{new-uuid}` is a fresh `uuid.New().String()` per request.

### Request body

```json
{
  "properties": {
    "principalId": "{aad-object-id}",
    "roleDefinitionId": "{role.RoleDefinitionID}",
    "requestType": "SelfActivate",
    "justification": "optional text",
    "linkedRoleEligibilityScheduleId": "{role.EligibilityScheduleID}",
    "scheduleInfo": {
      "startDateTime": "2024-01-01T00:00:00Z",
      "expiration": {
        "type": "AfterDuration",
        "duration": "PT1H"
      }
    }
  }
}
```

| Field | Value | Notes |
|---|---|---|
| `principalId` | `oid` claim of the ARM token (`PrincipalID`) | |
| `roleDefinitionId` | `role.RoleDefinitionID` verbatim | Scope-prefixed ARM path from eligibility response |
| `requestType` | `"SelfActivate"` / `"SelfDeactivate"` | |
| `linkedRoleEligibilityScheduleId` | `role.EligibilityScheduleID` verbatim | **Must be the full ARM path** — bare GUID does not work |
| `scheduleInfo` | Required for activate | Omit for deactivate |
| `expiration.type` | `"AfterDuration"` | |
| `expiration.duration` | ISO 8601 duration e.g. `"PT1H30M"` | |

### Response of an activation

HTTP 201 means that Azure accepted the request, not that the role is active. `ActivateRole` maps
`properties.status` to an `azure.Outcome` (`internal/azure/outcome.go`). The values come from the
[Status enum](https://learn.microsoft.com/en-us/rest/api/authorization/role-assignment-schedule-requests/create?view=rest-authorization-2020-10-01#status).

| Azure answer | Result |
|---|---|
| `Provisioned` | `OutcomeActivated` |
| `Accepted`, `PendingEvaluation`, `Granted`, `AdminApproved`, `PendingProvisioning`, `ProvisioningStarted`, `PendingExternalProvisioning`, `PendingScheduleCreation`, `ScheduleCreated` | `OutcomePending` |
| `PendingApproval`, `PendingApprovalProvisioning`, `PendingAdminDecision` | `OutcomePendingApproval` |
| `Denied`, `AdminDenied`, `Failed`, `FailedAsResourceIsLocked`, `Canceled`, `TimedOut`, `Invalid`, `PendingRevocation`, `Revoked` | error |
| any other status, or none | `OutcomeOther`, which shows the status |
| error code `RoleAssignmentExists` | `OutcomeAlreadyActive` |
| error code `PendingRoleAssignmentRequest` | `OutcomeAlreadyRequested` |

Learn lists the values without a description, so the grouping follows their names.

### Deactivate body (no scheduleInfo, no linkedRoleEligibilityScheduleId)

```json
{
  "properties": {
    "principalId": "{aad-object-id}",
    "roleDefinitionId": "{assignment.RoleDefinitionID}",
    "requestType": "SelfDeactivate"
  }
}
```

---

## 5. Scoped-down activation (JEA pattern)

A user with eligibility at a **management group** can activate at a narrower child scope
(subscription or resource group). The Azure portal calls this "Just-Enough-Access".

**How it works:**

- Use the child scope (`/subscriptions/{id}` or `/subscriptions/{id}/resourceGroups/{rg}`)
  as `{scopePath}` in the PUT URL.
- Keep `linkedRoleEligibilityScheduleId` = `role.EligibilityScheduleID` — the full ARM path
  of the **parent (MG-level)** eligibility schedule. Azure resolves the parent eligibility
  automatically from this ID, regardless of the URL scope.
- Keep `roleDefinitionId` = `role.RoleDefinitionID` verbatim from the eligibility response.

**Critical rule:** `linkedRoleEligibilityScheduleId` must always be the **full ARM resource
path** from `properties.roleEligibilityScheduleId`. Stripping it to a bare GUID causes
HTTP 400 or HTTP 403 at the child scope.

> **Canonical key:** `linkedRoleEligibilityScheduleId` (`Role.EligibilityScheduleID`) is
> the globally-unique identifier for an eligibility. When it is known (stored in
> `Favorite.ScheduleID` or `RecentActivation.ScheduleID`), select the role by exact ID
> match and skip all name/scope heuristics. `pim search --output toml` always emits it.

### Why not re-query eligibility at the child scope?

`roleEligibilityScheduleInstances?$filter=asTarget()` at an RG or subscription scope returns
**only eligibilities defined directly at that scope** — inherited MG-level eligibilities are
not returned. Always use the tenant-wide `roleEligibilityScheduleInstances?$filter=asTarget()` call
and pass the resulting `roleEligibilityScheduleId` through unchanged.

> **Limitation**: Azure refuses activation at an RG when the user lacks
> `resourceGroups/read` there. In one live test, an active `Reader` on the subscription was enough. The client
> returns `*WidenRequiredError` and never changes the scope. See section 8.

---

## 6. Eligible child resources

Used to enumerate scopes the user can narrow activation to.

```
GET https://management.azure.com{mgScope}/providers/Microsoft.Authorization/eligibleChildResources
    ?api-version=2020-10-01
    &$getAllChildren=true
```

The API returns only the direct children of a management group, so it may return no subscriptions
even when some exist at lower levels. `$getAllChildren=true` is undocumented, and it did not change
the response at a management group (live test, 2026-12-22). Its effect at a subscription is not
tested. To list all subscriptions, walk the child management groups: see `mg-search.md`.

Handles pagination via `nextLink`. Confirmed live payload shape is flat items with
`id`, `name`, `type`, and sometimes `properties.displayName` (often empty). Match
`type` by case-insensitive substring, not suffix, because Azure returns bare singular
strings such as `"managementgroup"`, `"subscription"`, and `"resourcegroup"`:
- `type` contains `"subscription"` → subscription child scope
- `type` contains `"resourcegroup"` → resource group child scope
- `type` contains `"managementgroup"` → child management group

Do not use ARM path segment counts to infer direct vs nested children. Management group
IDs are flat (`/providers/Microsoft.Management/managementGroups/{id}`) regardless of
hierarchy depth, and subscription IDs are flat (`/subscriptions/{id}`) regardless of
which management group contains them.

**Child management groups must be treated as expandable nodes**, not discarded. A top-level MG
(e.g. `example-mg`) may return only child MGs with no subscriptions at the first level. Each child MG
is both selectable (the user can activate at the MG scope itself) and expandable (the user can
drill into it to find its own children, which may be further MGs or subscriptions).

`ListManagementGroupChildren` returns `([]ManagementGroup, []Subscription, error)`.
`ListAllSubscriptionsUnderMG` walks the tree and returns the subscriptions (headless only).

An **empty response is valid** — it means the caller has no PIM-eligible child scopes under
that MG, not that the API failed.

**Do not fall back to the legacy `managementGroups/{id}/subscriptions` endpoint.** That
endpoint requires `Microsoft.Management/managementGroups/subscriptions/read`, which
PIM-eligible users typically do not have. The portal never uses it; `eligibleChildResources`
is the correct path.

```json
{
  "value": [
    { "id": "/providers/Microsoft.Management/managementGroups/example-child-mg", "name": "example-child-mg", "type": "managementgroup", "properties": { "displayName": "" } },
    { "id": "/subscriptions/{subID}", "name": "{subID}", "type": "subscription", "properties": { "displayName": "" } },
    { "id": "/subscriptions/{subID}/resourceGroups/{rgName}", "name": "{rgName}", "type": "resourcegroup", "properties": { "displayName": "" } }
  ],
  "nextLink": "..."
}
```

---

## 7. Constants (internal/azure/client.go)

```go
apiVersion                        = "2020-10-01"   // all PIM role-schedule endpoints
eligibleChildResourcesAPIVersion  = "2020-10-01"   // eligibleChildResources
resourceGroupsAPIVersion          = "2021-04-01"   // ARM resourceGroups list
armEndpoint                       = "https://management.azure.com"
```

---

## 8. RG-scope activation limitation and `WidenRequiredError`

Azure checks access at the target RG scope **before** it processes a PIM
`roleAssignmentScheduleRequests` PUT. Without read access there, the PUT fails. With read access
from another active assignment, the PUT works and grants the role at the RG only. The link to read
access is an inference from the two live tests on a subscription eligibility below.

### Observed responses

| Eligibility | Request | Response |
|---|---|---|
| Management group | PUT `{rgScope}/…/roleAssignmentScheduleRequests/{uuid}` | **HTTP 403 `AuthorizationFailed`** for action `Microsoft.Resources/subscriptions/resourceGroups/read` |
| Subscription | PUT `{rgScope}/…/roleAssignmentScheduleRequests/{uuid}` | **HTTP 400 `InsufficientPermissions`**: "The requestor ... does not have permissions for this request" (live test, 2026-12-22) |
| Subscription | the same PUT, while `Reader` is active on the subscription | **Accepted**: the role is active at the RG, and not at the subscription (live test, 2026-12-22) |
| Subscription | the same PUT, RG does not exist | **HTTP 404 `ResourceGroupNotFound`** (control for the live test) |
| Any | PUT any scope | **HTTP 400 `PendingRoleAssignmentRequest`**: a request is already open; `OutcomeAlreadyRequested` |

### Behaviour of `ActivateRole`

On `AuthorizationFailed` or `InsufficientPermissions` at an RG or a resource in one, for a
subscription or MG eligibility, `ActivateRole` returns `*WidenRequiredError{Requested, Wider, Err}`.
Another error code (for example a 403 `RequestDisallowedByPolicy`) or an RG or resource
eligibility returns a plain error. It sends one PUT and never changes the scope. `Wider` is the
subscription that holds `Requested`.

The same request body, with the same `linkedRoleEligibilityScheduleId`, works at `Wider`, because
the eligibility covers the subscription. That
grants the role on the whole subscription, so only the user may choose it:

- headless: `--allow-widen` calls `ActivateRole` again at `Wider`;
- TUI: the confirm step asks y/N, and only `y` calls `ActivateRole` again at `Wider`. `--yes` does
  not answer it.

### What was tried and did NOT work

| Approach | Result |
|---|---|
| Bare GUID for `linkedRoleEligibilityScheduleId` | HTTP 400 |
| Re-query `roleEligibilityScheduleInstances` at child scope | Returns empty — inherited MG eligibilities not visible |
| Keep full ARM path for `linkedRoleEligibilityScheduleId` (correct) but PUT at RG scope with no read access there | HTTP 403 (Azure pre-check, not a request body issue) |

---

## 9. Large-tenant timeout & interactive-path rule

`ListAllSubscriptionsUnderMG` walks the MG tree with one `eligibleChildResources` request per node.
Each node gets `mgNodeTimeoutDefault = 45 s` (`internal/azure/discovery.go`).
On enterprise tenants with deep hierarchies, individual nodes can time out.

**Hard rule: MG expansion is a headless/background-only operation.**

| Path | Allowed? |
|---|---|
| `pim search` (headless) | ✓ — user expects latency; warnings go to stderr |
| TUI render / dashboard | ✗ — stalls UI thread |
| Favorite 1–9 shortcut | ✗ — stalls for up to 45s per tree level |
| `--headless` activation | ✓ — only when several MG eligibilities grant the role; blocks shell |

The safe interactive contract: favorites carry pre-resolved `scope` + `schedule_id`.
No MG expansion is needed at activation time when these fields are set.

Override the per-node timeout with `PIM_MG_NODE_TIMEOUT` (e.g. `PIM_MG_NODE_TIMEOUT=15s`).
