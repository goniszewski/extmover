# Security review findings — 2026-12-22 (Sunfire depth scan) — RESOLVED 2026-12-22

Full-repository depth scan (strategy: depth v3): quick pass by the main
agent (22 files declared read) + 24 sub-agents reviewing all 93 eligible
files (22,822 lines; Go CLI, SwiftUI app, Finder service, CI). Result:
**0 critical, 0 high, 0 medium, 3 low.** No network surface exists;
every process spawn uses argument arrays (no shell); the move engine,
registry transactions, pending-move recovery and repair preflight all
held up under depth review.

Report artifacts (git-ignored, regenerate by re-running the scan):
`.sunfire/runs/20261222-124812-49359b/report.{md,html,sarif}`

## Resolution status (hardening pass, branch chore/autonomous-hardening-2026-12-22)

### 1. LOW — Restore never verifies the symlink target before deleting (CWE-345) — FIXED

`internal/mover/mover.go` — fixed in commit `056e451`:

- New `ErrLinkRetargeted` + `requireRecordedLinkTarget`, checked before
  any write and re-validated after the copy, immediately before the
  symlink is removed (also catches a real file swapped in mid-copy,
  which the old blind `os.Remove` would have deleted).
- Restore now refuses on any operation marker at the entry's paths
  (restore's own staging path and undo's included), not just the
  pending-move marker.
- `status.Evaluate`: `RestoreSafe` now requires the strict
  recorded-link predicate, so the TUI, the app's Restore button, and
  the repair plan never advertise a restore the engine refuses.
- Regression tests: `internal/mover/restore_linktarget_test.go`,
  `internal/status/restore_safe_test.go`,
  `cmd/extmover/restore_linktarget_test.go`.

### 2. LOW — TransferView `.move` mode: confirmed ≠ executed (CWE-440) — FIXED

### 3. LOW — TransferView `.copy` mode: confirmed ≠ executed (CWE-440) — FIXED

`macos/App/Views/TransferView.swift` — fixed in the same hardening
pass: the mode picker is removed; the view offers exactly the operations
the CLI implements (move-and-link to a drive; restore, with the `--keep`
variant, to this Mac), with direction-aware copy that names the real
semantics. No silent fallbacks remain. Decision recorded in
`docs/adr/0014-transfer-view-modes-match-cli.md`; the unimplemented
modes (plain move without a link, tracked copy) are tracked as future
CLI features in `tasks/backlog/010-transfer-modes-plain-move-copy.md`.

### Related defect found and fixed in the same pass

The app's write seam sent `--progress-json` to `restore` and `undo`,
which the CLI rejected — every restore and undo started from the app
failed immediately with a usage error. The CLI now accepts the flag for
both commands and emits the mover's structured progress events
(commit `ac2a406`), which also makes the app's live progress UI real for
those operations.

## Notes (reviewed, not findings)

- `installFinderService` interpolates `os.Executable()` unquoted into the
  generated workflow's zsh script (main.go). Judge: user-controlled
  install path, no trust boundary crossed — shell-quoting hygiene only.
  Optional hardening: quote the path. (Deferred; not fixed in this pass.)
- `cliPathOverride` UserDefaults is read outside `#if DEBUG`
  (CLIRunner.swift). Same-user trust boundary; no privilege gain.
- CLI `import` auto-registers all scanned candidates (no per-item
  confirmation, unlike the TUI checkboxes). Scanner bounds targets to
  strict descendants of mounted external volumes; explicit user command.
