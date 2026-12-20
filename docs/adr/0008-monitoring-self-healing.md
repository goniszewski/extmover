# ADR-0008: Opt-In Monitoring & Conflict-Safe Self-Healing

Date: 2026-10-09
Status: Accepted

## Context

The P1 milestone requires "opt-in monitoring & conflict-safe self-healing
(preserve both sides if an app update replaces a symlink)." When an
application update writes new data to a path that extmover manages via
symlink, the symlink is replaced by real data. Without detection, the
external copy becomes orphaned and the user may not notice.

## Decision

Create an `internal/monitor` package that polls registered entries for
symlink health and detects conflicts. The monitor is strictly opt-in and
read-only — it never modifies files, symlinks, or the registry.

### Conflict types detected

| Type | Description |
|------|-------------|
| `symlink-replaced` | Source held a symlink, now holds a real file/dir (app update) |
| `symlink-retargeted` | Source is still a symlink but points elsewhere |
| `symlink-missing` | Source path no longer exists |
| `external-missing` | External copy is gone (disk offline or deleted) |
| `external-drift` | External content differs from stored manifest |

### Core principle: preserve both sides

When a symlink is replaced by real data, the resolution plan:
1. Moves the new data aside (to `.conflict-backup`)
2. Recreates the symlink
3. Has the user compare and merge manually
4. Removes the backup only after verifying the merge

**No step deletes data.** The monitor never auto-heals.

### Opt-in design

- `New()` creates a monitor with no side effects
- `ScanOnce()` performs a single read-only scan
- `Start(ctx)` begins polling in a goroutine (cancellable via context)
- Default interval: 30 seconds, configurable via `WithInterval`
- Polling-based; FSEvents can be added later without API changes

### CLI integration

- `extmover monitor` — one-time scan, reports conflicts with resolution plans
- `extmover monitor --watch` — continuous polling until Ctrl-C
- `extmover monitor --json` — JSON contract output
- Exit code 1 when conflicts are found, 0 when healthy

## Consequences

- Users can detect when apps replace managed symlinks.
- Resolution plans preserve both the app's new data and the external copy.
- The monitor is read-only — it cannot cause data loss.
- Polling is simple and reliable; FSEvents optimization is deferred.
- Exit code 1 on conflicts enables scripting and automation.
