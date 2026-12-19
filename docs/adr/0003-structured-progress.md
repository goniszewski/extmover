# ADR-0003: Structured Streaming Progress Events

Date: 2026-10-09
Status: Accepted

## Context

The goal requires "streaming progress" for long-running copy operations.
The existing mechanism (`ProgressFn func(line string)`) passes raw rsync
output lines to callers. This works for the CLI (print lines) but forces
TUI and future GUI consumers to parse human-readable rsync output to
extract byte counts, file counts, and phase information.

## Decision

Add a `ProgressCallback func(ProgressEvent)` field to `MoveOptions`,
`RestoreOptions`, and `UndoOptions`. It supplements — never replaces —
the existing `ProgressFn` for backward compatibility.

`ProgressEvent` carries structured data:

```go
type ProgressEvent struct {
    Phase       ProgressPhase  // preflight, manifest, copy, verify, publish, register, reclaim, completed
    BytesDone   int64
    BytesTotal  int64
    FilesDone   int64
    FilesTotal  int64
    CurrentFile string
    Message     string
}
```

Events are emitted at phase boundaries from Go code (not parsed from
rsync output). Byte and file totals are computed from the source manifest,
which is already built before the copy starts. This means totals are
accurate and known before the copy begins, enabling determinate progress
bars.

A `progressEmitter` type dispatches to both callbacks simultaneously.
The raw-line callback receives `Event.Message` when non-empty, preserving
existing CLI/TUI behavior.

A `parseRsyncProgressLine` helper is provided for consumers that want to
extract byte counts from raw rsync `--progress` output (openrsync 2.6.9
format), but the engine itself does not depend on parsing rsync output
for structured events.

## Consequences

- CLI, TUI, and future GUI can render phase-aware progress bars with
  accurate totals without parsing rsync output.
- Existing `ProgressFn` call sites are unaffected.
- `ProgressCallback` is nil by default; nil callbacks are safe (no-op).
- The `parseRsyncProgressLine` helper handles openrsync 2.6.9's
  thousands-separator format (e.g. `1,234 45%`).
- Within-copy byte-level progress still depends on rsync's output; the
  structured events provide phase-level and total-level progress. Fine-
  grained byte progress within the copy phase is a future refinement.
