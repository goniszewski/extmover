# Autonomous hardening pass — 2026-12-22

**Branch:** `chore/autonomous-hardening-2026-12-22` (from develop `0218915`)
**Scope:** correctness, data safety, reliability, UX honesty, public-repo polish.

## Fixed (each with regression coverage)

1. **App restore/undo workflows were 100% broken** — the write seam sent
   `--progress-json` to `restore`/`undo`, which the CLI rejected; every
   restore and undo from the app failed with a usage error. CLI now
   accepts the flag for both and emits structured progress
   (`ac2a406`). Tests: `cmd/extmover/restore_undo_progress_test.go`.
2. **Restore symlink-target concern (security finding 1, CWE-345)** —
   Restore never verified the link still pointed at the recorded external
   copy; on a retargeted link it destroyed the foreign link and deleted
   the recorded copy. Now refuses before any write and re-validates after
   the copy (also catches a real file swapped in mid-copy), refuses on any
   operation marker, and `status.RestoreSafe` uses the same strict
   predicate so no UI advertises a refused restore (`056e451`). Tests:
   `internal/mover/restore_linktarget_test.go`,
   `internal/status/restore_safe_test.go`,
   `cmd/extmover/restore_linktarget_test.go`.
3. **TransferView advertised unimplemented modes (findings 2+3, CWE-440)**
   — `.move`/`.copy` silently executed move-and-link. Mode picker removed;
   the view offers exactly the CLI's operations with direction-aware,
   truthful copy; no silent fallbacks (ADR-0014). The unimplemented modes
   are tracked as future CLI features in
   `tasks/backlog/010-transfer-modes-plain-move-copy.md`.
4. **Stale suggestion sizes after quick move** — `presets.Detect()` now
   skips symlinked preset paths (a moved item leaves exactly such a link;
   measuring it reported ~0 bytes), and the app re-measures the dashboard
   after a successful move/restore/undo when sizes are on display
   (`b7d29a9` + app change). Tests: `internal/presets/presets_test.go`
   (new cases), `macos/Tests/PresetRemeasureTests.swift`.
5. **Multi-item transfer silently cancelled all but the last item** — the
   write seam cancels any in-flight write when a new one starts, so the
   confirmation sheet's loop no-op'd items 1..N-1. Items now run chained
   one at a time, stopping at the first failure with the remaining items
   never started (announced in the sheet copy).

## Deferred with evidence

- **CLIRunnerDualPipeTests hang (environmental).** Baseline on the clean
  tree: 296/296 Swift tests passed. After unrelated source changes, three
  consecutive runs (full suite twice, class in isolation once) hung at
  `testNonzeroExitSurfacesStderrThroughCliFailed` — the first test that
  spawns a real child — while the child script runs fine manually and no
  changed code touches process spawning. Consistent with a pending
  macOS permission prompt on the rebuilt (re-signed) test-host binary in
  this desktop session. Next step: re-run on a session where the test
  host binary is already approved, or investigate the spawn prompt;
  do not delete or weaken the test. Verified instead:
  `AppStateTests` (32) + new `PresetRemeasureTests` (2) pass with all
  changes compiled in; the app target builds clean.
- **FSEvents latency tests flake on this machine (environmental).**
  `TestWatcherSymlinkReplacementLatency` (and sibling latency tests in
  `internal/fsevents`) exceed their 1s budget in this session — and fail
  identically on the untouched baseline commit `0218915` run in a separate
  worktree (1.5s vs 1s budget), so this is machine/session conditions,
  not a regression from this pass. All other Go packages pass fresh
  (`-count=1`).
- **Physical-drive unplug/remount** (tasks/in-progress/004) — needs a
  disposable physical drive; not touched.
- **Finder Quick Action automated coverage** (tasks/todo/002) — manual
  verification kit; not automated in this pass.
- **Shell-quoting hygiene in `installFinderService`** (security review
  note) — no trust boundary crossed; optional hardening.
- **Plain move / tracked copy CLI modes** — see backlog 010; needs an ADR
  on registry semantics first.

## Pre-existing, not introduced here

- `gofmt -l` flags several untouched files (const/struct alignment):
  formatting drift between the repo's older gofmt and Go 1.27's; left
  as-is to avoid noise.
