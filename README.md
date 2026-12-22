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

## 🚀 Quick start

```sh
pim                          # TUI dashboard — shows active elevations and favorites
pim activate                 # launch activation wizard from step 1
pim deactivate               # select and deactivate active elevations
pim status                   # view active and eligible roles
pim search my-subscription   # find eligible subscriptions matching "my-subscription"
pim search 00000000-...      # find by subscription GUID
pim version                  # print version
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

# Auto-submit with no TUI interaction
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
# Activate — --role and --scope are required; --time defaults to 1h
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

# Status as JSON
pim status --headless --output json
```

Exit code `0` on success, `1` on error, `130` on user cancel (Ctrl-C).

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

The parser accepts any integer or decimal hours (`1h`, `1.5h` = 90 min), minutes (`30m`, `45m`), and mixed units (`1h30m`).

## 🔐 Authentication

Uses the existing `az login` / `Connect-AzAccount` session automatically.  
Set `PIM_ALLOW_DEVICE_LOGIN=true` (or `1` / `yes`) to allow interactive device code fallback when no cached credential is found.

## ⚙️ Configuration

State is stored in the platform config directory:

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

- [Go](https://go.dev/dl/) 1.26+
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
git tag vX.Y.Z
git push origin vX.Y.Z
```

GoReleaser builds cross-platform archives (linux, darwin, windows — amd64 + arm64) and attaches them to the GitHub release automatically.

## ⚠️ Disclaimer

Use at your own risk. The author is not responsible for any impact caused by its usage.  
AI tooling (GitHub Copilot) assisted with portions of the implementation, reviews, and documentation.
