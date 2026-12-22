# ⚡ pim — Azure PIM role elevation manager

Terminal UI for activating, deactivating, and inspecting Azure Privileged Identity Management (PIM) role assignments. Mirrors the Azure portal activation flow entirely in your terminal.

## ✨ Highlights

- 🖥️ Full-screen TUI — dashboard, activation wizard, status, deactivation, favorites management
- 🎯 Flags pre-fill wizard steps and auto-advance; `--headless` bypasses the TUI for scripting
- 🔭 Scope tree with `/` filter and viewport scrolling for large tenants
- 🎨 Adaptive theme — works on light and dark terminals
- ⭐ Favorites with 1–9 number-key shortcuts for instant re-activation
- 🕐 Recent elevations — `R` from the dashboard shows the last 10 successful activations; press Enter to re-activate with pre-filled fields
- 🔍 `pim search [query]` — find eligible subscriptions by name/GUID before activating
- 💾 TOML state persistence — remembers recent justifications and favorites across sessions
- 🐚 Shell completions for bash, zsh, and fish

## 📦 Install

macOS / Linux:

```sh
curl -sSfL https://raw.githubusercontent.com/jeircul/pim/main/scripts/install.sh | bash
```

Windows (PowerShell):

```powershell
irm https://raw.githubusercontent.com/jeircul/pim/main/scripts/install.ps1 | iex
```

`~/.local/bin` (Unix) or `%LOCALAPPDATA%\Programs\pim` (Windows) must be on `PATH`.

Both scripts verify the downloaded archive against `pim_checksums.txt` before
installing it, and refuse to install on a mismatch.

### ⬆️ Update

```sh
pim update           # replace this binary with the latest stable release
pim update --check   # print the newest release, change nothing
pim update --pre     # include pre-releases
```

- pim checks the archive against `pim_checksums.txt`, and changes nothing on a mismatch.
- When `cosign` (2.4.1 or later) is on `PATH` and runs, pim also checks the signature. A failed check stops the update. Without cosign, pim prints a note and continues.
- pim never replaces a build with an older release. A pre-release such as `vX.Y.Z-dev.N-gSHA` is newer than `vX.Y.Z`.
- On Windows, the previous binary stays as `pim.exe.old` until the next `pim update`.
- A build from source does not update itself. Use the install script.
- GitHub limits anonymous requests per IP address. If pim reports the limit, wait or use the install script.
- Versions up to `v0.10.0` do not have `pim update`. Run the install script once.

### 🔏 Verify a release yourself

Releases are signed with [cosign](https://github.com/sigstore/cosign) keyless
signing, and ship an SPDX SBOM for every archive. The checksum file is the
signed artifact, and it covers every other file in the release.

```sh
# Download the checksum file and its Sigstore bundle (signature and certificate)
gh release download vX.Y.Z --pattern 'pim_checksums.txt*'

cosign verify-blob pim_checksums.txt \
  --bundle pim_checksums.txt.sigstore.json \
  --certificate-identity-regexp 'https://github.com/jeircul/pim/.github/workflows/release.yml@.*' \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com

# Then check any archive against the now-trusted checksum file
sha256sum -c pim_checksums.txt --ignore-missing
```

`pim update` runs this check for the exact release tag when `cosign` is on `PATH`.

## 🚀 Quick start

```sh
pim                          # TUI dashboard — shows active elevations and favorites
pim activate                 # launch activation wizard from step 1
pim deactivate               # select and deactivate active elevations
pim status                   # view active and eligible roles
pim status --headless        # print active roles only
pim search my-subscription   # find eligible subscriptions matching "my-subscription"
pim search 00000000-...      # find by subscription GUID
pim update                   # update pim to the latest stable release
pim --version                # print version
pim help                     # print every command and flag
```

### 🏎️ Flag acceleration

Flags pre-fill wizard fields and skip steps when enough information is provided:

```sh
# Pre-filter the role list
pim activate --role Reader

# Jump straight to options step — exact display name of a scope you are eligible at
pim activate --role Reader --scope my-subscription

# Bare subscription GUID expands to /subscriptions/<guid>
pim activate --role Reader --scope 00000000-0000-0000-0000-000000000000

# Submit without the confirm step, then quit with a summary
pim activate \
  --role Reader \
  --scope 00000000-0000-0000-0000-000000000000 \
  --time 1h \
  --justification "Investigating alert" \
  --yes
```

Use the subscription GUID from `pim search` as `--scope` for headless activation. `pim search --output toml` emits the correct subscription ARM path for favorites.

### 🤖 Headless mode (scripting / CI)

```sh
# Activate: --role and --scope are required
# --time defaults to default_duration in config.toml, else 1h
# --scope takes an ARM path, a subscription GUID, or the exact name of an eligible scope
pim activate --headless \
  --role Reader \
  --scope 00000000-0000-0000-0000-000000000000 \
  --time 1h \
  --justification "Deploy pipeline"

# Deactivate by role name; --role/--scope or --yes required
# Permanent and inherited assignments are skipped automatically
pim deactivate --headless --role Reader

# Deactivate all eligible (use with care)
pim deactivate --headless --yes

# Active roles as JSON; eligible roles are not in the output, see pim search
pim status --headless --output json
```

Exit code `0` on success, `1` on error. A request that waits for approval is a success.

`pim activate` prints one line for each scope. All of these exit `0`, so read the line when a script needs the access at once:

| Line starts with | Meaning |
|---|---|
| `Activated` | the role is active |
| `Requested, not active yet` | Azure is still processing the request |
| `Requested, awaiting approval` | an approver must accept the request first |
| `Already active, no change` | the role was active before; its end time did not change |
| `Already requested, no change` | an earlier request is still open |
| `Requested, unknown Azure status "..."` | Azure accepted the request with a status that pim does not know |

A request that Azure denies, cancels or fails exits `1`. After an activation, pim reminds you (headless on stderr, the TUI in its summary) to run `az account list --refresh` if the `az` CLI does not show the new access. It can take a few minutes.

## 🚩 Flags

pim checks the values of `--time` and `--output` on every command except `update`, then ignores a flag that the command does not use. It refuses a flag marked "only" on any other command.

| Flag | Used by | Meaning |
|---|---|---|
| `--role`, `-r <name>` | `activate`, `deactivate --headless` | role name; repeat for more roles |
| `--scope <scope>` | `activate`, `deactivate --headless` | target scope; repeat for more scopes. See [the matching policy](#-matching-policy-for---role-and---scope) |
| `--time`, `-t <duration>` | `activate` | `30m` to `24h`. See [Duration format](#%EF%B8%8F-duration-format) |
| `--justification`, `-j <text>` | `activate` | reason for the activation |
| `--yes`, `-y` | `activate`, `deactivate --headless` | `activate`: submit without the confirm step. `deactivate --headless`: deactivate all when no filter is set |
| `--headless` | `activate`, `deactivate`, `status` | run without the TUI |
| `--allow-widen` | only `activate --headless` | activate the whole subscription [when Azure refuses a resource group](#-when-azure-refuses-a-resource-group) |
| `--output`, `-o <format>` | `search`, `status --headless` | `search`: `table`, `json` or `toml`. `status`: `table` or `json` |
| `--mg <name>` | only `search` | limit the search to a management group (ID or display name) |
| `--check` | only `update` | report the newest release, change nothing |
| `--pre` | only `update` | include pre-releases |
| `--config-dir <dir>` | all except `update` | directory of `config.toml` and `state.toml` |
| `--version`, `-V` | | print the version |
| `--help`, `-h` | | print the help |

`search` refuses `--role`, `--scope`, `--time`, `--justification` and `--yes`. `update` refuses every flag except `--check`, `--pre` and `--help`.

Short command names: `a` (activate), `d`, `off`, `deact` (deactivate), `s`, `st` (status), `v` (version).

### 🔍 pim search

Discover eligible subscriptions before activating. Use `--output toml` to generate a paste-ready `config.toml` favorite entry with the correct ARM scope already filled in.

```sh
pim search my-subscription --output toml   # get paste-ready config blocks
pim search my-subscription                  # find the subscription first
pim search --output toml                    # get all eligible roles
```

The `--output toml` format produces one `[[favorites]]` block per eligible role with all required fields pre-filled. Copy the block, add `duration`, `justification`, and `key` — never write `schedule_id` or `eligibility_scope` by hand.

### 🔍 Matching policy for `--role` and `--scope`

**`--role`**: an exact name wins. If no name is exact, a substring that matches one role name works. A substring that matches several role names is an error that lists them. In `pim activate --headless`, each `--role` must cover at least one of the named scopes, or nothing activates.

**`--scope` in `pim activate --headless`**: pim requests exactly the scope you name, not the wider scope your eligibility sits at. It uses a wider scope only when you allow it, see [When Azure refuses a resource group](#-when-azure-refuses-a-resource-group). Each `--scope` must be one of:

| Value | Named scope |
|---|---|
| ARM path (`/subscriptions/...`) | that path |
| Subscription GUID | `/subscriptions/<guid>` |
| ID of a management group you are eligible at | that management group |
| Exact display name of a scope you are eligible at | that scope |

- A partial name never activates. The command exits `1` and lists the exact candidates.
- A name shared by several scopes is an error. Use the ARM path.
- One `--scope` that matches nothing fails the whole command, and nothing activates.
- A resource group or resource needs an eligibility at its subscription or below. If only a management group eligibility could cover it, the command fails and names the subscription to use instead.
- A subscription that you reach through a management group has no name match. Get its GUID from `pim search`.

**`--scope` in `pim deactivate --headless`**: a subscription GUID or an ARM path matches active assignments at or under that path. A management group ID or path matches only assignments at that management group, not at the subscriptions in it. A path that names no subscription or management group, such as `/subscriptions`, matches nothing. Otherwise pim matches display names, by the same rule as `--role`.

**`--role` and `--scope` in the TUI**: a `--scope` value names a scope by the same table, and the wizard then skips to the options step with that scope as the target.

- A partial `--scope` name filters the role list and shows a notice. You pick the role, then the scope in the scope tree.
- A `--scope` that no role covers shows a notice, and the wizard goes no further with that scope.
- If several management groups grant the role, pick one in the list. The target stays the subscription you named.
- With `--yes`, a `--scope` that the headless rules refuse activates nothing. pim prints the error and exits `1`. A dashboard shortcut (1-9) shows the same error on the dashboard.
- A favorite or recent entry uses its own role, scope, duration and justification, not the flags. The wizard asks for a field that the entry leaves blank.
- The scope tree follows the same rules. A resource group that only a management group eligibility could cover shows an error, and you pick its subscription instead.
- If Azure refuses a resource group, the wizard asks before it uses the whole subscription. `--yes` does not answer that question.

### 🚧 When Azure refuses a resource group

Azure can refuse an activation at a resource group, or at a resource in one, because you have no read access there before the role is active. If you can, activate `Reader` on the subscription first: in our test, Azure then accepted the resource group. pim never retries at the subscription by itself.

- **Headless**: the command fails, names the refused scope and the subscription, and exits `1`. Add `--allow-widen` to activate at the whole subscription in that case. pim then prints `widened: requested <resource group>, activated at <subscription>` to stderr. If Azure did not activate the role at once, the line shows the outcome from the table above instead of `activated`.
- **TUI**: the wizard asks `Activate on the whole subscription <subscription>? y/N`. Only `y` activates. `n`, Enter, Esc or `q` mark the activation as failed; other keys are ignored.

`--allow-widen` is valid only for `pim activate --headless`. Recent activations record the scope that pim activated.

## 🐚 Shell completions

```sh
# bash — add to ~/.bashrc
source <(pim completion bash)

# zsh — add to ~/.zshrc
source <(pim completion zsh)

# fish
pim completion fish > ~/.config/fish/completions/pim.fish
```

## ⏱️ Duration format

`--time`, `default_duration` and a favorite's `duration` accept hours (`1h`, `1.5h`), minutes (`90m`) and mixed units (`1h30m`).

- The range is `30m` to `24h`. pim refuses a value outside it.
- pim rounds to the nearest 30 minutes, so `45m` becomes `1h`. The headless result line shows the duration that pim requested.
- The policy of the role can set a lower maximum. Azure then refuses the request, and its message names `ExpirationRule`.

## 🔐 Authentication

Uses the existing `az login` / `Connect-AzAccount` session automatically.  
Set `PIM_ALLOW_DEVICE_LOGIN=true` (or `1` / `yes`) to allow interactive device code fallback when no cached credential is found.

## 🩺 Troubleshooting

- **`az` does not show the new access.** Run `az account list --refresh`. New access can take a few minutes.
- **The Azure error names `MfaRule`.** The role needs multifactor authentication. Sign in again with it (`az logout`, then `az login`), and retry.
- **The role needs a Conditional Access authentication context.** pim cannot start the extra sign-in that Azure then asks for. Activate the role in the Azure portal.
- **A group membership is missing.** pim lists Azure resource roles only. It does not support PIM for Groups or Microsoft Entra roles.
- **A `--scope` name is refused.** Only an exact name activates. Get the GUID from `pim search`.

## ⚙️ Configuration

State is stored in the platform config directory. `--config-dir` overrides it:

| Platform | Path |
|---|---|
| Linux / macOS | `$XDG_CONFIG_HOME/pim` (defaults to `~/.config/pim`) |
| Windows | `%APPDATA%\pim` (e.g. `C:\Users\<name>\AppData\Roaming\pim`) |

| File | Purpose |
|---|---|
| `config.toml` | Hand-editable preferences and favorites |
| `state.toml` | Auto-managed: recent justifications and recent activations |

**Recommended workflow to build `config.toml`:**
1. `pim search <name>` — find the subscription
2. `pim search <name> --output toml` — get paste-ready `[[favorites]]` blocks
3. Fill in `duration`, `justification`, and `key`
4. Paste into `config.toml`

Example `config.toml`:

```toml
[preferences]
default_duration = "2h"

# Generated by: pim search my-subscription --output toml
# Fill in: duration, justification, key
[[favorites]]
label             = "Contributor @ my-subscription"
role              = "Contributor"
scope             = "/subscriptions/00000000-0000-0000-0000-000000000000"
schedule_id       = "/subscriptions/00000000-0000-0000-0000-000000000000/providers/Microsoft.Authorization/roleEligibilitySchedules/00000000-0000-0000-0000-000000000001"
duration          = "1h"
justification     = "Daily access"
key               = 1

# MG-inherited role — eligibility_scope appears when the role is granted at a management group
[[favorites]]
label             = "Reader @ my-subscription"
role              = "Reader"
scope             = "/subscriptions/00000000-0000-0000-0000-000000000000"
eligibility_scope = "/providers/Microsoft.Management/managementGroups/my-mgmt-group"
schedule_id       = "/providers/Microsoft.Management/managementGroups/my-mgmt-group/providers/Microsoft.Authorization/roleEligibilitySchedules/00000000-0000-0000-0000-000000000002"
duration          = "2h"
justification     = "Read-only investigation"
key               = 2
```

> **Never write `schedule_id` or `eligibility_scope` by hand.** Run `pim search <name> --output toml` to get the correct block for any role. Add `duration`, `justification`, and `key` — those are the only three fields you fill in yourself.
>
> `scope` and `schedule_id` are always both present even when they reference the same subscription — they serve different purposes: `scope` is the activation target (PUT URL), `schedule_id` identifies the eligibility (request body). The tool always emits both correctly.
>
> `eligibility_scope` appears only for roles inherited from a management group. The tool includes it automatically when needed — you do not decide.

`label` is required. When `role`, `scope`, `duration`, and `justification` are all set, pressing the shortcut key activates immediately with no prompts and returns to the dashboard with a result notice. If any field is missing the shortcut shows an error notice — open the favorite in the favorites editor (`f`) and activate from there; the wizard will stop at the first missing field.

### Recent activations

Press `R` from the dashboard to open the recent activations screen. It shows the last 10 **successful** activations (role, scope, duration, time ago, justification). A request that waits for approval, or a role that was already active, is not in the list. Press `Enter` on any row to open the activation wizard pre-filled with those details. The wizard targets the recorded scope, even when the role is inherited from a management group. Press `esc` or `q` to return to the dashboard.

## 🛠️ Development

### Prerequisites

- [Go](https://go.dev/dl/) 1.27.5+
- [Task](https://taskfile.dev/) (task runner)
- [GoReleaser](https://goreleaser.com/) (releases only)

The quickest way to install all tools at once (Linux, macOS, WSL):

```sh
# Install mise (https://mise.jdx.dev/)
curl https://mise.run | sh

# Install all declared tools from .mise.toml
mise install
```

Or install each tool manually via their respective docs.

### Common tasks

```sh
task build    # build binary for current platform
task test     # go test -race ./...
task fmt      # go fmt ./...
task install  # build + install to ~/.local/bin
task clean    # remove build artefacts
```

## 📤 Release

```sh
task release:dev      # pre-release from a branch that is not main; computes the tag
task release:stable   # stable release from an up-to-date main; asks for the tag
```

Do not push a `v*` tag by hand. The tasks run the tests and the check for sensitive identifiers before they push the tag.

GoReleaser then builds archives for Linux, macOS and Windows (amd64 and arm64). It writes the release notes from the commits.

## ⚠️ Disclaimer

Use at your own risk. The author is not responsible for any impact caused by its usage.  
AI tooling (GitHub Copilot) assisted with portions of the implementation, reviews, and documentation.
