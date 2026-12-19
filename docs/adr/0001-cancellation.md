# ADR-0001: Cancellation for Move, Restore, and Undo

Date: 2026-10-09
Status: Accepted

## Context

Long-running copy operations (multi-GB directory trees to external storage)
had no way to be cancelled. A user who started a move and wanted to abort
had to kill the process, which could leave staging directories and pending
move records behind. The scanner (`planner.Scan`) already accepted a
`context.Context`, but the core engine (`mover.Move`, `mover.Restore`,
`mover.Undo`) did not.

## Decision

Add a `Context context.Context` field to `MoveOptions`, `RestoreOptions`,
and `UndoOptions`. When nil, it defaults to `context.Background()` so
existing call sites remain valid without changes.

The context is threaded through the copy pipeline:

```
Move/Restore/Undo
  → copyPath(ctx, src, dst, isDir, progressFn)
    → rsyncDir(ctx, ...)   → exec.CommandContext(ctx, "rsync", ...)
    → dittoFile(ctx, ...)  → exec.CommandContext(ctx, "ditto", ...)
```

`exec.CommandContext` kills the child process when the context is cancelled,
so a mid-copy cancel terminates the rsync/ditto subprocess immediately.

Context is checked at phase boundaries — before the copy starts and after
it returns — but NOT between the atomic rename steps that publish the
verified copy. Once `moveExclusive(staged, dst)` has run, the external copy
is at its final path and the pending-move recovery system owns crash
recovery from that point. Checking ctx between renames would create a
half-completed state that the recovery system is not designed to distinguish
from a crash.

## Consequences

- Cancellation during the copy phase is clean: the subprocess is killed,
  the error propagates, and the existing deferred cleanup in `Move`
  (stage dir + marker dir) and error-path `os.RemoveAll(tmp)` in
  `Restore`/`Undo` remove partial copies.
- Cancellation after the copy is published (post-`moveExclusive`) is not
  intercepted; the operation completes or fails on its own terms, and the
  pending-move intent record provides recovery if the process dies.
- The `copyPath` package-level seam signature changes to include `ctx` as
  the first parameter. All test substitutes must be updated.
- `buildManifest` and `syncMoveTree` are not yet context-aware; they run
  to completion once started. Making them cancellable is a future
  refinement.
