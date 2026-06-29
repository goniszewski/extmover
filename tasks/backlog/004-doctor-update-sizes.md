# `extmover doctor` — update size_bytes in registry

`doctor` currently reports OK/WARN/BROKEN but does not update `size_bytes` in the registry.

**Proposed change**
- After verifying each entry, re-measure `ExternalPath` with `du -sk`
- If measured size differs >5% from stored, update `SizeBytes` in registry and note the change in the report
- Save registry after the pass if any entries were updated

Touches: `cmd/extmover/main.go` doctor subcommand + `registry.go` (add `UpdateSize` or direct field mutation + `Save`).
