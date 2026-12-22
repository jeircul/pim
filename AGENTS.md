# pim — Azure PIM TUI Manager

Terminal-based Azure Privileged Identity Management role activation. Bubble Tea v2 TUI is the primary interface; `--headless` for CI/scripting.

## Stack

- Go 1.27.5
- TUI: Bubble Tea v2, Lip Gloss v2, Bubbles v2
- Azure: `azidentity` + `azcore` + raw REST (no ARM SDK for PIM)
- Persistence: TOML via BurntSushi/toml (`~/.config/pim/`)
- Build: Task (`task fmt / test / build / install`), GoReleaser

## Layout

```
internal/app/        CLI flag parsing, app composition, ctx setup
internal/azure/      PIM REST client (client/roles/activation/discovery), errors, scopes, duration
internal/state/      TOML config + state with mutex-guarded Store
internal/resolve/    role + scope filters to activation targets (pure, used by headless and the TUI)
internal/headless/   non-TUI execution path (run.go) + pim search subcommand (search.go) + stderr progress (progress.go)
internal/completion/ shell completion script generators (bash/zsh/fish)
internal/update/     pim update: release lookup, checksum and cosign check, binary swap
internal/tui/        Bubble Tea screens
  activate/          4-step wizard
  dashboard/         home screen + favorites
  status/            active + eligible roles
  deactivate/        deactivation screen
  favorites/         favorites CRUD
  components/        header, statusbar, spinner, tree, help
  styles/            theme + KeyMap
```

## Workflow

```bash
task fmt && task test && task build   # before every commit (test runs -race)
task install                          # install to ~/.local/bin
```

If `go mod tidy` fails with `x509: certificate signed by unknown authority` (corporate TLS proxy), extract the intercepting CA and set `SSL_CERT_FILE`:

```bash
echo | openssl s_client -connect proxy.golang.org:443 -showcerts 2>/dev/null \
  | awk '/-----BEGIN CERTIFICATE-----/{c++} c==2,/-----END CERTIFICATE-----/' > /tmp/corp-ca.pem
cat /etc/ssl/certs/ca-certificates.crt /tmp/corp-ca.pem > /tmp/ca-bundle.crt
GOTOOLCHAIN=local SSL_CERT_FILE=/tmp/ca-bundle.crt go mod tidy
```

## Releases

Two release tiers, both require a clean `task fmt && task test` pass.

| Task | Branch | Result |
|------|--------|--------|
| `task release:dev` | any non-main, non-renovate | GitHub pre-release with auto-computed `vX.Y.Z-dev.N-gSHA` tag |
| `task release:stable` | `main` only, up to date with `origin/main` | Stable GitHub release; prompts for `vX.Y.Z` tag |

### Branch naming (advisory)

| Prefix | Purpose |
|--------|---------|
| `fix/` | Bug fixes |
| `feat/` | New features |
| `chore/` | Maintenance, deps, docs |

### Install commands

```powershell
# Latest stable
irm https://raw.githubusercontent.com/jeircul/pim/main/scripts/install.ps1 | iex

# Latest pre-release (dev)
& ([scriptblock]::Create((irm https://raw.githubusercontent.com/jeircul/pim/main/scripts/install.ps1))) -Dev
```

### Rules

- Never push a `v*` tag manually — always use `task release:dev` or `task release:stable`.
- `release:stable` requires `main` to be up to date with `origin/main` (fetches before checking).
- `release:dev` is blocked on `main` and `renovate/*` branches.
- GoReleaser writes the release notes from the commits. Never add a `CHANGELOG.md`.

## Rules

- `internal/` only. No `pkg/`, no Cobra/urfave, no testify, no logging libs.
- Early returns; guard clauses over nested `if`.
- Errors: `fmt.Errorf("noun phrase: %w", err)`. No "failed to" prefix.
- Typed errors over string matching: use `errors.As(err, &apiErr)` against `*azure.APIError`.
- `context.Context` is per-call, never stored on structs.
- No inline comments; godoc on exported symbols only.
- Delete obsolete code in the same change. No opportunistic refactoring.

## CLI flags

- `newFlagSet` in `internal/app/config.go` defines every flag. `TestEveryFlagIsDocumentedAndCompleted` fails when `pim help`, the README Flags section or a completion script misses one.
- A completion script offers a flag only for the commands that use it, although the parser accepts more.
- A parse error prints one error and a pointer to `pim help`, never the full help.
- Durations run from 30m to 24h, and a value outside is an error. pim rounds to 30 minutes, and prints and records the rounded value.

## Azure PIM API quirks

- `linkedRoleEligibilityScheduleId` must be the full ARM resource path, not a bare GUID.
- Inherited MG-level eligibilities are invisible when re-queried at child scopes.
- Azure refuses RG- and resource-scope activation with 403 `AuthorizationFailed` or 400 `InsufficientPermissions` when the caller has no read access there yet. With `Reader` active on the subscription, Azure accepted an RG activation and gave nothing at the subscription (live test, 2026-12-22). On a refusal for a subscription or MG eligibility, `ActivateRole` returns `*azure.WidenRequiredError`; any other code or eligibility gets a plain error. It sends nothing else: the client **never changes the scope it was given**. Only `--allow-widen` (headless) or `y` at the TUI prompt activates the whole subscription, and callers then report `Wider`, and record it when the outcome is granted. `--yes` never answers the prompt.
- `ActivateRole` sends one `SelfActivate` PUT and no read before it. Never add an "is it active" check: it needs read access that the caller may not have yet, and `SelfExtend` is an extension request, not a new activation.
- `doRequest` repeats only a GET on 500, 502, 503, 504 or a transport error (3 tries). Never repeat a PUT after one of these: Azure may have accepted it. A 429 is repeated for every method.
- The Azure CLI and PowerShell credentials start a process on every token request. `newClient` wraps the credential in `cachingCredential`, so a run starts one. The cache is in memory only: never write a token to disk.
- `PrincipalID` reads the `oid` claim of the ARM token. Every command except `pim update` sends requests to ARM only: never add a Graph call for the identity. Headless resolves the identity only for `activate` and `deactivate`.
- `GetEligibleRoles` lists `roleEligibilityScheduleInstances`, because `roleEligibilitySchedules` also includes eligibilities that start in the future. `EligibilityScheduleID` is `properties.roleEligibilityScheduleId`, never the instance `id`. A row without it is skipped, so no PUT goes out without the link.
- `GetEligibleRoles` and `GetActiveAssignments` paginate via `nextLink`.
- `GetEligibleRoles` sorts its result by `(Scope, RoleName)` after pagination, because API order varies between calls. The TUI role list shows this order. Never remove the sort.
- A 201 does not mean the role is active. `ActivateRole` returns an `azure.Outcome` built from `properties.status`: activated, pending, pending approval, or other (a status pim does not know). `RoleAssignmentExists` is already active, and `PendingRoleAssignmentRequest` is already requested. All of these exit 0. A status that ends the request without access (`Denied`, `Failed`, ...) is an error. Only `Outcome.Granted()` (activated or pending) records a recent activation and prints `azure.RefreshHint`.
- **MG/subscription ARM paths are flat (hard constraint).** `/providers/Microsoft.Management/managementGroups/{id}` and `/subscriptions/{guid}` are structurally unrelated strings — `ScopeIsChildOf` cannot cross this boundary. A subscription is semantically a child of an MG but never a string-path child. Never infer MG→subscription parentage from scope strings alone.
- **MG expansion is headless-only.** `eligibleChildResources` returns only the direct children of an MG, with or without `$getAllChildren=true` (live test, 2026-12-22), so `ListAllSubscriptionsUnderMG` sends one request per MG node. The `Client` keeps each node result in memory, so MGs with a shared subtree query it once; it does not keep a failure. Per-node timeout is 45 s (`mgNodeTimeoutDefault` in `discovery.go`, override with `PIM_MG_NODE_TIMEOUT`). On enterprise tenants deep MG trees can still stall — nodes run concurrently under a shared semaphore so the budget doesn't multiply linearly, but a genuinely slow subtree can still exceed it. Never call `ListAllSubscriptionsUnderMG` synchronously in an interactive path (TUI render, dashboard shortcut, favorite activation). Favorites carry pre-resolved `scope` + `schedule_id` instead.
- **`EligibilityScheduleID` is the canonical activation key.** It is globally unique per (principal, role definition, eligibility scope) and is what `ActivateRole` sends in `linkedRoleEligibilityScheduleID`. When known, select roles by exact ID match — never by name/scope heuristics. `pim search --output toml` always emits it; users should never hand-write it.

Full API reference: `.agents/skills/golang/references/azure-pim-api.md`.

## Scope and role matching

- `internal/resolve` is the only resolver for activation, in headless mode and in the TUI. **The target scope is always the scope the user named**, never the scope of the eligibility that covers it. `TestResolveTopologies` checks this.
- `--role`: exact-first, substring-fallback over distinct role names. Several distinct substring hits return `AmbiguousError`.
- Activate requires `--scope`. It names a scope by ARM path, subscription GUID, the ID of an eligible MG, or the exact display name of an eligibility. A substring returns `NotExactError` with candidates. A token that names several scopes returns `AmbiguousError`.
- A `--scope` or `--role` filter that yields no target returns an error and no targets. No role filter returns `RoleRequiredError`, unless `ScheduleID` matches.
- Coverage: the narrowest ARM ancestor wins. Else a single MG eligibility is linked without a membership check (`Target.Trusted`), and ARM validates it. Several MG eligibilities use `ListAllSubscriptionsUnderMG` in headless mode. The TUI passes a nil lookup and gets `AmbiguousError`. An RG or resource that only an MG eligibility could cover returns `BelowSubscriptionError`: Azure refuses that PUT, and the user must name the subscription instead.
- A pick in the TUI scope tree goes through `resolve.Resolve` too (`resolvePicks` in `wizard.go`), and a typed error stays on the tree as a notice. A management group pick skips it, because a child MG path does not show its parent.
- Deactivate `--scope`: assignments at or under the ARM path win. Else `resolve.Select` runs once over all display names, exact-first with substring fallback. A blank filter, or a path with no subscription or MG ID, matches nothing.

## Favorites behaviour

- `Favorite.Complete()` returns true when `role`, `scope`, `duration`, and `justification` are all non-empty. All four are editable in the favorites screen; any field missing from the editor makes every TUI-created favorite permanently incomplete.
- Dashboard 1–9 shortcut: if `Complete()` → `startWizard` with `AutoSubmit=true` and `favoritePending=true`; activation result shown as dashboard notice, TUI stays open. A resolver error or an invalid duration (`WizardFailedMsg`) also returns to the dashboard as a notice. If not `Complete()` → error notice, no activation.
- `favoritePending` on `AppModel` distinguishes favorite-triggered activations (return to dashboard) from manual wizard activations (quit with summary).
- Favorites screen `ActivateMsg` always opens the wizard (incomplete favorites stop at the missing step).
- **`autoAdvance`** (`rolelist.go`) with scope filters calls `resolve.Resolve`. Precedence for the role: exact `schedule_id`, then roles with the exact name at `eligibility_scope`, then all roles.
  - Targets → `RoleListResolvedMsg` → options or confirm.
  - Typed error or role-load error with `AutoSubmit` → error state and `WizardFailedMsg`. Nothing activates. A dashboard favorite returns to the dashboard; any other run prints the error and exits 1.
  - Typed error without `AutoSubmit` → notice line, and the list keeps the roles a manual pick can take further. A manual pick resolves that role alone. A partial or blank `--scope` then opens the scope tree with nothing selected.
- `autoAdvance` without scope filters selects a single role. A subscription or MG role opens the scope tree; an RG or resource role goes to options. With `AutoSubmit` it does not select an RG role, because no step would name the scope.
- A favorite or recent entry's `role`, `scope`, `duration` and `justification` replace the CLI flags, also when they are blank (`wizardDeps` in `app.go`). An entry without a scope stops at the scope step.
- `RecentActivation.EligibilityScope` stores the ARM eligibility path at activation time. Re-activation from the Recent screen uses it, after `ScheduleID`, only to pick the role. The target is always the recorded `Scope`.
- `pim search --output toml` generates paste-ready `[[favorites]]` blocks with `scope`, `eligibility_scope` (MG-inherited roles only), and `schedule_id` pre-filled. Users fill in `duration`, `justification`, and `key` only. Never write `schedule_id` or `eligibility_scope` by hand.
- `Favorite.ScheduleID` is the `EligibilityScheduleID` from the Azure PIM API — the globally-unique key used by `ActivateRole` in `linkedRoleEligibilityScheduleID`. When it matches, it selects the role and overrides the name. When it is empty or matches nothing, `eligibility_scope` and the role name pick the role.
- `scope` and `schedule_id` are always both required even when they reference the same subscription: `scope` is the PUT URL target; `schedule_id` identifies the eligibility schedule in the request body.

## pim search

`pim search [query] [--mg filter] [--output table|json|toml]` discovers eligible
subscriptions across all management groups.

**Pipeline:** `GetEligibleRoles` → `buildSearchHits` (MG expansion + `subRoleMap`) →
filter → output formatter. `buildSearchHits` returns `([]SearchHit, subRoleMap, error)`;
the `subRoleMap` carries the exact `azure.Role` that granted each role to each
subscription, captured at expansion time. `tomlFromHits` consumes both.

**`--output toml` contract:** emits one `[[favorites]]` block per (subscription, role)
with `scope` (activation target), `eligibility_scope` (MG-inherited only), and
`schedule_id` (`EligibilityScheduleID`) pre-filled. Users fill in `duration`,
`justification`, and `key` only. Never write `schedule_id` or `eligibility_scope`
by hand.

**MG timeout behaviour:** inaccessible MG nodes are skipped as stderr warnings —
not fatal. Results are partial but correct for the nodes that responded.

**Progress:** headless activate and `pim search` report slow steps with `progressf`, on
stderr and only when stderr is a terminal. Scripts and pipes see no extra output.

**`--mg` matching:** the filter matches an eligibility MG (ID or display name) or the
physical parent MG (ID only), exact-first with substring fallback. The exact name of an
eligible MG expands only that MG, so roles from other MG eligibilities are not in the
result. Any other filter expands every eligible MG.

**`--mg` is search-only.** `Parse` rejects it on every other subcommand rather
than accepting and ignoring it. `search` also gets a 10 minute context budget
(other commands get 2) because MG expansion runs at up to 45s per node.

See `.agents/skills/golang/references/mg-search.md` for the full design reference.

## pim update

`pim update [--check] [--pre]` replaces the running binary with a GitHub release. It needs no Azure login and opens no state store.

- Standard library only. Never add a self-update or sigstore module.
- The archive must match its line in `pim_checksums.txt`. No flag skips this.
- With a `cosign` on `PATH` that runs, pim verifies the Sigstore bundle. A failed check or a missing bundle stops the update. `cosignArgs` names the exact certificate identity of the tag, so a checksum file signed for another tag fails. It passes `--new-bundle-format` only to cosign 1 and 2: cosign 2.4.1 needs the flag, cosign 3 deprecates it, and an unknown version gets no flag.
- No cosign, or one whose `cosign version` fails (a mise shim without a version), gives one stderr note with the first line of its output, and the update continues.
- Only a release build updates itself. A version that `parseVersion` refuses (`dev`, `git describe` output) is an error. `--check` still prints the newest release.
- Without `--pre`, a dev tag that GitHub marks as latest is refused.
- Never write into the running executable. pim writes a new file in the same directory, then renames it. Windows first renames `pim.exe` to `pim.exe.old`, and the next `pim update` deletes that file.
- Build download URLs from the validated tag. The API JSON is untrusted: read only `tag_name` and `draft` from it.
- Version order is not semver: `X.Y.Z < X.Y.Z-dev.N < X.Y.Z+1`, because `release:dev` counts commits after the stable tag. `scripts/install.ps1` sorts the same way.
- Tests build an `updater` with `exe` in `t.TempDir()`. A test that calls `Run` would replace the test binary.

## Recent behaviour

- `R` from the dashboard opens the recent activations screen (last 10 activations that gave access).
- Each entry stores `Role`, `Scope` (resolved target), `EligibilityScope` (ARM eligibility path), `ScheduleID`, `Duration`, `Justification`, `ActivatedAt`.
- Pressing Enter builds a `Favorite` with the recorded `Scope` as the target. `ScheduleID` and `EligibilityScope` only pick the role. Using `EligibilityScope` as the target would widen a subscription activation to its management group.
- Populated from both TUI (`ConfirmDoneMsg`) and headless (`AddRecentActivation` in `run.go`), and only when `Outcome.Granted()` is true. A failed activation, a request that waits for approval and a role that was already active are never recorded.

## Skills

`.agents/skills/golang/` has full Go conventions, Bubble Tea v2 patterns, and the Azure PIM API reference.

- OpenCode: `skill golang` (auto-loads on Go/Azure tasks).
- Other agents: read `.agents/skills/golang/SKILL.md` and `references/`.

## Public-artifact sanitization (mandatory)

**Scope:** every PR body, commit message, README/docs edit, code comment, example block, and test fixture that will be committed, pushed, or posted publicly.

**Hard rule:** Identifiers that originate from user-pasted terminal output, chat history, or a live environment are sensitive by default. Never echo them verbatim into any committed or public artifact.

**Mandatory placeholder vocabulary:**

| Real thing | Placeholder to use |
|---|---|
| Subscription GUID | `00000000-0000-0000-0000-000000000000` |
| Management group / tenant name | `my-mgmt-group` |
| Subscription display name | `my-subscription` |
| Resource group | `my-rg` |
| Role names | Azure built-ins only: `Reader`, `Owner`, `Contributor` |

**Pre-write self-check (run before every commit/PR/doc edit):**
1. Does any value in this text originate from pasted terminal output or a live session?
2. Does it match `[0-9a-f]{8}-([0-9a-f]{4}-){3}[0-9a-f]{12}` and is it **not** an all-zero/repeated-nibble sentinel?
3. Is it a proper noun that is not an Azure built-in role or a well-known public Azure service name?
4. Does this text include subscription display names, management group names, or role names from `pim search` terminal output? Those are high-risk — they originate from a live environment and must be replaced with the placeholder vocabulary above before writing.

→ Any "yes" → replace with the placeholder above **before** writing.

**Mechanical backstop:** `task check` runs `scripts/check-secrets.sh` which scans staged content and key doc files. It also runs as a precondition of `task release:dev` and `task release:stable`. Add internal names to `.secrets-blocklist` (gitignored, never committed).
