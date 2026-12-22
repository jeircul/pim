---
name: golang
description: >
  Go coding conventions for the pim project, an Azure PIM TUI CLI.
  Use when writing, reviewing, or fixing Go code, or writing tests.
tags: [go, bubbletea, azure, tui, pim]
version: "1.0"
---

# Go conventions for pim

`AGENTS.md` holds the project rules, the layout, the workflow and the Azure quirks. This file adds the Go style.

| Read | For |
|---|---|
| `references/patterns.md` | Bubble Tea v2, theme, dependency injection, state, tests |
| `references/anti-patterns.md` | wrong and right, side by side |
| `references/azure-pim-api.md` | endpoints, request bodies, status values, observed refusals |
| `references/mg-search.md` | management group expansion and `pim search` output |

## Code style

- No mutable globals. Pass dependencies as parameters or struct fields.
- Imports: stdlib first, then external modules, then `github.com/jeircul/pim/internal/...`.
- Single-letter receivers that match the type: `c *Client`, `m AppModel`, `s *Store`.
- Initialisms stay uppercase: `URL`, `ID`, `PIM`, `API`.
- Keep closures short. Extract logic that needs its own test.
- Prefer `slices`, `cmp`, `strings.Lines`, `strings.SplitSeq` and `wg.Go` over hand-written loops.

## Errors

- Wrap with a noun phrase, lowercase, no trailing period: `fmt.Errorf("decode roles: %w", err)`.
- Handle an error once: return it or print it, never both.
- A caller that must react gets a typed error: `*azure.APIError`, `*azure.WidenRequiredError`, or one from `internal/resolve/errors.go`.

## Interfaces

- Define an interface in the package that consumes it, for example `headless.ClientAPI`.
- Add a compile-time check: `var _ ClientAPI = (*azure.Client)(nil)`.

## Concurrency

- Every goroutine has a clear end: a `WaitGroup`, an `errgroup`, or a context.
- Channel size is 0 or 1. The exceptions are a semaphore and a fan-in with a known number of sends.
- Copy slices and maps at API boundaries, as `Store.Favorites` does.

## Azure client

```go
func NewClient(version string) (*Client, error)
func (c *Client) PrincipalID(ctx context.Context) (string, error)
func (c *Client) GetEligibleRoles(ctx context.Context) ([]Role, error)
func (c *Client) GetActiveAssignments(ctx context.Context) ([]ActiveAssignment, error)
func (c *Client) ActivateRole(ctx context.Context, role Role, principalID, justification string, minutes int, targetScope string) (Outcome, error)
func (c *Client) DeactivateRole(ctx context.Context, assignment ActiveAssignment, principalID string) (*ScheduleResponse, error)
func (c *Client) ListManagementGroupChildren(ctx context.Context, mgID string) ([]ManagementGroup, []Subscription, error)
func (c *Client) ListEligibleResourceGroups(ctx context.Context, subscriptionID string) ([]ResourceGroup, error)
func (c *Client) ListAllSubscriptionsUnderMG(ctx context.Context, mgID string) (subs []Subscription, parents map[string]string, warnings []string, err error) // headless only
```

## Tests

- Stdlib only. Use table-driven tests with `t.Run`, `t.Context()` and `t.TempDir()`.
- A failure message names the input, the result and the expected value: `t.Errorf("fn(%q) = %q, want %q", in, got, want)`.
- `task test` runs `go test -race ./...`.

## Lint (optional)

`scripts/golangci-lint.yml` is a golangci-lint config. CI does not run it.
