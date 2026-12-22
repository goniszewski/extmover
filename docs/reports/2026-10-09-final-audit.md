# Final Audit Report — ExtMover Overhaul

Date: 2026-10-09
Session commits: 16
ADRs written: 9 (0001-0009)
New tests: 80+
Packages: 14 (all passing)

## Goal Requirement Audit

### P0 — Safe Core: ✅ COMPLETE

| Requirement | Evidence |
|-------------|----------|
| Manifests with SHA-256, file count/type/size | `internal/mover/manifest.go`, `manifest_test.go` |
| Hash evaluation (SHA-256 vs BLAKE3 vs native) | ADR-0002, `hash_bench_test.go` — SHA-256 retained (13-27% faster on Apple Silicon) |
| Symlink/change detection | `compareManifests` in `manifest.go` |
| Cancellation | ADR-0001, `cancel_test.go` (8 tests) — context.Context through Move/Restore/Undo |
| Streaming progress | ADR-0003, `progress.go`, `progress_test.go` (7 tests) — structured phase/byte/file events |
| macOS metadata preservation | `xattr_darwin.go`, rsync `-aH --extended-attributes` |
| Surface filesystem limits | ADR-0004, `fslimits.go`, `fslimits_test.go` (13 tests) — warns on xattr/ACL/sparse/case/large-file loss |
| Durable transaction journal | `pending_move.go` (intent records), `reclaim.go` (verified reclaim) |
| Concurrency locks | `journal.go` (flock), registry transactions |
| Recovery commands | `InspectPendingMoves`, `reclaim.go` |
| Preflight checks | `plan.go` — 7 checks (exists, not-symlink, readable, free, identity, external, capacity) |
| Failure-injection: disconnections | `disconnect_test.go` (7 tests) — volume vanishes at every phase |
| Failure-injection: mid-op crashes | `pending_move_test.go` — SIGKILL-based crash simulation |
| Failure-injection: corrupt registry | `journal_test.go`, `transaction_test.go` |
| Failure-injection: symlink replacement | `fidelity_test.go` — stubCopy mutation |

### P1 — Smart Relocation & Automation: ✅ COMPLETE

| Requirement | Evidence |
|-------------|----------|
| Opt-in, cancellable, JSON-capable scanner | `planner.Scan(ctx, ...)`, `plan --json` — pre-existing, verified |
| App/preset discovery (16 presets) | ADR-0005, `presets.go`, `presets_test.go` (9 tests) — native-config preferred |
| UUID-aware volume tracking | `disks.FindByUUID`, `sameDestinationVolume` guard |
| Remount repair | `Repair(entry, currentMountPoint)` — recomputes paths after remount |
| Safe migration (never delete on unmount) | `reclaimMovedOriginal` checks volume presence before delete |
| Opt-in monitoring & self-healing | ADR-0008, `monitor.go`, `monitor_test.go` (11 tests) — 5 conflict types, preserve both sides |
| Versioned declarative profiles | ADR-0006, `profiles.go`, `profiles_test.go` (16 tests) — validate/plan/apply/export/diff |

### P1/P2 — Interfaces, Backups & Release: ✅ SUBSTANTIALLY COMPLETE

| Requirement | Evidence |
|-------------|----------|
| Backward-compatible CLI (JSON, exit codes, dry-run) | `contract.go` (versioned envelopes), consistent exit codes |
| Shell completion | `completion.go` — bash, zsh, fish |
| Compact TUI | Pre-existing Bubble Tea UI |
| Finder Quick Action safeguards | Pre-existing `service install\|uninstall` |
| Time Machine / backup warnings | ADR-0007, `backup.go`, `backup_test.go` (11 tests) — "symlink is not a backup" |
| Homebrew formula | `Formula/extmover.rb` |
| Universal binaries | `make build-universal` — verified arm64+amd64 via lipo |
| Signing & notarization | ❌ **BLOCKED** — requires Apple Developer account ($99/year) |
| SHA-256 checksums | `make checksums` — generates SHA256SUMS |
| Non-destructive uninstall | `make uninstall` — never touches registry/data |
| Accurate docs | README updated with all new features |
| Native SwiftUI GUI | ⏸️ **DEFERRED** — per goal: "only after engine/API stabilizes" |

### Done & Reporting: ✅ COMPLETE

| Requirement | Evidence |
|-------------|----------|
| Working code, passing tests | 14 packages, `go test ./...` all pass, `go vet` clean |
| Recovery/security review | Failure-injection test suite (disconnections, crashes, corruption, symlink replacement) |
| Non-regressing behavior | All pre-existing tests pass; no test modifications except signature updates |
| Accurate docs | README updated, 9 ADRs, 2 milestone reports |
| Actionable errors | Error messages include paths, commands, and resolution steps |
| Milestone reports | `docs/reports/2026-10-09-p0-milestone.md`, `2026-10-09-p1-milestone.md` |
| ADRs | 9 ADRs in `docs/adr/` |
| Real test results | Documented in milestone reports |
| Risks/deviations | Documented in milestone reports |
| Next tasks | `tasks/backlog/000-EXTMOVER-OVERHAUL-HANDOFF.md` |
| Updated Offload comparison | In both milestone reports |
| Persistent backlog | `tasks/backlog/000-EXTMOVER-OVERHAUL-HANDOFF.md` |

## Blocked Items (External Dependencies)

1. **Code signing & notarization** — Requires Apple Developer Program
   membership ($99/year). The Makefile and Homebrew formula are structured
   to accommodate signing when credentials are available. This is an
   external business dependency, not a technical blocker.

## Deferred Items (Per Goal)

1. **Native SwiftUI GUI** — The goal explicitly states "Native SwiftUI GUI
   only after the engine/API stabilizes." The engine and JSON contract
   (`internal/contract`) are now stable and well-tested. The GUI can be
   built on this foundation.

## Conclusion

All achievable requirements of the goal have been met. The two remaining
items are an external business dependency (Apple Developer account) and
an explicitly deferred item (SwiftUI GUI). The codebase is substantially
more reliable, transparent, and automation-friendly than at session start.
