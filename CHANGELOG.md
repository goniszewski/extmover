# Changelog

All notable changes to Extmover will be documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

### Added
- CLI cancellation wiring (ADR-0001): `move`, `restore`, `undo`, and
  `profile apply` now pass a SIGINT-cancelled context to the engine — the
  first Ctrl-C stops at a safe phase boundary, cleans up partial copies,
  and exits 130 (previously Ctrl-C hard-killed the process mid-copy and
  stranded staging; the engine's cancellation was unreachable from every
  shipped entry point).
- `doctor --json` emits a `doctor` contract envelope (entries read model,
  problems count, size re-measurement outcome) — the flag its completions
  and README always advertised but the command silently ignored.
- Real external-drift detection in `extmover monitor`: external content
  that differs from the entry's stored manifest is now reported as an
  `external-drift` conflict (manual resolution only; entries without a
  stored manifest are skipped rather than cried wolf on) (ADR-0008).
- Uniform per-command help: `extmover <command> --help` prints that
  command's usage line and exits 0 for every command.
- One-line `curl | sh` installer with SHA-256 checksum verification against
  release `SHA256SUMS` ([#0218915](https://github.com/goniszewski/extmover/commit/0218915)).
- Self-signed DMG build via `make -C macos dmg` for the native macOS app.
- Quick tutorial at first launch with a persisted opt-out.
- Quick move from Home dashboard suggestions with default destination.
- Interactive donut chart on the Home headline showing internal storage.
- About window with author, repository link, and license.
- Live progress and loading states for dashboard measurement.
- Icon legend and hover tooltips for suggestion regenerability.
- `--progress-json` flag accepted for `restore` and `undo` commands.
- Opt-in conflict auto-resolution: `extmover monitor --auto-resolve`
  recreates symlink-missing links automatically through the shared repair
  path; every other conflict type stays manual (ADR-0012)
  ([#61cc1ed](https://github.com/goniszewski/extmover/commit/61cc1ed)).
- Parallel profile apply: `extmover profile apply --parallel <n>` runs
  independent entries concurrently, with execution order derived from
  source nesting (descendants before ancestors) (ADR-0013)
  ([#b775254](https://github.com/goniszewski/extmover/commit/b775254)).
- Compact Manager toolbar: view switcher moved into the toolbar and a
  single-row filter bar
  ([#ef2d9bf](https://github.com/goniszewski/extmover/commit/ef2d9bf)).
- New app icon (Mac mini + external drive), regenerated from the SVG
  source
  ([#81622d8](https://github.com/goniszewski/extmover/commit/81622d8)).
- Homebrew formula release automation: `scripts/formula.sh` is the single
  writer of the formula's version and SHA-256 fields, and the release
  workflow commits the real SHA-256 before publishing (ADR-0015)
  ([#3edab35](https://github.com/goniszewski/extmover/commit/3edab35)).

### Changed
- Backup planning caches per-path `tmutil isexcluded` results (with TTL)
  instead of shelling out per entry
  ([#eb3e0c5](https://github.com/goniszewski/extmover/commit/eb3e0c5)).
- CI policy resolved (maintainer decision, 2026-12-26): hosted CI is
  reduced to a single fast formula lint on pull requests — the hosted
  test/build jobs and the release job were removed (the release job could
  never trigger: the workflow had no `tags` filter). Releases are now cut
  **locally** by the maintainer (`make dist`, `make -C macos dmg`,
  `scripts/formula.sh update` run by hand, then committed/tagged/pushed
  deliberately); see the 2026-12-26 status updates appended to
  [ADR-0009](docs/adr/0009-release-engineering.md) and
  [ADR-0015](docs/adr/0015-automated-formula-updates.md).

### Fixed
- Third adversarial-review pass (fresh-session audit of develop) fixes:
  the macOS app no longer kills writes at a 30 s read timeout — writes
  run without a deadline and cancel via SIGINT with a grace period, and
  the CLI routes SIGTERM into the same graceful stop as SIGINT; Repair
  re-validates the source immediately before its destructive rename and
  Restore/Undo promote with exclusive renames; a failed move-link
  creation retires its pending record and manifest instead of wedging
  repair; partial `MkdirAll` output is cleaned on refusal; the registry
  lock sidecar refuses symlink substitution; copy errors that coincide
  with a cancel keep their real cause instead of being masked as
  "context canceled"; `monitor --interval 0s` is refused instead of
  panicking; `repair --plan` text mode no longer presents an unreadable
  registry as an empty one; registry and manifest size caps are enforced
  on the write side too (with recovery hints), and a move that cannot be
  registered is refused before its publish renames; profile apply
  attributes dependency-skip cascades to the SIGINT (exit 130, not a
  false "real errors" exit 1); the TUI/app restore gate refuses
  operation-marker residue and volume-root external paths like the
  engine does; retained-copy outcomes and engine warnings now travel a
  structured channel (envelope `warnings` array, outcome `kept_copy`,
  TUI progress lines, app result dialog) instead of stderr only, and
  `--keep` no longer skips the mid-operation divergence re-verify
  silently; special files (device/FIFO/socket) are refused before the
  copy instead of failing at the post-copy sync; pre-special-bit
  manifests compare with the bits masked so old entries do not show
  permanent drift; the monitor's external-drift plan no longer claims
  behind-your-back changes (through-symlink edits are ordinary use);
  release recipes run under `set -e`, tarball names match the formula
  URL asset name (checked at release time), `clean-dist` announces DMG
  removal, and minos checks normalize "14" vs "14.0"; assorted CLI
  contract honesty fixes (interrupted envelopes carry `admissible`,
  service refuses extra args, `--dry-run --parallel` refused, helpFlag
  stops hijacking flag values, fish completion stops offering `--json`
  for `profile diff`, `import` honors `--`, status text uses shared
  labels); the journal terminates crash-truncated tails before appending
  and gains the registry's size ceilings. The macOS app decodes the new
  warning/outcome fields and refreshes status before the undo
  confirmation.
- Second adversarial-review pass fixes: pre-publish move refusals now
  leave no residue (pending-record and manifest retirement on clean
  refusals, recovery handles kept on volume loss, created destination
  parent dirs removed); stored manifests are removed on untrack instead
  of orphaning forever; setuid/setgid/sticky bits are recorded in
  manifests so silent metadata loss is caught; copy-subprocess kills are
  attributed to the cancellation (real rsync/ditto, exit 130 not a
  generic error); the TUI surfaces the keep-copy unmanaged-copy warning
  and drops restored entries when the registry reload fails; profile
  apply keeps partial results visible on interruption and journals each
  completed move; `make build` verifies the deployment target like
  `build-universal` does. Additionally: the journal lock sidecar refuses
  symlink substitution (O_NOFOLLOW), a remount relink without a stored
  manifest warns instead of proceeding silently, unreadable residue is
  reported rather than hidden, and a stale `.repair-tmp` no longer
  blocks a repair onto a missing source.
- Adversarial-review hardening of the move engine (each regression-tested
  and negative-controlled against the pre-fix code): Restore now
  re-verifies the external copy's *content* after the swap and before
  deleting it (previously only inode identity was checked, so an edit
  landing in the post-swap window was silently destroyed); Move, Restore,
  and Undo honour cancellation at their last clean refusal point before
  the first destructive rename (previously a Ctrl-C during verify/sync
  was ignored and the operation completed); Move refuses when any
  operation marker sits at the source (previously only its own marker was
  reserved, stranding an interrupted restore/undo's staging); the
  remount repair hashes the tree once instead of twice while holding the
  registry lock; the `.undo-tmp` marker is now visible to
  `repair --plan` residue detection and guards `repair` itself; and a
  `--keep` restore warns that the retained external copy is no longer
  managed once the entry is untracked. Remaining accepted risks are
  documented in README's "Known limitations".
- Release binaries keep FSEvents on both architectures and pin their
  deployment target: the universal build now compiles the amd64 slice with
  cgo explicitly enabled (Go disables cgo when cross-compiling, so the
  Intel slice previously shipped the FSEvents stub and silently fell back
  to polling), and every darwin build pins `-mmacosx-version-min` to Go's
  own floor (macOS 13) — previously cgo builds inherited the Xcode SDK
  default (Xcode 27.3: macOS 27.0), silently raising the minimum-OS
  requirement. `make build`/`make build-universal` now fail closed if a
  slice would ship without FSEvents or with an unpinned deployment target.
- Refusal-path hardening (each regression-tested against the pre-fix code):
  `repair` fails closed when pending-move records cannot be inspected
  (previously it proceeded on inspection warnings); `move` refuses a
  duplicate source before any filesystem mutation (previously the refusal
  came only at register time, after the copy, leaving residue); the
  recovery-state ancestor sync walk terminates at the filesystem root
  (previously it could loop forever if the state dir was not under home);
  registry reads are capped at 64 MiB with a loud `ErrRegistryTooLarge`
  refusal (previously an unbounded read); journal appends refuse symlinked
  journal paths and parents and fsync the parent directory on creation
  (previously a symlinked journal path was followed silently).
- Cancellation attribution is now exact: `move`, `restore`, `undo`, and
  `profile apply` report an interruption (exit 130) only when the operation
  actually failed *because* of the SIGINT — a real error that merely
  coincides with a Ctrl-C is reported as the real error, and a profile
  apply whose moves all completed anyway exits 0 with an honest stderr
  note instead of claiming an interruption.
- The TUI restore now delegates the entry untrack to the engine's atomic
  transaction (`RestoreOptions.Untrack`) instead of removing the entry
  itself after the restore completed — previously a crash between the
  external-copy deletion and the app's separate registry write could leave
  the entry tracked while its external copy was gone (or the reverse).
- Restore now untracks the registry entry inside the engine's own
  transaction, before the external copy is deleted, and rolls the swap
  back on failure — previously the CLI untracked in a separate step
  afterwards, so a persist failure exited 1 with the restore fully done
  and a stale entry pointing at a deleted external path (unrecoverable
  without hand-editing the registry).
- Remount repairs now re-anchor the stored manifest: after a disk remounts
  at a different path, `repair` verifies the content at the new path against
  the stored manifest (refusing on mismatch) and re-persists the manifest
  with the updated identity — previously every remount+repair made verify,
  restore, and undo refuse with a manifest identity mismatch until a manual
  re-baseline. (The remount path also gained a test seam; it was previously
  untestable with synthetic fixtures.)
- Data-safety hardening of restore and undo (regression-tested against the
  pre-fix code): concurrent restores/undos of one entry now refuse via an
  exclusive operation marker instead of racing on a shared staging path;
  edits made through the managed symlink during a restore/undo copy are
  detected by re-verifying the external copy before it is deleted (previously
  silently destroyed); undo refuses volume-root external paths and repair
  refuses volume-root relink targets; a registry persist failure after the
  undo commit body now rolls the filesystem swap back; the promoted copy is
  synced before the external copy is removed.
- `profile export` refuses a registry spanning multiple volumes (a profile
  carries a single volume, so exporting would silently retarget every entry
  to the first entry's disk on apply).
- `profile apply --dry-run` works in both argument orders (previously every
  invocation failed at argument parsing); all profile subcommands accept
  flags before or after the file; `profile export` refuses a positional
  argument it would silently ignore.
- `monitor --watch --json` keeps stdout a clean sequence of contract
  envelopes (human-oriented lines move to stderr).
- No silent no-ops: `monitor --interval/--backend` without `--watch` and
  `presets --progress-json` without `--sizes` are refused with exit 1
  instead of accepted and ignored; read commands refuse stray positional
  arguments; `undo` with nothing to undo exits 1 in both modes (previously
  0 while the JSON envelope carried an error); `repair --plan` failure
  envelopes carry an `error` member naming the unreadable registry/journal.
- Shell completions no longer offer `--json` for commands that reject it
  (import, service, completion, help); the zsh catch-all and fish global
  `--json` rules are scoped to commands that implement it.
- macOS app: the undo confirmation dialog names the entry the CLI will
  actually reverse (newest, not oldest); eject refuses while a write is in
  flight and runs through the bounded, cancellable runner (Cancel now
  really terminates the diskutil child; pipes drain concurrently);
  contract envelopes fail closed on a missing `cmd`; CLI spawn failures
  are reported honestly instead of always as "binary not found"; Settings
  security copy describes the real write seam.
- TUI: import entries record their measured size; the move flow pre-selects
  the default disk; the confirm step renders failed preflight checks and
  refuses inadmissible moves; completed moves/restores always append their
  journal record; Restore is gated on the live `restore_safe` flag with an
  explanation; the repair progress step shows a busy indication; the disks
  panel explains unmounted rows and confirms default-disk changes.
- Release engineering: `make uninstall` removes the Finder Quick Action the
  installer actually installs; `make checksums` fails closed (no more
  `|| true` masking, atomic write); the macOS Makefile no longer hardcodes
  a host-specific GOMODCACHE; `make dist` cleans stale artifacts; the
  assemble staging directory is cleaned up; `.sunfire/` is gitignored.
- Transfer view now offers only real CLI modes; writes chain truthfully
  through the CLI child process.
- Preset detection skips symlinked preset paths.
- Restore refuses retargeted symlinks and operation markers.
- Full-pill tab hit areas in the Manager window; collapse recommendations
  behind a toggle.
- Manager window opens at an explicit default size (820x780 content) with
  a 640x480 minimum, clamped to the visible screen
  ([#9b8322c](https://github.com/goniszewski/extmover/commit/9b8322c)).

### Security
- CI policy documented: local pre-push CI only, no hosted Actions spending
  without discussion.

## [0.1.0] - 2026-06-29

### Added
- Initial public release.
- CLI (`extmover`) with TUI, move, status, list, disks, doctor, undo, restore,
  repair, verify, history, plan, presets, and analyze commands.
- Persistent JSON registry at `~/Library/Application Support/extmover/registry.json`.
- Append-only JSONL journal of every lifecycle event.
- SHA-256 manifest verification for all copies (content, size, mode, symlink
  targets, xattrs).
- Dry-run mode with collision, readability, volume-identity, and capacity
  verdicts before any write.
- Crash recovery: pending-move intents survive crashes; source is never
  touched if the disk vanishes mid-copy.
- Finder Quick Action: right-click any folder → *Move to External*.
- Native macOS app (menu-bar popover + Manager window) with Home dashboard,
  Links browser, Transfer, and Space treemap views.
- Home dashboard measures known caches (npm, DerivedData, Homebrew…) and
  ranks reclaimable space.
- Interactive space analyzer with treemap visualization.
- Homebrew formula (`Formula/extmover.rb`).
- Architecture Decision Records in `docs/adr/`.

[Unreleased]: https://github.com/goniszewski/extmover/compare/v0.1.0...HEAD
[0.1.0]: https://github.com/goniszewski/extmover/releases/tag/v0.1.0
