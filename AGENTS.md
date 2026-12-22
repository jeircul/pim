# pim: Azure PIM TUI manager

Terminal UI to activate Azure Privileged Identity Management roles. The Bubble Tea v2 TUI is the main interface; `--headless` serves CI and scripts.

## Stack

- Go; the version is in `go.mod`
- TUI: Bubble Tea v2, Bubbles v2, Lip Gloss v2
- Azure: `azidentity`, `azcore` and raw REST (no ARM SDK for PIM)
- Persistence: TOML with BurntSushi/toml, in the platform config directory
- Build: Task and GoReleaser. `mise install` installs Go and GoReleaser; install Task yourself

## Layout

```
main.go              command dispatch, exit code
internal/app/        CLI flag parsing, help text, app composition, context budget
internal/azure/      PIM REST client: token cache, roles, activation, outcome, discovery, scopes, duration
internal/state/      config.toml and state.toml behind a mutex-guarded Store
internal/resolve/    role and scope filters to activation targets (pure; headless and TUI)
internal/headless/   activate, deactivate and status (run.go), pim search (search.go), stderr progress
internal/completion/ bash, zsh and fish completion scripts
internal/update/     pim update
internal/tui/        root model and screens
  activate/          4-step wizard
  dashboard/  status/  deactivate/  favorites/  recent/
  components/        header, status bar, spinner, help overlay
  styles/            theme and KeyMap
scripts/             install scripts, check-secrets.sh
```

## Workflow

```bash
task fmt && task test && task build   # before every commit
task check                            # after git add: it scans the staged content
task install                          # install to ~/.local/bin
```

If `go mod tidy` fails with `x509: certificate signed by unknown authority` (corporate TLS proxy), trust the intercepting CA:

```bash
echo | openssl s_client -connect proxy.golang.org:443 -showcerts 2>/dev/null \
  | awk '/-----BEGIN CERTIFICATE-----/{c++} c==2,/-----END CERTIFICATE-----/' > /tmp/corp-ca.pem
cat /etc/ssl/certs/ca-certificates.crt /tmp/corp-ca.pem > /tmp/ca-bundle.crt
GOTOOLCHAIN=local SSL_CERT_FILE=/tmp/ca-bundle.crt go mod tidy
```

## Releases

| Task | Branch | Result |
|------|--------|--------|
| `task release:dev` | any except `main` and `renovate/*` | GitHub pre-release with a computed `vX.Y.Z-dev.N-gSHA` tag |
| `task release:stable` | `main`, not behind `origin/main` | stable GitHub release; prompts for the `vX.Y.Z` tag |

- Both tasks need a clean tree and run `task fmt`, `task test` and `task check` first.
- Never push a `v*` tag manually. Always use one of the two tasks.
- GoReleaser writes the release notes from the commits. Never add a `CHANGELOG.md`.
- Branch prefixes (advisory): `fix/`, `feat/`, `chore/` (maintenance, deps, docs).

## Rules

- `internal/` only. No `pkg/`, no Cobra/urfave, no testify, no logging libs.
- Early returns; guard clauses over nested `if`.
- Errors: `fmt.Errorf("noun phrase: %w", err)`. No "failed to" prefix.
- Typed errors over string matching: use `errors.As(err, &apiErr)` against `*azure.APIError`.
- `context.Context` is per-call, never stored on structs. The one exception is the root `AppModel`, which hands it to the closures of its screens.
- No inline comments; godoc on exported symbols only.
- Delete obsolete code in the same change. No opportunistic refactoring.

## CLI flags

- `newFlagSet` in `internal/app/config.go` defines every flag. `TestEveryFlagIsDocumentedAndCompleted` fails when `pim help`, the README Flags section or a completion script misses one.
- A completion script offers a flag only for the commands that use it, although the parser accepts more.
- `Parse` rejects `--mg`, `--allow-widen`, `--check`, `--pre` and `--output toml` on a command that does not use them.
- A parse error prints one error and a pointer to `pim help`, never the full help.
- Durations run from 30m to 24h, and a value outside is an error. pim rounds to 30 minutes, and prints and records the rounded value.
- `DefaultContext` gives `pim search` 10 minutes, and other headless commands and `pim update` 2 minutes. The TUI has no total budget: each call has its own timeout.
- `progressf` reports slow headless steps on stderr, and only when stderr is a terminal.

## Azure PIM API quirks

Requests, responses and evidence: `.agents/skills/golang/references/azure-pim-api.md`.

**Requests and identity**

- Every command except `pim update` sends its API requests to ARM only. Never add a Graph call: `PrincipalID` reads the `oid` claim of the ARM token. Headless resolves it only for `activate` and `deactivate`.
- The Azure CLI and PowerShell credentials start a process on every token request. `newClient` wraps them in `cachingCredential`, so a run starts one. The cache is in memory only: never write a token to disk.
- `doRequest` repeats only a GET on 500, 502, 503, 504 or a transport error. Never repeat a PUT after one of these: Azure may have accepted it. A 429 is repeated for every method.
- `checkRequestURL` refuses every host except ARM, also for a `nextLink` or a redirect. Never bypass it: the request carries the bearer token.

**Eligibilities**

- `EligibilityScheduleID` is the canonical activation key. `ActivateRole` sends it as `linkedRoleEligibilityScheduleId`, and it must be the full ARM path, not a bare GUID. When it is known, select the role by exact ID match, never by name or scope.
- `GetEligibleRoles` lists `roleEligibilityScheduleInstances`, because `roleEligibilitySchedules` also includes eligibilities that start in the future. The key is `properties.roleEligibilityScheduleId`, never the instance `id`. A row without it is skipped.
- Always list at tenant level. A query at a child scope does not return inherited management group eligibilities.
- `GetEligibleRoles` sorts by `(Scope, RoleName)`, because the API order varies. The TUI role list and `pim search` rely on it. Never remove the sort.

**Activation**

- `ActivateRole` sends one `SelfActivate` PUT and no read before it. Never add an "is it active" check: it needs read access that the caller may not have yet.
- Azure refuses a resource group or resource scope when the caller has no read access there. For a subscription or management group eligibility, `ActivateRole` returns `*azure.WidenRequiredError` only on `AuthorizationFailed` or `InsufficientPermissions`; any other code or eligibility gets a plain error. The client **never changes the scope it was given**.
- Only `--allow-widen` (headless) or `y` at the TUI prompt activates the whole subscription. `--yes` never answers the prompt. Callers report and record the scope `Wider`.
- A 201 does not mean that the role is active. `ActivateRole` returns an `azure.Outcome` from `properties.status`. A status that ends the request without access is an error; every `Outcome` exits 0.
- Only `Outcome.Granted()` (activated or pending) records a recent activation and prints `azure.RefreshHint`.

**Management groups**

- Management group and subscription ARM paths are flat and unrelated strings. `ScopeIsChildOf` cannot cross this boundary. Never infer from scope strings that a subscription is under a management group.
- `eligibleChildResources` returns only direct children, so `ListAllSubscriptionsUnderMG` sends one request per management group, each with a 45 s limit (`PIM_MG_NODE_TIMEOUT`).
- Never call `ListAllSubscriptionsUnderMG` in an interactive path (TUI render, dashboard shortcut, favorite activation). Favorites carry `scope` and `schedule_id` instead.

## Scope and role matching

- `internal/resolve` is the only resolver for activation, in headless mode and in the TUI. **The target scope is always the scope the user named**, never the scope of the eligibility that covers it. `TestResolveTopologies` checks this.
- `--role`: exact-first, substring-fallback over distinct role names. Several distinct substring hits return `AmbiguousError`.
- Activate requires `--scope`: an ARM path, a subscription GUID, the ID of an eligible management group, or the exact display name of an eligibility. A substring returns `NotExactError` with candidates. A token that names several scopes returns `AmbiguousError`.
- A `--scope` or `--role` filter that yields no target returns an error and no targets. No role filter returns `RoleRequiredError`, unless `ScheduleID` matches.
- Coverage: the narrowest ARM ancestor wins. Else a single management group eligibility is linked without a membership check (`Target.Trusted`), and ARM validates it. Several use `ListAllSubscriptionsUnderMG` in headless mode; the TUI passes a nil lookup and gets `AmbiguousError`.
- A resource group or resource that only a management group eligibility could cover returns `BelowSubscriptionError`: Azure refuses that PUT, and the user must name the subscription.
- A pick in the TUI scope tree goes through `resolve.Resolve` too (`resolvePicks` in `wizard.go`), and a typed error stays on the tree as a notice. A management group pick skips it, because a child group path does not show its parent.
- Deactivate `--scope`: assignments at or under the ARM path win. Else `resolve.Select` runs over the display names. A blank filter, or a path with no subscription or management group ID, matches nothing.

## Favorites and recent activations

- `Favorite.Complete()` needs `role`, `scope`, `duration` and `justification`. The favorites editor must offer all four, else a favorite made there can never be complete.
- A dashboard key (1-9) on a complete favorite starts the wizard with `AutoSubmit` and `Silent`, and sets `favoritePending`. The result or the error returns to the dashboard as a notice. An incomplete favorite gives a notice and activates nothing.
- Every other wizard run quits with a summary, also from the favorites and recent screens.
- The fields of a favorite or recent entry replace the CLI flags, also when they are blank (`wizardDeps` in `internal/tui/app.go`). The wizard asks for a blank field.
- `scope` is always the target. `schedule_id`, else `eligibility_scope` with the role name, only picks the role. A target from `eligibility_scope` would widen a subscription activation to its management group.
- With `AutoSubmit`, a typed resolver error, a role-load error or an invalid duration activates nothing (`WizardFailedMsg`).
- Only `pim search --output toml` writes `schedule_id` and `eligibility_scope` for users. Never tell a user to write them by hand.
- `state.toml` keeps the last 10 activations that gave access, from the TUI and from headless mode.

Wizard steps, key handling and `autoAdvance`: `.agents/skills/bubbletea-wizard/SKILL.md`.

## pim search

- `buildSearchHits` records the `azure.Role` that granted each role to each subscription in `subRoleMap`. Use that map; never rebuild the relation from `SearchHit` fields.
- A management group that cannot be read gives a stderr warning. The command continues with partial results.
- `--mg` matches an eligibility management group (ID or display name) or the physical parent (ID), exact-first with substring fallback.

Design and output contract: `.agents/skills/golang/references/mg-search.md`.

## pim update

`pim update` replaces the running binary with a GitHub release. It needs no Azure login and opens no state store.

- Standard library only. Never add a self-update or sigstore module.
- The archive must match its line in `pim_checksums.txt`. No flag skips this.
- With a `cosign` on `PATH` that runs, pim verifies the Sigstore bundle. A failed check or a missing bundle stops the update. Without one, pim prints a stderr note and continues.
- `cosignArgs` names the exact certificate identity of the tag, so a checksum file signed for another tag fails. It passes `--new-bundle-format` only to cosign 1 and 2: cosign 2.4.1 needs the flag, and cosign 3 deprecates it.
- Only a release build updates itself. A version that `parseVersion` refuses (`dev`, `git describe` output) is an error, but `--check` still prints the newest release.
- Without `--pre`, a dev tag that GitHub marks as latest is refused.
- Never write into the running executable. pim writes a new file in the same directory, then renames it. Windows first renames `pim.exe` to `pim.exe.old`, and the next `pim update` deletes that file.
- Build download URLs from the validated tag. The API JSON is untrusted: read only `tag_name` and `draft` from it.
- Version order is not semver: `X.Y.Z < X.Y.Z-dev.N < X.Y.Z+1`, because `release:dev` counts commits after the stable tag. `scripts/install.ps1` sorts the same way.
- Tests build an `updater` with `exe` in `t.TempDir()`. A test that calls `Run` would replace the test binary.

## Skills

- `.agents/skills/golang/`: Go and Bubble Tea v2 patterns, the Azure PIM API reference, the `pim search` design.
- `.agents/skills/bubbletea-wizard/`: the activation wizard.
- OpenCode loads them with the `skill` tool. Other agents read `SKILL.md` and `references/`.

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
4. Does this text include subscription display names, management group names, or role names from `pim search` terminal output? They come from a live environment: replace them with the placeholders above before you write.

Any "yes": replace the value with the placeholder above **before** you write.

**Mechanical backstop:** `task check` runs `scripts/check-secrets.sh` which scans staged content and `README.md`. It also runs as a precondition of `task release:dev` and `task release:stable`. Add internal names to `.secrets-blocklist` (gitignored, never committed).
