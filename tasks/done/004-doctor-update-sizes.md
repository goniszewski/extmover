# `extmover doctor` — update size_bytes in registry

`doctor` currently reports OK/WARN/BROKEN but does not update `size_bytes` in the registry.

**Proposed change**
- After verifying each entry, re-measure `ExternalPath` with `du -sk`
- If measured size differs >5% from stored, update `SizeBytes` in registry and note the change in the report
- Save registry after the pass if any entries were updated

Touches: `cmd/extmover/main.go` doctor subcommand + `registry.go` (add `UpdateSize` or direct field mutation + `Save`).

## Resolution — DONE (verified 2026-12-22)

Implemented exactly as proposed at `cmd/extmover/main.go:2825-2861`
(comment references "Backlog 004"): doctor re-measures reachable external
copies via `measurePathSize`, updates `SizeBytes` on >5% drift through
`registry.Mutate`, skips offline/broken entries, and reports
"doctor: updated size_bytes for N entries." Full suite green.

Moved from backlog/ during task-board cleanup; the work predates the move.
