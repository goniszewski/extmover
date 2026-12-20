# ADR-0007: Time Machine / Backup Safety Warnings

Date: 2026-10-09
Status: Accepted

## Context

The P1/P2 milestone requires "Time Machine / backup exclusion warnings
(never call a symlink a backup)." When data is relocated to an external
drive via symlink, Time Machine backing up the internal drive captures
only the symlink — not the data. If the external drive is not itself
backed up, the data has no backup at all. Users may not realize this.

## Decision

Create an `internal/backup` package that detects Time Machine
configuration and generates backup-safety warnings. Integrate warnings
into the preflight plan (`PlanMove`) as non-blocking advisories.

### Core principle

**A symlink is not a backup.** Every plan includes this reminder,
regardless of Time Machine configuration.

### Detection

Uses `tmutil` to probe:
- Whether Time Machine is configured (`tmutil info`)
- Configured backup destinations (`tmutil destinationinfo`)
- Whether specific paths are excluded (`tmutil isexcluded <path>`)

All `tmutil` calls go through `seamTmutil` for test injection. The mover
package accesses backup warnings through `seamBackupWarnings`, also
injectable.

### Warning levels

| Scenario | Severity | Message |
|----------|----------|---------|
| Always | info | "The symlink at the source is not a backup..." |
| TM not configured | warning | "Time Machine is not configured. The data... has no backup." |
| External path excluded | warning | "The external path is excluded from Time Machine..." |
| Volume root excluded | warning | "The external volume /Volumes/X is excluded..." |
| TM enabled, path included | info | "Ensure the external drive is included in Time Machine backups..." |

### Integration

Warnings are appended to `Plan.Warnings` in `PlanMove`, prefixed with
"backup: ". They appear in `move --dry-run --json` output and CLI plan
display. Non-blocking: the move proceeds; the user is informed.

### What this package does NOT do

- Does not modify Time Machine settings
- Does not add or remove exclusions
- Does not designate backup destinations
- Does not perform backups

It only informs. The user remains in control of their backup strategy.

## Consequences

- Users see backup-safety warnings before every move.
- Users with Time Machine configured but external drives excluded get
  specific, actionable warnings.
- Users without Time Machine are warned that relocated data has no backup.
- The `ExclusionAdvice()` function provides step-by-step instructions for
  ensuring external drives are backed up.
- All tmutil interaction is behind seams for test isolation.
