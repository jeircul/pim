# Patterns

The code is the source for full listings. This file says which pattern to use, and where to find it.

## Bubble Tea v2

- `Update` returns the changed copy and the next command. `View` has no side effects.
- Only the root `AppModel` (`internal/tui/app.go`) returns a `tea.View`. It sets `AltScreen` and `WindowTitle`. Screens return a `string`.
- Every blocking call runs in a `tea.Cmd`, and its result returns as a message type of the same package.

```go
func (m Model) Init() tea.Cmd {
	return tea.Batch(m.spinner.Init(), func() tea.Msg {
		active, err := m.loadFunc()
		return loadMsg{active: active, err: err}
	})
}
```

### Navigation

- A screen never changes `AppModel.screen`. It sends a message: `DoneMsg`, `CancelMsg` or `ActivateMsg`.
- `AppModel.Update` handles these messages before it passes the rest to the active screen.
- `ctrl+c` quits and `?` toggles the help on every screen. Other global shortcuts work on the dashboard only. Every other screen owns its keys, `esc` and `q` included.
- A screen with a text field implements `Editing() bool`, so `?` goes to the field and does not open the help.

### Parallel load

- Two results where one is optional: a buffered `done` channel, as in `RoleList.Init`.
- Results that are all required: `errgroup`, as in `AppModel.startStatus`.

### Theme

`styles.NewTheme(isDark)` builds every style. `Accent`, `Muted`, `Danger` and `Success` are `color.Color` values, not styles. A screen gets the theme in its constructor.

`AppModel.Init` asks the terminal for its background color, and the theme is dark until the answer comes. `AppModel.withTheme` then calls `WithTheme` on every screen. A new screen, wizard step or spinner needs a line there.

## Dependency injection

Screens do not hold an `*azure.Client`. They get functions, and the root model binds the client, the context and a timeout for each call:

```go
LoadRoles: func() ([]azure.Role, error) {
	callCtx, callCancel := context.WithTimeout(ctx, 60*time.Second)
	defer callCancel()
	return client.GetEligibleRoles(callCtx)
},
```

Headless mode uses the `ClientAPI` interface (`internal/headless/run.go`) for the same purpose.

## Exit code

- `main` prints an error to stderr and exits 1.
- `tui.Run` prints the summary to stdout. It returns `ErrSilent` when the summary already names the failures, so `main` exits 1 and prints nothing.
- Library code never calls `os.Exit`.

## State

- `state.New("")` opens the platform config directory; a path overrides it.
- Read through the methods (`Favorites`, `DefaultDuration`, `RecentActivations`): they lock and return copies.
- `AddRecentActivation` and `AddRecentJustification` change memory only. Call `SaveState` after them.
- Use `omitempty` for a TOML field that most entries do not have, for example `schedule_id`.

## Scope matching

Extend `internal/resolve` for a new matching rule. Never add one in a caller.

```go
targets, err := resolve.Resolve(ctx, roles, resolve.Request{
	Roles: roleFilter, Scopes: scopeFilter, ScheduleID: scheduleID,
}, lookup) // nil lookup in the TUI
```

A typed error means that there is no target. Show the error, and activate nothing.

## Completion scripts

A new flag needs a line in `newFlagSet`, in `helpText`, in the README Flags section and in each script of `internal/completion/completion.go`. GoReleaser generates the packaged scripts with `pim completion <shell>`.

## Tests

Send a key to a model:

```go
m, cmd := m.Update(tea.KeyPressMsg{Code: 'q', Text: "q"})
m, cmd = m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
```

- `internal/tui/activate/wizard_test.go` drives a whole wizard without a terminal, and records each `Activate` call.
- `internal/azure/client_test.go` replaces the transport: `newClient(cred, roundTripper)`.
- `internal/headless/search_test.go` has `searchMock` for `ClientAPI`.
