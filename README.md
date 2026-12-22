# ⚡ pim: Azure PIM role elevation manager

Terminal UI to activate, deactivate and inspect Azure Privileged Identity Management (PIM) role assignments. pim manages Azure resource roles.

## ✨ Highlights

- 🖥️ Full-screen TUI: activation wizard, status, deactivation, favorites and recent activations
- 🎯 Flags pre-fill the wizard; `--headless` runs without the TUI, for scripts
- 🔭 Scope tree with a `/` filter: activate a management group role on one subscription
- ⭐ Favorites on the number keys `1` to `9`
- 🔍 `pim search` finds the subscriptions you are eligible for
- 🐚 Shell completions for bash, zsh and fish

## 📦 Install

macOS / Linux:

```sh
curl -sSfL https://raw.githubusercontent.com/jeircul/pim/main/scripts/install.sh | bash
```

Windows (PowerShell):

```powershell
irm https://raw.githubusercontent.com/jeircul/pim/main/scripts/install.ps1 | iex
```

- `~/.local/bin` (macOS, Linux) or `%LOCALAPPDATA%\Programs\pim` (Windows) must be on `PATH`.
- Both scripts check the archive against `pim_checksums.txt`, and install nothing on a mismatch.
- On macOS and Linux, `INSTALL_DIR` sets another directory, and `| bash -s -- vX.Y.Z` installs one version.
- On Windows, `-InstallDir` sets another directory, `-Version vX.Y.Z` installs one version, and `-Dev` installs the newest pre-release. Pass them with `& ([scriptblock]::Create((irm <url>))) -Dev`.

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
- v0.10.0 and earlier have no `pim update`: run the install script once.

### 🔏 Verify a release yourself

[cosign](https://github.com/sigstore/cosign) signs the checksum file of each release. The checksum file covers every archive and its SPDX SBOM.

```sh
# Download one archive, the checksum file and its Sigstore bundle
gh release download vX.Y.Z --repo jeircul/pim --pattern 'pim_checksums.txt*' --pattern 'pim_linux_amd64.tar.gz'

# With cosign 2, add --new-bundle-format
cosign verify-blob pim_checksums.txt \
  --bundle pim_checksums.txt.sigstore.json \
  --certificate-identity https://github.com/jeircul/pim/.github/workflows/release.yml@refs/tags/vX.Y.Z \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com

# Then check the archive against the verified checksum file
sha256sum -c pim_checksums.txt --ignore-missing
```

## 🚀 Quick start

Sign in with `az login` or `Connect-AzAccount` first.

```sh
pim                          # open the dashboard
pim activate                 # open the activation wizard
pim deactivate               # select active roles and deactivate them
pim status                   # show active and eligible roles
pim search my-subscription   # find eligible subscriptions by name or GUID
pim help                     # print every command and flag
```

Dashboard keys: `a` activate, `s` status, `D` deactivate, `f` favorites, `R` recent, `1` to `9` favorite shortcut, `?` help, `q` quit.

### 🏎️ Flag acceleration

Flags pre-fill the wizard. The wizard skips a step when the flags answer it:

```sh
# Select the role when exactly one eligibility has this exact name;
# a subscription or management group role then opens the scope tree
pim activate --role Reader

# Go to the options step: exact display name of a scope you are eligible at
pim activate --role Reader --scope my-subscription

# Submit without the confirm step, then quit with a summary
pim activate \
  --role Reader \
  --scope 00000000-0000-0000-0000-000000000000 \
  --time 1h \
  --justification "Investigating alert" \
  --yes
```

### 🤖 Headless mode (scripts and CI)

```sh
# Activate: --role and --scope are required
pim activate --headless \
  --role Reader \
  --scope 00000000-0000-0000-0000-000000000000 \
  --time 1h \
  --justification "Deploy pipeline"

# Deactivate: --role, --scope or --yes is required
pim deactivate --headless --role Reader

# Deactivate every active role that pim can deactivate
pim deactivate --headless --yes

# Active roles as JSON. For eligible subscriptions, use pim search
pim status --headless --output json
```

`pim deactivate` skips permanent and inherited assignments.

The exit code is `0` on success and `1` on error. `pim activate` prints one line for each role and scope. All of these lines exit `0`, so read the line when a script needs the access at once:

| Line starts with | Meaning |
|---|---|
| `Activated` | the role is active |
| `Requested, not active yet` | Azure is still processing the request |
| `Requested, awaiting approval` | an approver must accept the request first |
| `Already active, no change` | the role was active before; its end time did not change |
| `Already requested, no change` | an earlier request is still open |
| `Requested, unknown Azure status "..."` | Azure accepted the request with a status that pim does not know |

A request that Azure denies, cancels or fails exits `1`.

## 🚩 Flags

pim checks the values of `--time` and `--output` on every command except `update`, then ignores a flag that the command does not use. It refuses a flag marked "only", and `--output toml`, on every other command.

| Flag | Used by | Meaning |
|---|---|---|
| `--role`, `-r <name>` | `activate`, `deactivate --headless` | role name; repeat for more roles |
| `--scope <scope>` | `activate`, `deactivate --headless` | target scope; repeat for more scopes. See [the matching policy](#-matching-policy-for---role-and---scope) |
| `--time`, `-t <duration>` | `activate` | `30m` to `24h`; the default is `default_duration` in `config.toml`, else `1h`. See [Duration format](#%EF%B8%8F-duration-format) |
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

`pim search` lists the subscriptions you are eligible for, directly or through a management group. The query matches a name or GUID: an exact match wins over a partial match.

```sh
pim search my-subscription                 # table with GUID, management group and roles
pim search --mg my-mgmt-group              # only this management group
pim search my-subscription --output toml   # favorites for config.toml
```

- Eligibilities at a resource group are not in the result. `pim status` shows them.
- pim skips a management group that it cannot read, and prints a warning to stderr.

### 🔍 Matching policy for `--role` and `--scope`

**`--role`**: an exact name wins. If no name is exact, a substring that matches one role name works. A substring that matches several role names is an error that lists them. In `pim activate --headless`, each `--role` must cover at least one of the named scopes, or nothing activates.

**`--scope` in `pim activate --headless`**: pim requests exactly the scope you name, not the wider scope of your eligibility. Each `--scope` must be one of:

| Value | Named scope |
|---|---|
| ARM path (`/subscriptions/...`) | that path |
| Subscription GUID | `/subscriptions/<guid>` |
| ID of a management group you are eligible at | that management group |
| Exact display name of a scope you are eligible at | that scope |

- A partial name never activates. The command exits `1` and lists the exact candidates.
- A bare GUID always means a subscription. For a management group with a GUID as its ID, use the ARM path.
- A name shared by several scopes is an error. Use the ARM path.
- One `--scope` that matches nothing fails the whole command, and nothing activates.
- A resource group or resource needs an eligibility at its subscription or below. If only a management group eligibility could cover it, the command fails and names the subscription to use instead.
- A subscription that you reach through a management group has no name match. Get its GUID from `pim search`.

**`--scope` in `pim deactivate --headless`**: a subscription GUID or an ARM path matches active assignments at or under that path. A management group ID or path matches only assignments at that management group, not at the subscriptions in it. A path that names no subscription or management group, such as `/subscriptions`, matches nothing. Otherwise pim matches display names, by the same rule as `--role`.

**`--role` and `--scope` in the TUI**: a `--scope` value names a scope by the same table, and the wizard then skips to the options step with that scope as the target.

- A partial `--scope` name filters the role list and shows a notice. You pick the role, then the scope in the scope tree.
- A `--scope` that no role covers shows a notice, and the wizard goes no further with that scope.
- If several management groups grant the role, pick one in the list. The target stays the subscription you named.
- With `--yes`, a `--scope` that the headless rules refuse activates nothing. pim prints the error and exits `1`. A dashboard shortcut shows the same error on the dashboard.
- A favorite or recent entry uses its own role, scope, duration and justification, not the flags. The wizard asks for a field that the entry leaves blank.
- The scope tree follows the same rules. A resource group that only a management group eligibility could cover shows an error, and you pick its subscription instead.
- If Azure refuses a resource group, the wizard asks before it uses the whole subscription. `--yes` does not answer that question.

### 🚧 When Azure refuses a resource group

Azure can refuse an activation at a resource group, or at a resource in one. You often have no read access there before the role is active. If you can, activate `Reader` on the subscription first, and then retry the resource group. pim never retries at the subscription by itself.

- **Headless**: the command fails, names the refused scope and the subscription, and exits `1`. Add `--allow-widen` to activate at the whole subscription in that case. pim then prints `widened: requested <resource group>, activated at <subscription>` to stderr. If Azure did not activate the role at once, the line shows the outcome from the table above instead of `activated`.
- **TUI**: the wizard asks `Activate on the whole subscription <subscription>? y/N`. Only `y` activates. `n`, Enter, Esc or `q` mark the activation as failed; other keys are ignored.

Recent activations record the scope that pim activated.

## 🐚 Shell completions

```sh
# bash: add to ~/.bashrc (needs the bash-completion package)
source <(pim completion bash)

# zsh: add to ~/.zshrc, after compinit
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

pim uses your `az login` session, else your `Connect-AzAccount` session. It never writes a token to disk.

| Variable | Effect |
|---|---|
| `AZURE_TENANT_ID` | sign in to this tenant, not to the default tenant of the session |
| `PIM_ALLOW_DEVICE_LOGIN` | `true`, `1` or `yes` allows a device code sign-in when no session works |

## 🩺 Troubleshooting

- **`az` does not show the new access.** Run `az account list --refresh`. New access can take a few minutes.
- **The Azure error names `MfaRule`.** The role needs multifactor authentication. Sign in again with it (`az logout`, then `az login`), and retry.
- **The role needs a Conditional Access authentication context.** pim cannot start the extra sign-in that Azure then asks for. Activate the role in the Azure portal.
- **A group membership or a Microsoft Entra role is missing.** pim supports Azure resource roles only.
- **A `--scope` name is refused.** Only an exact name activates. Get the GUID from `pim search`.
- **`pim search` waits a long time for a management group.** Each group can take 45 seconds. Set a shorter limit, for example `PIM_MG_NODE_TIMEOUT=15s`.

## ⚙️ Configuration

pim keeps two files in its config directory. `--config-dir` sets another directory.

| Platform | Path |
|---|---|
| Linux | `$XDG_CONFIG_HOME/pim`, else `~/.config/pim` |
| macOS | `~/Library/Application Support/pim` |
| Windows | `%APPDATA%\pim` |

| File | Content |
|---|---|
| `config.toml` | your preferences and favorites |
| `state.toml` | recent justifications and activations; pim manages this file |

### ⭐ Favorites

1. Run `pim search <name> --output toml`. It prints one `[[favorites]]` block for each subscription and role.
2. Paste the blocks that you want into `config.toml`.
3. Set `duration`, `justification` and `key`. Do not change `schedule_id` or `eligibility_scope`.

```toml
[preferences]
default_duration = "2h"

[[favorites]]
label             = "Contributor @ my-subscription"
role              = "Contributor"
scope             = "/subscriptions/00000000-0000-0000-0000-000000000000"
schedule_id       = "/subscriptions/00000000-0000-0000-0000-000000000000/providers/Microsoft.Authorization/roleEligibilitySchedules/00000000-0000-0000-0000-000000000001"
duration          = "1h"
justification     = "Daily access"
key               = 1

# A role that you hold through a management group also has eligibility_scope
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

- `scope` is where pim activates the role. `schedule_id` names the eligibility that allows it.
- Give each favorite its own `label`. A new favorite with the label of an existing one replaces it, and pim deletes by label. An edit cannot take the label of another favorite.
- The dashboard key activates a favorite at once when `role`, `scope`, `duration` and `justification` are set. The result shows on the dashboard.
- For a favorite with a missing field, the dashboard key shows an error. Press `f` and select the favorite: the wizard then asks for the field.
- The favorites screen (`f`) rewrites `config.toml` when you save, and drops your comments.

### 🕐 Recent activations

Press `R` on the dashboard to see the last 10 activations that gave access. Press Enter on a row to open the wizard with the same role, scope, duration and justification. A request that waits for approval, or a role that was already active, is not in the list.

## 🛠️ Development

Build from source with [Go](https://go.dev/dl/) (version in `go.mod`) and [Task](https://taskfile.dev/): `task install`. [AGENTS.md](AGENTS.md) holds the conventions, the tasks and the release steps.

## ⚠️ Disclaimer

Use at your own risk. The author is not responsible for any impact caused by its usage.
AI tooling (GitHub Copilot) assisted with portions of the implementation, reviews, and documentation.
