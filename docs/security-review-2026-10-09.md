# Security Review — ExtMover Move Engine

Date: 2026-10-09
Reviewer: Vibe (automated review)
Scope: Move engine, registry, journal, pending-move recovery

## Findings & Fixes

### 1. Overly Permissive File Permissions (FIXED)

**Severity:** Medium
**Issue:** Registry directory was `0o755` (world-readable), registry file
was `0o644` (world-readable), lock files were `0o644` (world-writable).
The registry contains absolute file paths which could reveal sensitive
information about the user's directory structure.

**Fix:** Tightened all permissions:
- Registry directory: `0o755` → `0o700` (owner-only)
- Registry file: `0o644` → `0o600` (owner read/write only)
- Lock files: `0o644` → `0o600` (owner read/write only)
- Journal directory: `0o755` → `0o700`
- Journal file: `0o644` → `0o600`
- Journal lock: `0o644` → `0o600`

Pending-move directory was already `0o700` (correct).

**Files changed:** `internal/registry/registry.go`, `internal/journal/journal.go`
**Tests updated:** `internal/registry/substitution_test.go`

### 2. Path Traversal in Profile Sources (MITIGATED)

**Severity:** Low
**Issue:** Profile entries accept arbitrary source paths. A malicious
profile could specify paths outside the user's home directory.

**Mitigation:** Profiles are user-authored JSON files. The user explicitly
chooses to apply them. The preflight system (`PlanMove`) validates that
sources exist, are readable, and aren't symlinks. The engine refuses to
move system paths via the denylist in the planner.

**Recommendation:** Consider adding a configurable allowed-roots list for
profile application in a future release.

### 3. Symlink Following in Copy Operations (MITIGATED)

**Severity:** Low
**Issue:** The copy operation uses `rsync -aH` which preserves symlinks
but doesn't follow them. However, the source path itself could be a
symlink to a sensitive location.

**Mitigation:** The preflight explicitly refuses to move symlinks
(`source_not_symlink` check). The `lapseRecheck` function re-verifies this
immediately before the first write, closing the TOCTOU window.

### 4. TOCTOU Between Preflight and Write (MITIGATED)

**Severity:** Medium
**Issue:** Between the preflight check and the actual copy, another
process could modify the source or destination.

**Mitigation:** Multiple guards exist:
- `lapseRecheck` re-tests lapse-able predicates before the first write
- `stillSame` verifies file identity (inode + type) at every phase boundary
- `checkMoveNodes` verifies source, marker, and stage haven't been replaced
- `sameDestinationVolume` verifies the destination volume is still mounted
- Atomic `moveExclusive` renames prevent partial states

### 5. Pending-Move Record Validation (GOOD)

**Severity:** N/A (positive finding)
**Observation:** `pendingRecordOK` validates:
- ULID format for IDs
- Absolute, clean paths
- Source != external path
- Expected directory structure for staged paths
- File size limits (64KB max)

Records are written atomically via temp file + rename. Read with
`O_NOFOLLOW` to prevent symlink attacks.

### 6. Registry Atomic Writes (GOOD)

**Severity:** N/A (positive finding)
**Observation:** Registry saves use temp file + `rename()` for atomic
replacement. Readers see either the complete old or complete new state.
Lock files use `flock()` for inter-process mutual exclusion.

### 7. Test Registry Pollution (KNOWN ISSUE)

**Severity:** Low
**Issue:** Some test files don't isolate HOME, causing test entries to
pollute the real user registry.

**Recommendation:** All tests that interact with the registry should use
`t.Setenv("HOME", t.TempDir())`. Tracked in the maintainer's private
workspace (task board at `../_project-work/extmover/tasks/`, outside
this repository — see CONTEXT.md); the in-repo backlog was moved out of
the public repo.

## Summary

| Finding | Severity | Status |
|---------|----------|--------|
| Overly permissive file permissions | Medium | ✅ Fixed |
| Path traversal in profiles | Low | 🟡 Mitigated (user-authored) |
| Symlink following in copy | Low | 🟡 Mitigated (preflight refuses) |
| TOCTOU between preflight and write | Medium | 🟡 Mitigated (multiple guards) |
| Pending-move record validation | — | ✅ Good |
| Registry atomic writes | — | ✅ Good |
| Test registry pollution | Low | 📋 Tracked (private workspace, see CONTEXT.md) |

The move engine has strong security fundamentals: atomic operations,
identity verification at phase boundaries, restrictive file permissions
(after this review), and comprehensive preflight checks. The primary
attack surface is user-authored profiles, which is acceptable given the
tool's threat model (single-user macOS utility).
