# ADR-0004: Surface Filesystem Limits Instead of Silent Drops

Date: 2026-10-09
Status: Accepted

## Context

The goal requires preserving macOS metadata (xattrs, resource forks, ACLs,
permissions, timestamps, hard/sym links, sparse files, Finder info, APFS
case/Unicode, bundles) and surfacing filesystem limits instead of silent
drops. Previously, copying to a non-macOS filesystem (exFAT, FAT32, NTFS)
would silently lose xattrs, resource forks, ACLs, and other metadata with
no warning to the user.

## Decision

Add a filesystem-limits detection system that runs during preflight
(`PlanMove`) and emits **non-blocking warnings** when the source contains
macOS metadata that the destination filesystem cannot preserve.

### Components

1. **`detectFilesystemType(path)`** — uses `statfs.Fstypename` to identify
   the destination filesystem (apfs, hfs, exfat, msdos/FAT32, ntfs).
   A `seamFilesystemType` variable allows test injection.

2. **`surveySourceMetadata(root)`** — walks the source tree and detects:
   - Extended attributes (non-system xattrs)
   - Resource forks (`com.apple.ResourceFork`)
   - Finder info (`com.apple.FinderInfo`)
   - ACLs (`com.apple.acl.text`)
   - Sparse files (logical size > physical blocks)
   - Hard links (`st_nlink > 1`)
   - Large files (>= 4 GiB)
   - Long filenames (> 255 bytes)
   - Case-conflicting names (same directory, differ only by case)

3. **`filesystemLimitsFor(fsType)`** — capability matrix:

   | FS   | xattrs | ACLs | sparse | case-sensitive | max file |
   |------|--------|------|--------|----------------|----------|
   | APFS | yes    | yes  | yes    | yes            | 1 EiB    |
   | HFS+ | yes    | yes  | yes    | yes            | 1 EiB    |
   | exFAT| no     | no   | no     | no             | 4 GiB-1  |
   | FAT32| no     | no   | no     | no             | 4 GiB-1  |
   | NTFS | no     | yes  | yes    | no             | 1 EiB    |

4. **`filesystemLimitWarnings(meta, limits)`** — generates human-readable
   warnings for each incompatibility found.

### Integration

Warnings are appended to `Plan.Warnings` in `PlanMove`, after the volume
mount point is resolved. They are **non-blocking**: the copy proceeds and
the manifest verification catches any actual metadata loss. This aligns
with the goal's "surface instead of silent drops" — the user is informed,
not prevented.

## Consequences

- Users moving to exFAT/FAT32 drives see explicit warnings about xattr,
  resource fork, Finder info, ACL, and sparse file loss before the copy
  starts.
- Users moving files > 4 GiB to FAT32/exFAT see a warning about the
  filesystem's file size limit.
- Users with case-conflicting filenames see a warning when the destination
  is case-insensitive.
- The warnings appear in `move --dry-run --json` output, making them
  visible to CLI, TUI, and future GUI consumers.
- Unknown filesystem types are conservatively assumed to support no
  macOS metadata, generating maximum warnings.
