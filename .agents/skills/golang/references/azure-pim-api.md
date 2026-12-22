# Azure PIM REST API reference

Endpoint: `https://management.azure.com`. API version of every call: `2020-10-01` (`internal/azure/client.go`).

| Purpose | Method | Path |
|---|---|---|
| Eligible roles | GET | `/providers/Microsoft.Authorization/roleEligibilityScheduleInstances?$filter=asTarget()` |
| Active assignments | GET | `/providers/Microsoft.Authorization/roleAssignmentScheduleInstances?$filter=asTarget()` |
| Activate, deactivate | PUT | `{scope}/providers/Microsoft.Authorization/roleAssignmentScheduleRequests/{new uuid}` |
| Child scopes | GET | `{scope}/providers/Microsoft.Authorization/eligibleChildResources?$getAllChildren=true` |

Every GET follows `nextLink`.

## Retries

`doRequest` decides by method and answer:

| Answer | GET | PUT |
|---|---|---|
| 429 | up to 4 retries | up to 4 retries |
| 500, 502, 503, 504, transport error | 3 tries in total | no retry: Azure may have accepted it |
| other error status | no retry | no retry |

It waits for `Retry-After`, else 1 s, 2 s, 4 s, and so on. When the wait would pass the context deadline, it returns the error at once.

## Eligible roles

The call has no scope prefix, so it covers the tenant. `asTarget()` limits it to the caller.

```json
{
  "id": "{scope}/providers/Microsoft.Authorization/roleEligibilityScheduleInstances/{guid}",
  "properties": {
    "roleEligibilityScheduleId": "{scope}/providers/Microsoft.Authorization/roleEligibilitySchedules/{guid}",
    "scope": "/providers/Microsoft.Management/managementGroups/{mgID}",
    "roleDefinitionId": "{scope}/providers/Microsoft.Authorization/roleDefinitions/{guid}",
    "expandedProperties": {
      "scope": { "displayName": "my-mgmt-group" },
      "roleDefinition": { "displayName": "Reader" }
    }
  }
}
```

| Property | Field | Use |
|---|---|---|
| `roleEligibilityScheduleId` | `Role.EligibilityScheduleID` | send it unchanged; a bare GUID gives HTTP 400 or 403 |
| `scope` | `Role.Scope` | where the eligibility is, not the target |
| `roleDefinitionId` | `Role.RoleDefinitionID` | send it unchanged, with its scope prefix |

- `id` names the instance, not the schedule. Never link it.
- `roleEligibilitySchedules` also returns eligibilities that start in the future. Do not use it.
- The same call at a subscription or resource group returns only eligibilities at that exact scope. It leaves out inherited ones.

## Active assignments

Same shape, with `memberType`, `startDateTime` and `endDateTime`. The top-level `name` is the GUID of the instance, and status JSON prints it as `Name`. No `endDateTime` means a permanent assignment. pim does not deactivate a permanent assignment, or one with `memberType` `Inherited`.

## Activate

```json
{
  "properties": {
    "principalId": "{oid claim of the ARM token}",
    "roleDefinitionId": "{Role.RoleDefinitionID}",
    "requestType": "SelfActivate",
    "justification": "text",
    "linkedRoleEligibilityScheduleId": "{Role.EligibilityScheduleID}",
    "scheduleInfo": {
      "startDateTime": "2026-01-01T00:00:00Z",
      "expiration": { "type": "AfterDuration", "duration": "PT1H30M" }
    }
  }
}
```

The scope in the URL is the target. It can be below the eligibility: Azure finds the eligibility through `linkedRoleEligibilityScheduleId`. A resource group under a management group eligibility works (live test, 2026-12-22).

`principalId` is always the `oid` claim of the token, never the `principalId` of the eligibility. For an eligibility through a group, `principalId` in the eligibility is the group ID. A PUT that sends it gets 400 `InsufficientPermissions` (live test, 2026-12-22).

Deactivation sends only `principalId`, `roleDefinitionId` and `requestType` `SelfDeactivate`, at the scope of the assignment.

### No read before the request

Azure answers `RoleAssignmentExists` when the role is already active. Do not add a GET on `{scope}/.../roleAssignmentSchedules` to check it first:

- Its `principalId eq` filter also returns schedules above and below the scope.
- It fails with 400, 403 or 500 when the caller has no read access at the scope yet.

`SelfExtend` extends an assignment. It is not a new activation.

### Result

HTTP 201 means that Azure accepted the request, not that the role is active. `outcomeFromStatus` maps `properties.status`:

| Azure answer | Result |
|---|---|
| `Provisioned` | `OutcomeActivated` |
| `Accepted`, `PendingEvaluation`, `Granted`, `AdminApproved`, `PendingProvisioning`, `ProvisioningStarted`, `PendingExternalProvisioning`, `PendingScheduleCreation`, `ScheduleCreated` | `OutcomePending` |
| `PendingApproval`, `PendingApprovalProvisioning`, `PendingAdminDecision` | `OutcomePendingApproval` |
| `Denied`, `AdminDenied`, `Failed`, `FailedAsResourceIsLocked`, `Canceled`, `TimedOut`, `Invalid`, `PendingRevocation`, `Revoked` | error |
| any other status, or none | `OutcomeOther`, which shows the status |
| error code `RoleAssignmentExists` | `OutcomeAlreadyActive` |
| error code `PendingRoleAssignmentRequest` | `OutcomeAlreadyRequested` |

The values come from the [Status enum](https://learn.microsoft.com/en-us/rest/api/authorization/role-assignment-schedule-requests/create?view=rest-authorization-2020-10-01#status). Microsoft Learn does not describe them, so the groups follow their names.

## Refused resource group activation

Azure can refuse a PUT at a resource group. Observed answers:

| Eligibility | Condition | Answer |
|---|---|---|
| Management group | no role active in the subscription, `principalId` is the token `oid` | accepted: active at the resource group only (live test, 2026-12-22) |
| Management group | no read access at the resource group | 403 `AuthorizationFailed` for `Microsoft.Resources/subscriptions/resourceGroups/read` (test, 2026-03; link form and `principalId` unknown) |
| Subscription | no read access at the resource group | 400 `InsufficientPermissions` (live test, 2026-12-22; it probably sent the group ID as `principalId`, which is an inference) |
| Subscription | `Reader` is active on the subscription | accepted: active at the resource group only (live test, 2026-12-22) |
| Subscription | the resource group does not exist | 404 `ResourceGroupNotFound` |

No test proves that missing read access causes a refusal. A live test with a subscription eligibility, the token `oid` and no read access is still open.

`ActivateRole` returns `*WidenRequiredError{Requested, Wider, Err}` when all of these are true:

- The code is `AuthorizationFailed` or `InsufficientPermissions`.
- The target is a resource group or a resource in one.
- The eligibility is at a subscription or a management group.

`Wider` is the subscription that holds `Requested`. The same body works there, but it grants the role on the whole subscription, so only the user may choose it. The caller then calls `ActivateRole` again with `Wider`. Any other refusal is a plain error, for example 403 `RequestDisallowedByPolicy`.

## Child scopes

```json
{
  "value": [
    { "id": "/providers/Microsoft.Management/managementGroups/{mgID}", "name": "{mgID}", "type": "managementgroup", "properties": { "displayName": "" } },
    { "id": "/subscriptions/{subID}", "name": "{subID}", "type": "subscription", "properties": { "displayName": "" } },
    { "id": "/subscriptions/{subID}/resourceGroups/{rg}", "name": "{rg}", "type": "resourcegroup", "properties": { "displayName": "" } }
  ],
  "nextLink": "..."
}
```

- Match `type` by substring, without regard to case. Azure returns short names such as `subscription`, not the full resource type.
- `displayName` is often empty. pim then shows `name`.
- The result holds direct children only. Show a child management group as a node that the user can select and expand: its subscriptions can be one or more levels lower.
- `$getAllChildren=true` is undocumented. It had no effect at a management group (see `mg-search.md`), and its effect at a subscription is not tested.
- An empty result is valid: the caller has no eligible child scope there.
- Do not use `managementGroups/{id}/subscriptions`. It needs `Microsoft.Management/managementGroups/subscriptions/read`, which an eligible user usually does not have.
