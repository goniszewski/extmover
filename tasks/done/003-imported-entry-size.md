# Populate size_bytes for imported entries

Imported entries show `0B` in the list because extmover didn't perform the move and never measured the external copy.

**Options**
- A) Run `du -sk` on `ExternalPath` at import time and store the result
- B) Run `extmover doctor` populates/updates `size_bytes` in the registry

Option A is simpler: add a `dirSize(c.ExternalPath)` call in `importer.go` when building the entry, tolerate errors (leave 0 on failure).

## Resolution — DONE (verified 2026-12-22)

Option A implemented: `cmd/extmover/main.go:1920` sets
`SizeBytes: measurePathSize(c.ExternalPath)` when building imported
entries (import logic lives in main.go, not a separate importer package).
Errors tolerated (0 on failure). Full suite green.

Moved from backlog/ during task-board cleanup; the work predates the move.
