# ADR-0010: Native SwiftUI GUI — Write Operations

Date: 2026-10-09
Status: Accepted

## Context

The goal explicitly defers the native SwiftUI GUI until "the engine/API
stabilizes." The engine and JSON contract are now stable (P0/P1 complete,
9 ADRs, 80+ tests). The existing macOS app (`macos/`) is a read-only
AppKit + SwiftUI shell that renders the CLI's JSON read models. This ADR
documents the addition of write operations (move, restore, repair, undo)
to the GUI.

## Decision

Extend the existing native app with write operations, following the same
security-conscious patterns already established for read-only diagnostics.

### Architecture principles (unchanged)

1. **The CLI child process is the only writer.** The app never touches
   the registry, filesystem, or journal directly. Every operation shells
   out to the bundled CLI.
2. **Allowlist by construction.** `WriteCommand` is a closed enum — only
   move, restore, repair, undo can be expressed. No caller-supplied verb
   or flag. Flag-shaped arguments are refused before spawn.
3. **Explicit confirmation required.** Every write operation requires
   user confirmation in a dialog before the runner is invoked. The app
   never runs write commands implicitly (never on refresh, selection, or
   mount events).
4. **Bounded execution.** Write commands use the same `DiagnosticRunner`
   machinery: timeout, output caps, cancellation, owned-child TERM/KILL.
5. **Request identity guards.** Late answers from superseded or cancelled
   operations are dropped.

### CLI changes

- `restore --json` — new flag; outputs `restorePayload` v1 envelope
- `repair <source> --json` (mutating form) — new JSON output;
  `repairApplyPayload` v1 envelope, distinct from the read-only
  `repair --plan` payload

### Swift additions

| File | Purpose |
|------|---------|
| `CLIRunner.swift` | `WriteCommand` enum (allowlist); refactored `DiagnosticRunner` to share process machinery via `runArguments()` |
| `WriteContract.swift` | `MoveReport`, `RestoreReport`, `RepairApplyReport`, `UndoReport` with strict decoding |
| `AppState+Writes.swift` | `WritePhase`, `WriteResult`, `WriteFailure`, `WriteRunning` protocol, AppState extension with `runMove`/`runRestore`/`runRepair`/`runUndo` |
| `WriteOperationsView.swift` | `MoveSheet`, `RestoreConfirmationDialog`, `RepairConfirmationDialog`, `UndoConfirmationDialog`, `WriteResultDialog`, `WriteOperationButtons` |
| `AppState.swift` | Write state properties; `bootstrap()` configures write runner |
| `ManagerView.swift` | `WriteOperationButtons` in toolbar |

### Safety gates

- **Contract handshake**: write controls disabled until `version --json`
  passes (same as read-only surfaces)
- **Entry safety flags**: Restore button disabled unless `restoreSafe`;
  Repair button disabled unless `repairSafe` (from `status --json`)
- **Disk availability**: Move button disabled when no external disks
  mounted
- **Dry-run disambiguation**: `RepairApplyReport.succeeded` refuses
  envelopes carrying `dry_run: true` (the read-only plan form)
- **Automatic refresh**: successful writes trigger `refresh()` so the UI
  reflects the new registry state

## Consequences

- Users can move, restore, repair, and undo from the native GUI.
- All operations go through the same verified CLI engine — no logic
  duplication between CLI and GUI.
- The allowlist pattern prevents argument injection.
- Confirmation dialogs prevent accidental data movement.
- The app remains a thin shell; the Go engine owns all business logic.
