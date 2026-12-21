# Import Downloads/archives symlink — RESOLVED (no defect found)

Original report: the `~/Downloads/archives` symlink was not picked up by
`extmover import` because it points to `mac_mini_ext/Downloads-archive/` —
a sub-path, not a top-level volume root.

## Findings, 2026-12-21 (develop head 8169a46)

The premise does not hold on current develop: sub-path targets are matched
by design. `disks.IsUnderVolume` prefix-matches any strict descendant of a
mount point, and `scanner.Scan` refuses only links whose target IS the
mount point itself (added in e6b9c4a to stop convenience links to a whole
volume from becoming restorable entries). The behavior was already pinned
by `TestScanSkipsVolumeRootLinks` and `TestScanNormalizesRelativeRoots`
(trailing-slash descendant target).

The original miss therefore had a different cause (candidates: the volume
was not mounted/listed at scan time, the source was already registered, or
the link has since been replaced — `~/Downloads/archives` is now a real
directory, no longer a symlink).

## Verification performed

- End-to-end with a freshly built CLI under a disposable HOME, using the
  exact reported spelling — a link nested at `Downloads/archives` pointing
  at `/Volumes/mac_mini_ext/Downloads-archive/` (trailing slash):
  `extmover import` registered it, `extmover list` showed it OK (3.1GB,
  mac_mini_ext), `extmover doctor` reported OK. The user's volume was only
  read; all writes went to the disposable HOME, since removed.
- Added `TestScanFindsNestedSubPathLink` pinning the exact scenario
  (nested link, sub-path target with trailing slash, cleaned ExternalPath).

## Resolution

No scanner change needed. Closing as resolved; the new test keeps the
scenario pinned against regression.
