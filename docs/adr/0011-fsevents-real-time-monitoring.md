# ADR-0011: FSEvents-Based Real-Time Monitoring

Date: 2026-12-20
Status: Accepted

## Context

The monitor (`extmover monitor --watch`, `internal/monitor`) detected
symlink conflicts by polling the registry every 30 seconds. An app update
that replaces a managed symlink was therefore invisible for up to half a
minute, and volume mount/unmount changes were only noticed on the next
tick. The backlog called for native, event-driven detection with a
graceful fallback, without making FSEvents a core dependency of the Go
engine.

Two existing facts shaped the design:

- The SwiftUI app's `MountWatcher` was already event-driven
  (NSWorkspace `didMount`/`didUnmount`/`didRenameVolume` notifications,
  debounced in `AppState.requestRefresh()`); it never polled. The
  mount/unmount gap was on the Go/CLI side only.
- The release Makefile cross-compiles `GOARCH=amd64` with cgo disabled,
  so any cgo code must compile to a stub on those targets.

## Decision

Add `internal/fsevents`, an optional wrapper around the macOS FSEvents
API, and give `monitor.Monitor` a second, interchangeable backend.

### internal/fsevents

- **Platform split by build tag.** `darwin && cgo` files wrap the real
  API; a `!darwin || !cgo` stub returns `ErrUnavailable`. The package
  compiles everywhere, so importing it never breaks a build — including
  the cgo-less cross-compiled release binary.
- **Dispatch queue, no runloop.** Streams are scheduled with
  `FSEventStreamSetDispatchQueue` on a global queue, so no CFRunLoop
  management is needed. Callbacks fan out through one `//export`ed Go
  function that routes events to watchers by id via a `sync.Map` (a
  deleted id looks up as "not found" rather than panicking, so a late
  callback racing `Close` drops the event instead of crashing the host).
- **Canonicalized watch roots.** FSEvents neither resolves symlinked
  watch roots nor reports the symlinked spelling (`/var` →
  `/private/var`); `NewWatcher` resolves every path with
  `filepath.EvalSymlinks` first. Event paths are canonical.
- **File-level granularity, no defer.** Streams are created with
  `kFSEventStreamCreateFlagFileEvents | kFSEventStreamCreateFlagNoDefer`
  and a 100 ms latency, so a symlink replacement typically arrives in
  tens of milliseconds (measured: 12 ms in the wrapper test, 164 ms
  end-to-end through the monitor's debounce).
- **Best-effort delivery.** Events are dropped (and counted) rather than
  blocking dispatch threads when the consumer falls behind. Consumers
  rescan state on any event, so a drop costs a rescan, never correctness.

### monitor backend

- `monitor.Backend` (`polling` | `fsevents`); `New` always polls,
  `NewAuto` prefers FSEvents and reports the choice.
- Both backends share `ScanOnce`/`checkEntry` and the `Conflict` type —
  detection and resolution logic is identical; only the trigger differs.
- The FSEvents backend watches the **parent directories** of every
  entry's source and external path (FSEvents reports a replaced directory
  in its parent's stream) plus `/Volumes`, whose Mount/Unmount flags make
  disk changes rescan immediately. Missing roots (e.g. an external path
  on an unmounted disk) are skipped so one absent path cannot kill the
  stream; a later `/Volumes` event triggers a rebuild that picks it up.
- Events are debounced (150 ms) into one rescan per burst; the stream is
  rebuilt when the registry signature changes so entries added while
  watching are covered.
- **Graceful fallback.** If the stream cannot be created at `Start`,
  the monitor falls back to polling and `Backend()` reports it; the CLI
  banner prints the backend actually running. `--backend
  auto|polling|fsevents` selects explicitly; `fsevents` is refused with
  an error on platforms without it.

### Volume mount/unmount

No change was needed in the SwiftUI app: `MountWatcher` already delivers
NSWorkspace mount/unmount/rename notifications with no polling. The Go
side gains instant mount awareness by watching `/Volumes` (above), which
covers `extmover monitor --watch` and any future CLI consumer.

## Consequences

- Conflict detection latency drops from up to 30 s to well under 1 s
  (acceptance test: `TestEventLoopDetectsSymlinkReplacement` measures
  and asserts the 1 s budget; `TestWatcherSymlinkReplacementLatency`
  asserts it at the wrapper level).
- FSEvents remains optional: non-macOS platforms, cgo-less builds, and
  stream-creation failures all keep the polling behavior unchanged.
- The wrapper exposes raw event flags; interpretation stays in the
  monitor, keeping the cgo surface minimal and auditable.
- New tests: 6 in `internal/fsevents` (darwin+cgo), 7 in
  `internal/monitor` (backend selection, fallback, end-to-end latency,
  watch roots), 3 in `cmd/extmover` (backend flag handling).
