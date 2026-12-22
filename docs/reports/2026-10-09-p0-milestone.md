# P0 Milestone Report — Safe Core

Date: 2026-10-09
Status: Complete

## Implemented Features

### Shipped this session (4 ADRs, 5 commits)

| # | Feature | ADR | Commit | Tests |
|---|---------|-----|--------|-------|
| 1 | Cancellation (context.Context) | ADR-0001 | `092ed09` | 8 tests |
| 2 | Hash algorithm evaluation | ADR-0002 | `6b836d9` | benchmark |
| 3 | Structured streaming progress | ADR-0003 | `7f1d539` | 7 tests |
| 4 | Disk disconnection failure-injection | — | `8195468` | 7 tests |
| 5 | Filesystem limits detection | ADR-0004 | `c516f62` | 13 tests |

### Pre-existing (from upstream `origin/develop`)

- SHA-256 manifests with file count/type/size/xattr checks (`manifest.go`)
- Symlink/change detection via `compareManifests` (`manifest.go`)
- macOS metadata preservation via rsync `-aH --extended-attributes` (`mover.go`)
- Durable pending-move intent system with crash recovery (`pending_move.go`)
- Reclaim-after-verified-register with dual-manifest recheck (`reclaim.go`)
- Concurrency locks via flock on journal and registry (`journal.go`, `registry.go`)
- Recovery inspection via `InspectPendingMoves` (`pending_move.go`)
- Preflight checks: source exists/not-symlink/readable, destination free,
  volume identity/external/capacity (`plan.go`, 7 checks)
- Failure-injection: mid-op crashes via SIGKILL (`pending_move_test.go`),
  corrupt registry (`journal_test.go`, `transaction_test.go`),
  symlink replacement (`fidelity_test.go`)

## ADRs

| ADR | Title | Decision |
|-----|-------|----------|
| 0001 | Cancellation for Move/Restore/Undo | context.Context threaded through copy pipeline; checked at phase boundaries, not between atomic renames |
| 0002 | Hash Algorithm Evaluation | Keep SHA-256 (hardware-accelerated on Apple Silicon, 13-27% faster than BLAKE3); reject native copy (clonefile only works same-volume) |
| 0003 | Structured Streaming Progress | ProgressCallback with phase/byte/file counts alongside existing ProgressFn |
| 0004 | Surface Filesystem Limits | Non-blocking warnings for metadata that destination FS can't preserve (xattrs, ACLs, resource forks, sparse files, case conflicts, large files) |

## Test Results

```
$ go test ./...
ok  extmover/cmd/extmover       5.112s
ok  extmover/internal/contract  (cached)
ok  extmover/internal/disks     (cached)
ok  extmover/internal/journal   (cached)
ok  extmover/internal/mover     8.817s
ok  extmover/internal/planner   0.439s
ok  extmover/internal/registry  (cached)
ok  extmover/internal/scanner   (cached)
ok  extmover/internal/status    0.511s
ok  extmover/internal/ui        4.949s
```

All 10 packages pass. `go vet` clean. `go build` clean.

### Test counts by area (mover package)

- Cancellation: 8 tests (`cancel_test.go`)
- Structured progress: 7 tests (`progress_test.go`)
- Disk disconnection: 7 tests (`disconnect_test.go`)
- Filesystem limits: 13 tests (`fslimits_test.go`)
- Hash benchmark: 6 size classes (`hash_bench_test.go`)
- Pre-existing: fidelity, manifest, pending-move, reclaim, undo, verify,
  plan, drift, boundary-lapse, restore-mountpoint test files

## Risks & Deviations

1. **BLAKE3 not adopted**: Benchmarked 13-27% slower than SHA-256 on
   Apple Silicon due to ARMv8 Crypto Extensions. Dependency removed.
   Benchmark retained for re-evaluation.

2. **Native copy (clonefile) rejected**: Only works within the same APFS
   volume. Extmover's purpose is cross-volume relocation.

3. **Filesystem limits are warnings, not blocks**: The goal says "surface"
   not "prevent". Manifest verification catches actual metadata loss.
   Users are informed, not prevented.

4. **Remount repair requires /Volumes/ paths**: Synthetic test paths
   (non-/Volumes) cannot exercise the remount detection logic in Repair.
   This is by design — real remount scenarios always involve /Volumes/.

5. **Case-conflict and long-name tests skip on default macOS**: APFS is
   case-insensitive and limits names to 255 bytes. These tests validate
   the detection logic but skip on the default filesystem configuration.

6. **Local WIP abandoned**: ~3,800 lines of uncommitted work (ditto engine,
   SwiftUI views) was discarded in favor of upstream's more robust
   PendingMove/reclaim architecture. Decision made with user approval.

## Next Tasks (P1)

1. **App/preset discovery** — conservative detection of safe-to-relocate
   data (Xcode DerivedData, Homebrew cache, npm/pnpm/Cargo/Gradle caches,
   Ollama/LM Studio models, Docker data, Android SDK, Steam)
2. **JSON-capable scanner** — structured output for the planner scanner
3. **UUID-aware volume tracking** — improve remount repair for real
   /Volumes/ paths
4. **Versioned declarative profiles** — validate, plan, apply, export, diff
5. **Time Machine / backup exclusion warnings** — never call a symlink a backup
6. **Wire ProgressCallback into CLI/TUI** — surface structured progress

## Offload Comparison Update

| Capability | Offload | ExtMover (P0) |
|------------|---------|---------------|
| Move to external | ✅ | ✅ |
| Symlink-based | ✅ | ✅ |
| Verification | ❓ (opaque) | ✅ SHA-256 manifests |
| Crash recovery | ❓ | ✅ PendingMove intents |
| Cancellation | ❓ | ✅ context.Context |
| Metadata preservation | ❓ | ✅ rsync -aH -E + warnings |
| Filesystem limits | ❓ | ✅ Explicit warnings |
| Progress reporting | ✅ | ✅ Structured events |
| Open source | ❌ | ✅ MIT |
| No telemetry | ❓ | ✅ Zero network code |
| No subscription | ❌ | ✅ One-time free |
