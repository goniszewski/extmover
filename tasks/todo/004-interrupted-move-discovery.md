# Make interrupted moves discoverable before registry commit

**Milestone A · merge gate for draft PR #3 against develop**

The pre-fix flow preserved the original at `<source>.pre-symlink-backup/original`
but moved it there before saving the registry. A process killed in that window
had not written a completed history event, and `repair --plan` enumerated
registry entries only. The existing integrity manifest has source and
destination paths, but not the volume UUID or the active transaction state.
An orphan manifest is not proof that either copy is authoritative.

## Scope of this increment

- Before publishing the verified destination or moving the source aside, persist a
  versioned pending-move record with the operation ID, source, reserved original
  and staging paths, destination, manifest ID, and expected volume UUID. Flush
  the record and directory before any irreversible action. Fail closed if it
  cannot be recorded.
- Add a read-only pending-move view to CLI repair inspection. Include records
  without a registry entry. Distinguish a missing or relocated volume from a missing copy at the
  expected mount. Observed paths are unverified, not proof of identity. An interrupted or inconsistent record must not offer automatic
  delete, overwrite, merge, or relink actions.
- Retire the record only after the outcome is known and synced. If interrupted
  during retirement, repeated inspection must be harmless. Keep the existing
  completed-operation history separate. Do not equate host fsync with a tested
  device-cache flush.
- Preserve the normal successful path: the verified move still reclaims space
  after registry commit and the final integrity check.

## Acceptance

- In a subprocess using a private scratch HOME and disposable data, kill after
  source rename but before link creation, after link creation but before registry
  save, and after registry save but before cleanup. On restart, the read-only CLI
  lists source, retained original, destination and expected UUID, regardless of
  whether the registry row exists. A second inspection changes neither copy nor
  transaction metadata. Also test a normal reclaim and restore.
- Run the same cuts against an isolated, blank APFS disk image on macOS, with
  native tools, recording the build, OS, filesystem and UUID. Use a separate
  disposable physical drive for unplug and remount at a different path; process
  kills and an APFS image do not validate device disconnection or power loss.
- Corrupt or conflicting state must be reported without concealing other
  pending records. Never run these tests against user data.

## Linux baseline, 2026-12-13

Ran a disposable subprocess fixture against the draft PR #3 tree
`552b8ed21baa6901ca5253289baf3330ee6d6a68` (remote head `1e11965`).
Go 1.24.11 on Linux amd64, synthetic regular-file copy and volume identity.
The child called the real move engine, with its registry seam sending SIGKILL
either at registry entry or in the registry's after-save callback. A newly
built CLI performed the restart inspection.

- Before registry save: exit 137, both copies byte-identical, source linked
  to destination, no registry file, and `repair --plan --json` returned
  an empty entries array.
- After registry save: exit 137, both copies byte-identical, registry entry
  present, and repair listed the synthetic UUID and backup container (not the
  nested original path).
- Repeated inspection gave the same content apart from the generated timestamp
  and did not change the file inventory or contents. This confirms a discovery
  gap on Linux; it does not demonstrate data loss, APFS semantics, or a physical
  disk failure.

## Native qualification still open

First use a uniquely named blank, read/write APFS disk image on a Mac.
Give the volume a unique name starting with `ExtMover-APFS-`. Use
synthetic source files and a disposable HOME for every command. Confirm the
stubbed Linux checks separately from the native test results. Confirm the
fixture shows up in `extmover disks --json`, and match its UUID and mount
point against `diskutil info`. Run `extmover move <fixture> --to <uuid>
--dry-run --json` before any move; stop if the image is not listed or the plan
refuses it. Run the normal move, verify and undo flow; check the original's
recovery marker is gone on success and the restored bytes and applicable
metadata match. Run the subprocess interruption cuts on APFS; observe the
repair plan twice after each kill. The test can use the image directly:
`EXTMOVER_TEST_APFS_VOLUME_UUID=<uuid> go test ./internal/mover -run '^TestInterruptedMoveIsDiscoverableWithoutRegistry$' -count=1 -v`.
The opt-in test uses native ditto for a disposable regular file and creates only
uniquely named test subdirectories; the separate normal flow should include a
directory, symlink, applicable ACLs/xattrs and sparse/resource-fork fixtures.
Record the candidate SHA, macOS build,
Go version, filesystem type and test-volume UUID.

A disk image does not validate physical unplug, real-drive remount behavior,
actual free-space reclamation on separate physical devices, or power loss.
Records are for inspection; automated rollback/replay and interruption before
copy verification are outside this increment. An unexpected kill may leave
an empty staging or recovery directory; do not clean it just to silence an
unresolved warning.

## Recovery-record implementation, 2026-12-17

Linux amd64, Go 1.24.11: `go test -race -count=1 ./...` and `go vet ./...`
passed. The full suite used GNU rsync with the Apple xattr flag translated
and a test-only ditto stand-in. The Linux CLI was built and run twice after
each of the three SIGKILL cuts. It reported the original and destination
paths and the expected UUID before and after the registry write; both copies
still matched. A successful move retires the record after reclaim. The
Apple Silicon CLI and mover test executable cross-compiled; neither was
run on macOS. The three APFS interruption cuts, native round trip and
physical-drive tests remain open.
