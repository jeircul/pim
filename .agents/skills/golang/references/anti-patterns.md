# Anti-patterns

## Go

| Wrong | Right | Why |
|---|---|---|
| `*io.Reader` | `io.Reader` | an interface value already holds a reference |
| `fmt.Errorf("failed to decode roles: %w", err)` | `fmt.Errorf("decode roles: %w", err)` | wrapped errors repeat "failed to" |
| print the error and return it | return it | the caller prints it a second time |
| `roles, _ := client.GetEligibleRoles(ctx)` | check `err` | an empty list looks like "no roles" |
| `strings.Contains(err.Error(), "403")` | `errors.As(err, &apiErr)` | the text can change |
| `os.WriteFile` on `config.toml` or `state.toml` | `Store.SaveConfig`, `Store.SaveState` | the store writes a temporary file and renames it |
| `flag.StringVar` on the global flag set | add the flag to `newFlagSet` | the flag test checks help, README and completion |

An error may be dropped only when the result is cosmetic. Example: `RoleList.Init` ignores a failed load of active assignments, because they only add the "(active)" mark.

## Bubble Tea v2

| Wrong (v1 or slow) | Right |
|---|---|
| `View() string` on the root model | `View() tea.View` with `tea.NewView(content)` |
| `case tea.KeyMsg` | `case tea.KeyPressMsg` |
| `msg.String() == " "` | `msg.String() == "space"` |
| `tea.EnterAltScreen` in `Init` | `v.AltScreen = true` in the root `View` |
| `theme.Accent.Render("text")` | `lipgloss.NewStyle().Foreground(theme.Accent).Render("text")` |
| `styles.NewTheme` in `View` | build the theme once and store it on the model |

## Azure client

| Wrong | Right | Why |
|---|---|---|
| `GET https://graph.microsoft.com/v1.0/me` | `client.PrincipalID(ctx)` | the ARM token already holds the object ID |
| `&Client{cred: chain}` | `newClient(chain, nil)` | only `newClient` adds the token cache |
| fall back to `role.Scope` after a resolver error | show the error | the eligibility scope is wider than the named scope |
| `matches[0]` from several roles | `resolve.Resolve` | a list position does not identify a role |
| `ListAllSubscriptionsUnderMG` in a TUI path | `ListManagementGroupChildren` for one expanded node | a full walk can stall for minutes |

## Search

Never rebuild the relation between role and subscription from `SearchHit` fields:

```go
// WRONG: ManagementGroup is the physical parent, not the group that grants the role
if h.ManagementGroup == azure.ManagementGroupIDFromScope(role.Scope) { ... }

// RIGHT: recorded during the expansion
role, ok := subRoleMap[strings.ToLower(h.SubscriptionID)][strings.ToLower(roleName)]
```

The wrong form drops results when the eligibility is at an ancestor of the parent group. See `mg-search.md`.
