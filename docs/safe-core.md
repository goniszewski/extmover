# ExtMover safe core: audit and implementation gate

Baseline: `ff5b399`. GitHub main history: initial Go TUI, README/MIT,
then private-repo CI policy. Architecture: Bubble Tea and the command-line
entry point both call mover and disks but independently load and save the
registry. The scanner imports existing /Volumes links; it does not rank
relocation candidates. UUID discovery, remount repair, a basic doctor,
JSON list/disks, and a Finder Quick Action already exist. The original
tests cover registry serialization; the backlog already asks for mover
integration tests, disk parser tests, and native TUI/Finder smoke tests.

## Safety findings at baseline
- Move and restore can discard originals based on approximate allocated
  bytes (not data); restore also ignores measurement errors.
- Predictable backup/temp names can collide with existing user data.
  Failure cleanup may delete a destination the process does not own.
- Restore accepts an arbitrary symlink; repair can remove a real file
  and treats a reachable old target as proof the link and volume are good.
- Filesystem changes happen before registry writes. The registry uses a
  fixed temp name, no write lock, and no explicit durability barrier.
  A stale TUI snapshot can overwrite someone else's changes.
- Volume paths are not proof of identity. Check the expected UUID before
  committing or cleaning up; an unmounted volume is not missing data.
- rsync -aH and ditto exit status alone do not prove macOS metadata
  preservation; packaged rsync versions and flag support vary.

## ADR 001: copy, verify, then commit
Keep the shared Go engine and MIT license. Keep copy backend, manifest,
path policy, transaction coordinator and registry distinct. Use Go's
standard SHA-256 for read-back (no CGO, external checksum executable or
new hash dependency); reconsider BLAKE3 only against measured bottlenecks.
A manifest is independent of the copy backend. Compare path names/types,
file sizes and digests, symlink literals, mode, owner/group, modification
time and hard-link topology. Re-read the source and reject changes before
mutating the original. This detects observed changes; it is not snapshot
isolation. Quit applications before moving their data.
Use same-filesystem staging and never point a managed link to an
unverified copy. Do not equate cryptographic data checks with verification
of ACLs, xattrs or sparse allocation. Retain recovery copies until those
checks and transaction cleanup are proven. No weaker size-only mode.

Candidate Darwin adapter: evaluate Apple's ditto and copyfile APIs using
fixtures, not assumptions. Apple's copyfile API exposes separate flags
for stat information, extended attributes, ACLs and sparse data.
- https://github.com/apple-oss-distributions/copyfile/blob/main/copyfile.3
- https://developer.apple.com/documentation/foundation/about-apple-file-system

## Ordered gates for milestone A
1. Manifest and transfer integration: same-length corruption, mutated
   source, missing/extra paths, altered symlink or hard link and copy
   cancellation all fail with source data intact. Use private staging,
   refuse path overlap and existing destinations. Exercise CLI and TUI
   through the common mover.
2. Journal/registry: one coordinator owns the transfer and registry commit;
   use an interprocess lock and atomic, synced, versioned state files.
   Record intent before each irreversible transition. Recover by checking
   path and volume identity, not merely the last written enum; ambiguities
   preserve both copies. Provide read-only recovery inspection and an
   explicitly requested idempotent recovery action. Kill/retry at each
   boundary, plus registry corruption and concurrent process tests.
3. Native qualification: disposable APFS case-sensitive/insensitive disk
   images, HFS+ and a deliberately incompatible destination. Inject
   disconnection, remount, read-only and low-space failures. Compare
   xattrs/resource forks, ACL, modes/ownership/mtime, hard links,
   symlinks, sparse allocation, Finder metadata, Unicode/case collisions
   and signed bundle integrity. Reject unqualified/destructive modes;
   don't claim support based on a Linux test or Darwin cross-build.
4. Only then enable cleanup or expand P1. Use versioned JSON plus stable
   exit codes as the SwiftUI boundary; no GUI business logic or resident
   daemon needed for milestone A.

## Offload comparison
[Offload's product page](https://aqibjaved.dev/apps/offload/) advertises
read-back verification, resumable/rollback transfers, app+data grouping,
developer and game presets, a queue, disconnected-drive warnings and
reconciliation. The [author's post](https://www.reddit.com/r/macmini/s/ucFR23fU3Z)
also describes Time Machine exclusion warnings and conservative app
eligibility. These are vendor claims, not verified implementation details.
ExtMover already has CLI/TUI, a readable local registry, and link import.
The gap to close first is verified recovery. Differentiate next with
auditable diagnostics, reproducible profiles and documented, testable
guarantees instead of app updating, uninstall cleanup, or a backup engine.

## Increment implemented on dot/extmover-improvements

- Existing CLI/TUI entry points now share a managed move/restore
  coordinator. No new dependency beyond promoting existing x/sys use.
- Match SHA-256, path/key count, file type and size, literal symlink
  targets, hard-link topology, mode, owner/group, modification time,
  Darwin stat flags and readable xattr bytes. Refuse out-of-tree relative
  links, in-tree relative cycles, and external hard-link relationships.
  File flags and xattrs that deliberately change on copy may cause a
  safe refusal. Application bundles and sandbox/system data are not
  supported for new moves. New macOS moves only attempt APFS.
- Atomic exclusive destination rename and path exchange on the same
  filesystem; no deterministic names or overwrite of a competing
  destination. All originals stay on disk. This intentionally does
  **not** make space available until a future, explicitly qualified
  cleanup. Keep-copy flags remain accepted. Compare file trees only
  while applications are stopped; no snapshot or protection from
  arbitrary processes concurrently replacing ancestors.
- A global non-blocking writer lock protects this version's state
  operations. Move/restore persist copying, verifying and committing
  checkpoints, then sync directory entries, update the registry and
  write completion. Recovery never discards data. It requires the
  original volume mount and conservative inode/device matches. Device
  numbers can change after reboot or remount, so the inspector may
  require manual recovery even if the data is intact. No automatic
  rollback after an ambiguous commit. Repair is guarded and serialized
  but doesn't yet have independent journal phases.
- Ctrl-C (CLI) and Esc (TUI) request cancellation before commit.
  A cancellation during/after the exchange is recovered via the journal,
  not by forcibly deleting or undoing files.
- Finder uses the same CLI and stops on a failed move, rather than
  reporting success for a partial selection.

### Native qualification still required

Run `make build` then `bash scripts/test-macos-volume.sh ./bin/extmover`
on a Mac using a disposable image. This script tries one APFS round trip
and checks named resource fork, an xattr, ACL, permission, symlink and
hard-link behavior. A refused operation is a useful failure, not a pass.
The script does not use a real drive or real user files.

| Area | Current evidence | Remaining gate |
| --- | --- | --- |
| SHA-256 and source re-check | Synthetic portable tests | Native ditto on active, large and sparse files |
| Symlink/hard-link/xattr | Linux fixture; native script prepared | APFS variants, relative/absolute and normalization cases |
| Resource fork and FinderInfo | Readable xattrs compared by engine | Native resource fork and FinderInfo values, absent/discarded cases |
| ACL, owner/group, flags, mtime | Basic stat comparison; ACL not asserted separately | Native ACL ordering, managed/user ownership and permission failures |
| Sparse/compression behavior | Content only; conservative logical free-space check | Native allocation preservation or refusal |
| Filesystems | APFS allowed for native moves; no parity claim | case-sensitive/insensitive, Unicode collisions, HFS+/exFAT refusal, readonly mounts |
| Bundles | Explicitly not qualified for new moves | Signed bundle and app-update fixtures in a later milestone |
| Recovery | Process-exit fixtures, corruption and idempotence | Unplug, remount, restart, real power-loss durability; review macOS sync behavior |
| Backups | Copies retained; no coverage claim | Evaluate Time Machine exclusion in separate opt-in check |

Remaining P0: run the native matrix; inject failures immediately before
and after each registry/journal rename and actual disconnection; capture
stronger volume and file identity across reboot; define explicit,
separately approved cleanup and backup-coverage behavior. Consider
configurable verification **only** after a safe default is validated.
Do not start P1 or release this branch as production-ready.
