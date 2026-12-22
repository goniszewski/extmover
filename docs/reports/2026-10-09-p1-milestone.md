# P1 Milestone Report — Smart Relocation & Automation

Date: 2026-10-09
Status: Substantially Complete

## Implemented Features

### Shipped this session (P1)

| # | Feature | ADR | Commit | Tests |
|---|---------|-----|--------|-------|
| 1 | App/preset discovery (16 presets) | ADR-0005 | `bc30be1` | 9 tests |
| 2 | CLI `presets` command | — | `0736dcc` | manual verify |
| 3 | Versioned declarative profiles | ADR-0006 | `28c6d3a` | 16 tests |
| 4 | Time Machine / backup warnings | ADR-0007 | `df3f52d` | 11 tests |

### Pre-existing (from upstream)

- **Cancellable scanner**: `planner.Scan(ctx, roots, opts)` with
  `context.Context` cancellation, SIGINT handling (exit 130)
- **JSON-capable scanner**: `extmover plan <root>... --json` outputs
  structured candidate data with JSON tags on all types
- **UUID-aware volume tracking**: `disks.FindByUUID`,
  `sameDestinationVolume` guard, volume identity checks in preflight
- **Remount repair**: `Repair(entry, currentMountPoint)` recomputes
  external paths after remount
- **Safe migration**: `reclaimMovedOriginal` checks volume presence
  before deleting originals; `sameDestinationVolumePath` seam tested
- **CLI JSON contract**: `internal/contract` with versioned envelopes
- **Exit codes**: Consistent 0/1/130 across all commands
- **Dry-run**: `move --dry-run`, `undo --dry-run`, `profile plan`
- **Compact TUI**: Bubble Tea-based terminal UI
- **Finder Quick Action**: `extmover service install|uninstall`

## ADRs (P1)

| ADR | Title | Decision |
|-----|-------|----------|
| 0005 | App/Preset Discovery | 16 conservative presets; prefer native config over symlinks; opt-in detection |
| 0006 | Versioned Declarative Profiles | JSON profiles with portable volume mappings (UUID/name); validate/plan/apply/export/diff |
| 0007 | Time Machine / Backup Safety | Symlink is not a backup; tmutil-based detection; non-blocking warnings in preflight |

## Test Results

```
$ go test ./...
ok  extmover/cmd/extmover       5.246s
ok  extmover/internal/backup    (cached)     — 11 tests
ok  extmover/internal/contract  (cached)
ok  extmover/internal/disks     (cached)
ok  extmover/internal/journal   (cached)
ok  extmover/internal/mover     9.261s
ok  extmover/internal/planner   0.307s
ok  extmover/internal/presets   (cached)     — 9 tests
ok  extmover/internal/profiles  (cached)     — 16 tests
ok  extmover/internal/registry  (cached)
ok  extmover/internal/scanner   (cached)
ok  extmover/internal/status    (cached)
ok  extmover/internal/ui        5.080s
```

All 13 packages pass. `go vet` clean. `go build` clean.

## Risks & Deviations

1. **Monitoring & self-healing not yet implemented**: The opt-in
   FSEvents/launchd monitor for conflict-safe self-healing remains.
   This is the largest remaining P1 item.

2. **Shell completion not yet added**: Bash/zsh/fish completion scripts
   for the CLI remain.

3. **Backup warnings add tmutil latency**: Each `PlanMove` call invokes
   `tmutil` for Time Machine detection. A `seamBackupWarnings` variable
   allows test injection, but production plans pay the tmutil cost.
   Future optimization: cache TM status with TTL.

4. **Profile apply is sequential**: `profile apply` executes moves one
   at a time. Parallel application with dependency ordering is a future
   enhancement.

5. **Preset detection is path-existence only**: `presets.Detect()` checks
   if paths exist but doesn't measure sizes or validate contents. Size
   measurement would help users prioritize.

## Next Tasks (P1/P2 remaining)

1. **Opt-in monitoring & self-healing** — FSEvents/launchd monitor that
   detects when an app replaces a symlink and offers conflict-safe repair
2. **Shell completion** — bash/zsh/fish completion scripts
3. **Homebrew formula** — distribution via Homebrew
4. **Universal binaries** — arm64 + amd64 builds
5. **Signing & notarization** — Apple developer signing
6. **SHA-256 checksums** — release artifact verification
7. **Non-destructive uninstall** — clean removal without data loss
8. **Native SwiftUI GUI** — deferred until engine/API stabilizes (correct)

## Offload Comparison Update

| Capability | Offload | ExtMover (P0+P1) |
|------------|---------|-------------------|
| Move to external | ✅ | ✅ |
| Symlink-based | ✅ | ✅ |
| Verification | ❓ (opaque) | ✅ SHA-256 manifests |
| Crash recovery | ❓ | ✅ PendingMove intents |
| Cancellation | ❓ | ✅ context.Context + SIGINT |
| Metadata preservation | ❓ | ✅ rsync -aH -E + FS limits warnings |
| Backup safety | ❓ | ✅ Time Machine warnings |
| Progress reporting | ✅ | ✅ Structured events |
| App/preset discovery | ✅ (curated) | ✅ 16 presets, native-config first |
| Declarative profiles | ❌ | ✅ validate/plan/apply/export/diff |
| Portable volume mapping | ❓ | ✅ UUID/name resolution |
| Open source | ❌ | ✅ MIT |
| No telemetry | ❓ | ✅ Zero network code |
| No subscription | ❌ | ✅ One-time free |
| Monitoring/self-healing | ✅ | 🟡 Planned |
