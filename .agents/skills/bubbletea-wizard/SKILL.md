---
name: bubbletea-wizard
description: "Multi-step Bubble Tea v2 wizard patterns: step enum, key arbitration between sub-model and wizard, step skipping from CLI flags, a queue for repeated steps, back navigation, auto-submit and Silent mode. Use when building or modifying a multi-step TUI wizard with Bubble Tea v2."
---

# Multi-step wizard patterns

The example is the pim activation wizard in `internal/tui/activate/`. For Bubble Tea v2 basics, see the `golang` skill.

## Structure

| Step | Model | File | Ends with |
|---|---|---|---|
| `stepRoleList` | `RoleList` | `rolelist.go` | `RoleListDoneMsg`, or `RoleListResolvedMsg` when the filters name every target |
| `stepScopeTree` | `ScopeTree` | `scopetree.go` | `ScopeTreeDoneMsg` |
| `stepOptions` | `Options` | `options.go` | `OptionsDoneMsg` |
| `stepConfirm` | `Confirm` | `confirm.go` | `ConfirmDoneMsg` |

The wizard ends with `WizardDoneMsg`, `WizardFailedMsg` or `WizardCancelMsg`.

- `Wizard` holds one field for each step model. State that spans steps (`treeRoles`, `scopeQueue`, `items`) lives on `Wizard`.
- `New` builds only the first step. A `start*` function builds each later step when the wizard reaches it.
- `Deps` injects Azure I/O as functions, and the app layer binds the context in them. `Store` is the concrete `*state.Store`.

## Size

- `WithSize` copies the size to the wizard and to every step model, not only to the active one. Else a step that the user returns to has an old size.
- The parent calls `activate.New(...).WithSize(m.width, m.height)`, because the first `WindowSizeMsg` came before the wizard existed.
- A `start*` function that builds a step which needs the size copies `w.width` and `w.height` into it.
- `ScopeTree` treats height 0 as unknown and shows all rows.

## Key arbitration

`esc` and `q` mean "back" for the wizard, and are also input for a filter or text field. `Wizard.Update` therefore asks the active step first:

1. It passes the key to the step model.
2. It returns when the step gave a command, or when the step consumed the key.
3. Else it handles `esc` and `q` in `handleBack`.

A step reports a consumed key in one of two ways:

- **Read the filter state before the key.** `filterConsumes` serves the role list and the scope tree. It returns true for every key while the filter is open, and for `esc` while a filter is applied. The state after the key is not enough: `esc` has then already cleared the filter. Only an `esc` with no filter reaches `handleBack`.
- **Return a no-op command.** `Options` returns `func() tea.Msg { return nil }` while the justification field has focus.

A step with a text field also implements `Editing() bool`. `Wizard.Editing` passes it on, so the root model does not open the help on `?`.

## Skip steps

Each `start*` function decides whether its step is shown. `Update` never does.

- `startOptions` goes to the confirm step when the duration is valid and a justification is set. With `AutoSubmit`, an invalid duration ends the run with `WizardFailedMsg`.
- `startConfirm` emits `autoConfirmMsg` when `AutoSubmit` is set. The message keeps the submission inside the normal update loop.
- `handleAutoConfirm` does nothing on another step or after a submission, so a late message cannot submit twice.

### autoAdvance

`RoleList.autoAdvance` runs after the roles load.

**With scope filters** it calls `resolve.Resolve` with a nil management group lookup. The role comes from the exact `schedule_id`, else from the role name at `eligibility_scope`, else from the role name over all roles.

| Result | `AutoSubmit` | Interactive |
|---|---|---|
| targets | options or confirm | options or confirm |
| typed error | error state and `WizardFailedMsg`; nothing activates | notice; the list keeps the roles that a manual pick can take further |

- A manual pick resolves that role alone. When the scope name is partial or blank, the pick opens the scope tree with nothing selected.
- A role-load error with `AutoSubmit` also gives `WizardFailedMsg`.

**Without scope filters** it selects the role with the `schedule_id`, else the only role with the exact name:

- A subscription or management group role opens the scope tree.
- A resource group or resource role goes to the options. With `AutoSubmit` it is not selected, because no step would show the scope.

The target is always the scope that the user named or picked. Never replace a failed resolve with `role.Scope`, and never pick `matches[0]` from several roles.

## Repeat a step

The scope step runs once for each role in `scopeQueue`.

- `startNextScopeTree` always reads `scopeQueue[0]`.
- On `ScopeTreeDoneMsg` the wizard adds the items, removes the first entry, and starts the next tree or the options.
- When `resolvePicks` returns an error, the queue stays as it is and the tree shows the error as a notice.

## Back navigation

- From the options, `handleBack` rebuilds `scopeQueue` from `treeRoles`, because the forward pass consumed it. It also clears `items`.
- `treeRoles` is empty when the filters named the targets. Back then goes to the role list.
- Every message that leaves the role list resets `treeRoles` and `items`. Else a second pick adds a target to the first.
- Do not call `roleList.Init()` on the way back. It loads the roles again, and `autoAdvance` skips the list.
- After a submission, back does nothing: to leave would drop the results and allow a second submission.

## Confirm step

- All activations run in parallel. `finish` sends `ConfirmDoneMsg` when every item is done or failed.
- A `*azure.WidenRequiredError` puts the item in `asking`, and the step shows a y/N prompt. Only `y` activates at the wider scope. `AutoSubmit` never answers it.
- `asking` keeps the oldest refusal first, so a new one does not replace the prompt that the user reads.

## AutoSubmit, Silent and favoritePending

| Flag | Set by | Effect |
|---|---|---|
| `Deps.AutoSubmit` | `--yes`, or a dashboard key | submits without the confirm step |
| `Deps.Silent` | a dashboard key | shows a spinner, not the role list, while the roles load |
| `AppModel.favoritePending` | a dashboard key | returns to the dashboard with a notice; other runs quit with a summary |

- A dashboard key sets all three in `startWizard`. `--yes` sets only `AutoSubmit`, because the user watches the wizard.
- Clear `favoritePending` on `WizardDoneMsg`, `WizardFailedMsg` and `WizardCancelMsg`. Else the next manual run returns to the dashboard and does not quit.
