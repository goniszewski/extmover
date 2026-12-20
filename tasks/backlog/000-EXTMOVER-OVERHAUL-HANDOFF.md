# ExtMover Overhaul — Persistent Backlog

Last updated: 2026-10-09
Session: P0+P1 complete, P2 release engineering in progress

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
- [ ] **Code signing & notarization** — Apple Developer ID signing and
  Apple notarization for Gatekeeper compatibility. Requires Apple
  Developer account ($99/year). Not started.
- [ ] **Homebrew tap publication** — Formula exists at
  `Formula/extmover.rb` but needs: (a) actual release tag, (b) real
  SHA-256 in formula, (c) tap repository published.
- [ ] **CI/CD pipeline** — GitHub Actions for automated testing,
  universal binary builds, and release artifact generation on tag push.

### P2 — Documentation
- [ ] **README overhaul** — Update to reflect all new features
  (presets, profiles, monitor, backup warnings, completion).
- [ ] **Man page** — `extmover.1` for Unix man system.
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
- [ ] **Backup warnings add tmutil latency** — Each PlanMove calls
  tmutil. Consider caching with TTL (see P3 above).
- [ ] **Test registry pollution** — Test runs leave entries in the
  default registry location. Tests should use isolated HOME.
- [ ] **`contains`/`findSubstr` in monitor_test.go** — Should use
  `strings.Contains` instead of custom implementation.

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
