# ADR-0012: Opt-In Automatic Resolution of Simple Conflicts

Date: 2026-12-21
Status: Accepted

## Context

The monitor detects five conflict types (symlink-replaced,
symlink-retargeted, symlink-missing, external-missing, external-drift),
but every resolution was manual: the user had to run `extmover repair
--plan`, read the plan, and then `extmover repair <source>`. For the most
common benign case — an app or cleanup tool deleted the symlink while the
external copy is intact — this turned a one-command fix into a
read-then-act ritual, and left entries broken for as long as the user
did not notice.

Automatic resolution is dangerous in this domain: most conflict types
involve data that a machine cannot safely adjudicate (new data at the
source, a retargeted link, a missing or drifted external copy). Task 004
established the governing principle for interrupted moves: an
interrupted or inconsistent record must not offer automatic delete,
overwrite, merge, or relink actions.

## Decision

Add opt-in automatic resolution, scoped to exactly one conflict type:
**symlink-missing**. Recreating a missing symlink overwrites nothing, so
it is the only conflict whose fix is unambiguous and non-destructive.

- `extmover monitor --auto-resolve` (one-shot and `--watch`) applies the
  fix to symlink-missing conflicts as they are detected. Every other
  conflict type is reported and left for manual resolution, and a
  symlink-missing the guarded path refuses stays visible.
- The fix goes through a new shared package, `internal/repair`, which
  both `extmover repair <source>` and the monitor's auto-resolve call.
  `repair.Apply` re-evaluates the live state inside the registry
  transaction (the same fresh preflight the manual command always had),
  refuses when a pending-move record exists for the source — the record,
  not the local marker directory, is the authority on an interrupted
  move — and delegates the filesystem change to `mover.Repair`, whose own
  guards (real file at the source, offline disk, missing external copy,
  pending-move marker) remain in force. Defense in depth: the conflict
  type gate, the preflight, and the mover guards all must pass.
- Each automatic resolution is journaled as a `repair` event, exactly
  like a manual repair, so the activity feed and history show what the
  machine did.
- In `--json` mode, human-oriented notices go to stderr so stdout remains
  a clean sequence of contract envelopes.

## Consequences

- Users who want hands-off healing of deleted symlinks get it by passing
  one flag; everyone else sees no behavior change.
- The manual repair command and automatic resolution can never drift
  apart in their safety checks, because they share one implementation.
- Conflict types that involve user data (replaced, retargeted,
  external-missing, external-drift) remain manual by design; widening
  the auto-resolved set requires a new ADR.
