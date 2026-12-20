# ExtMover Overhaul — Persistent Backlog

Last updated: 2026-10-09 (revision 2 — CI/CD, caching, man page, tech debt fixes)
Session: P0+P1 complete, P2 release engineering substantially complete

## Completed This Session

### P0 — Safe Core (ADRs 0001-0004)
- [x] Cancellation via context.Context (ADR-0001)
- [x] Hash algorithm evaluation: SHA-256 retained (ADR-0002)
- [x] Structured streaming progress events (ADR-0003)
- [x] Filesystem limits detection + warnings (ADR-0004)
- [x] Disk disconnection failure-injection tests

### P1 — Smart Relocation & Automation (ADRs 0005-0006, 0008)
- [x] App/preset discovery: 16 presets, native-config first (ADR-0005)
- [x] CLI `presets` command
- [x] Versioned declarative profiles: validate/plan/apply/export/diff (ADR-0006)
- [x] Opt-in monitoring & conflict-safe self-healing (ADR-0008)
- [x] CLI `monitor` command with watch mode
- [x] Cancellable, JSON-capable scanner (pre-existing, verified)
- [x] UUID-aware volume tracking + remount repair (pre-existing, verified)

### P1/P2 — Interfaces & Backup (ADR-0007)
- [x] Time Machine / backup safety warnings (ADR-0007)
- [x] Shell completion: bash, zsh, fish

## Remaining Backlog

### P2 — Release Engineering
- [x] **Universal binaries** — `make build-universal` (arm64+amd64 via lipo)
- [x] **SHA-256 checksums** — `make checksums` generates SHA256SUMS
- [x] **Homebrew formula** — `Formula/extmover.rb` (needs tap publication)
- [x] **Non-destructive uninstall** — `make uninstall`
- [x] **CI/CD pipeline** — `.github/workflows/ci.yml` (test, build, release)
- [x] **Man page** — `docs/extmover.1`, installed via `make install`
- [ ] **Code signing & notarization** — Apple Developer ID signing and
  Apple notarization for Gatekeeper compatibility. Requires Apple
  Developer account ($99/year). External business dependency.
- [ ] **Homebrew tap publication** — Formula exists but needs: (a) actual
  release tag, (b) real SHA-256 in formula, (c) tap repository published.

### P2 — Documentation
- [x] **README overhaul** — Updated with all new features and commands.
- [x] **Man page** — `docs/extmover.1` for Unix man system.
- [ ] **Security review** — Formal security audit of the move engine,
  especially the pending-move recovery paths.

### P3 — Future Enhancements
- [ ] **FSEvents-based monitoring** — Replace polling monitor with
  FSEvents for lower latency conflict detection. The monitor API is
  designed to allow this without breaking changes.
- [ ] **Native SwiftUI GUI** — Deferred until engine/API stabilizes.
  The contract package (`internal/contract`) provides the JSON API.
- [ ] **Parallel profile apply** — Execute independent profile entries
  concurrently with dependency ordering.
- [ ] **Time Machine status caching** — Cache tmutil results with TTL
  to reduce plan latency.
- [ ] **Preset size measurement** — Measure detected preset sizes to
  help users prioritize relocations.
- [ ] **Conflict auto-resolution** — Opt-in automatic resolution of
  simple conflicts (e.g., symlink-missing → recreate). Currently all
  resolution is manual.

### Known Issues / Technical Debt
- [x] **Backup warnings add tmutil latency** — Fixed: 30-second TTL cache
  in `internal/backup/backup.go` (`tmutilCacheTTL`). `InvalidateCache()`
  available for tests.
- [x] **`contains`/`findSubstr` in monitor_test.go** — Fixed: replaced
  with `strings.Contains`.
- [ ] **Test registry pollution** — Attempted package-level TestMain for
  HOME isolation but it conflicts with subprocess-based crash tests
  (`TestInterruptedMoveIsDiscoverableWithoutRegistry` spawns subprocesses
  that check `filepath.Base(HOME) == "isolated-home"`). Targeted per-test
  `t.Setenv("HOME", ...)` is the correct approach but requires modifying
  individual test functions in `fidelity_test.go` and `plan_test.go`.

## Key File References

| Component | Path |
|-----------|------|
| Move engine | `internal/mover/mover.go` |
| Manifest/verification | `internal/mover/manifest.go` |
| Pending-move recovery | `internal/mover/pending_move.go` |
| Reclaim logic | `internal/mover/reclaim.go` |
| Preflight planning | `internal/mover/plan.go` |
| Filesystem limits | `internal/mover/fslimits.go` |
| Structured progress | `internal/mover/progress.go` |
| Cancellation tests | `internal/mover/cancel_test.go` |
| Disconnect tests | `internal/mover/disconnect_test.go` |
| Presets | `internal/presets/presets.go` |
| Profiles | `internal/profiles/profiles.go` |
| Monitoring | `internal/monitor/monitor.go` |
| Backup warnings | `internal/backup/backup.go` |
| JSON contract | `internal/contract/contract.go` |
| CLI entry point | `cmd/extmover/main.go` |
| Shell completion | `cmd/extmover/completion.go` |
| ADRs | `docs/adr/0001-*.md` through `0008-*.md` |
| P0 report | `docs/reports/2026-10-09-p0-milestone.md` |
| P1 report | `docs/reports/2026-10-09-p1-milestone.md` |
| Homebrew formula | `Formula/extmover.rb` |
| Makefile | `Makefile` (build, universal, dist, uninstall targets) |
