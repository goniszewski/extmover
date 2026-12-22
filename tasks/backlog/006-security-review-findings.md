# Security review findings — 2026-12-22 (Sunfire depth scan)

Full-repository depth scan (strategy: depth v3): quick pass by the main
agent (22 files declared read) + 24 sub-agents reviewing all 93 eligible
files (22,822 lines; Go CLI, SwiftUI app, Finder service, CI). Result:
**0 critical, 0 high, 0 medium, 3 low.** No network surface exists;
every process spawn uses argument arrays (no shell); the move engine,
registry transactions, pending-move recovery and repair preflight all
held up under depth review.

Report artifacts (git-ignored, regenerate by re-running the scan):
`.sunfire/runs/20261222-124812-49359b/report.{md,html,sarif}`

## Findings

### 1. LOW — Restore never verifies the symlink target before deleting (CWE-345)
`internal/mover/mover.go:456` — `os.RemoveAll(e.ExternalPath)`

`Restore` checks only that `e.Source` is *some* symlink (mover.go:368-374);
it never compares `os.Readlink(e.Source)` to `e.ExternalPath`, and nothing
is re-validated after the minutes-long copy. Every sibling operation
refuses in exactly this state: `PlanUndo` (undo.go:146-150), `commitUndo`
re-validates under the registry lock (undo.go:372-383), and
`reclaimMovedOriginal` (reclaim.go:83-84). The tool itself classifies a
retargeted link as a conflict (`ConflictSymlinkRetargeted`), yet neither
the CLI (`runRestore`) nor the TUI `restoreSafe` gate (status.go:211)
stops a restore on one. Impact: on a retargeted link, restore destroys
the foreign link, installs data copied from the *recorded* external path,
and recursively deletes that external copy even though the managed link
no longer points there. For imported entries (no stored manifest) the
drift gate is warn-only. Fix direction: add the same Readlink-target
check Restore's siblings enforce, before `os.Remove(src)` and again
before the final `RemoveAll`.

### 2. LOW — TransferView `.move` mode: confirmed ≠ executed (CWE-440)
`macos/App/Views/TransferView.swift:434` — `state.runMove(source:path, diskUUID:diskUUID)`

The `.move` case shares its branch with `.moveAndLink`; `WriteCommand.move`
carries no mode, and the CLI always installs a symlink. The confirmation
sheet renders `TransferMode.move.description` ("Relocates the item
without leaving a symlink. The original path will be empty.") — semantics
the executed command does not implement.

### 3. LOW — TransferView `.copy` mode: confirmed ≠ executed (CWE-440)
`macos/App/Views/TransferView.swift:440` — `state.runMove(source:path, diskUUID:diskUUID)`

`.copy` maps to the same mutating move command; the comment at lines
438-439 admits the fallback ("Copy mode: move with keep semantics is not
directly supported by the CLI; fall back to move-and-link"). The user
confirms "Copies the item… The original stays in place." but the original
is relocated, replaced by a symlink, and deleted after verification.
Fix direction for 2+3: either implement the promised modes in the CLI
(`move --no-link`, `copy`) or remove/disable the mode picker options
until supported, so the confirmation sheet never promises what the
runner cannot do.

## Notes (reviewed, not findings)

- `installFinderService` interpolates `os.Executable()` unquoted into the
  generated workflow's zsh script (main.go:2937). Judge: user-controlled
  install path, no trust boundary crossed — shell-quoting hygiene only.
  Optional hardening: quote the path.
- `cliPathOverride` UserDefaults is read outside `#if DEBUG`
  (CLIRunner.swift). Same-user trust boundary; no privilege gain.
- CLI `import` auto-registers all scanned candidates (no per-item
  confirmation, unlike the TUI checkboxes). Scanner bounds targets to
  strict descendants of mounted external volumes; explicit user command.
