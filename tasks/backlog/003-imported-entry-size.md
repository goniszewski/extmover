# Populate size_bytes for imported entries

Imported entries show `0B` in the list because extmover didn't perform the move and never measured the external copy.

**Options**
- A) Run `du -sk` on `ExternalPath` at import time and store the result
- B) Run `extmover doctor` populates/updates `size_bytes` in the registry

Option A is simpler: add a `dirSize(c.ExternalPath)` call in `importer.go` when building the entry, tolerate errors (leave 0 on failure).
