# extmover — CLI & contract reference

> This is the detailed reference: every command, the JSON output contract,
> the status/repair read models, and the safety mechanics. For the project
> overview and screenshots, start with the [README](../README.md).

A terminal UI for moving files and directories to an external disk and replacing them with symlinks — with a persistent registry, repair tooling, and a Finder Quick Action.

Replaces the one-shot `move-and-symlink.zsh` pattern with full tracking: every moved item is recorded, disk presence is detected automatically, and restoring or repairing a broken link is a single keypress.

---

## Features

- **Move** any file or directory to an external disk; a symlink is left in its place
- **Undo** the most recent move — one command reverses it exactly, or refuses loudly without partial effects
- **Restore** a moved item back to its original location (optionally keeping the external copy)
- **Repair** broken symlinks when a disk remounts under a different path
- **Import** pre-existing symlinks that point to an external volume into the registry
- **Status** — one truthful live read model per entry (`ok`, `offline`, `broken_symlink`, `broken_external`, `broken_both`) with safe-action flags
- **Verify** — re-check an external copy against the SHA-256 manifest written at move time; per-file changed/missing/unexpected report, non-zero exit on any difference
- **History** — an append-only JSONL journal of every lifecycle event (move, undo, restore, repair, import), readable with `history` and optionally filtered to one source path
- **Dry-run** — plan a move (`--dry-run --json`) and get collision, readability, symlink, volume-identity, and capacity verdicts before anything is written
- **Doctor** — validate all tracked entries (symlink intact, target reachable); exits 1 when any entry needs attention
- **Disks panel** — mounted externals with free/total space and per-disk entry counts, plus a low-space warning state per disk
- **Low-space warning** — a configurable threshold (global or per disk) warns in the disks panel and before a move when the projected free space dips below it; it never blocks anything
- **Persistent JSON registry** at `~/Library/Application Support/extmover/registry.json`
- **Finder Quick Action** — right-click any folder → *Move to External*

### Safe Core (P0)

- **Cancellation** — every move, restore, and undo accepts `context.Context`, and the CLI wires SIGINT into it: the first Ctrl-C stops the operation at the next safe phase boundary (before anything is published), kills the copy subprocess, and cleans up partial copies automatically, exiting 130; a second Ctrl-C kills the process outright. (Quitting the TUI mid-operation is still a hard process kill; crash recovery via pending-move records covers it.)
- **Crash recovery** — pending-move intent records survive process crashes; `extmover repair --plan` inspects interrupted operations read-only
- **Structured progress** — phase-aware progress events (manifest → copy → verify → publish → register → reclaim) with byte and file counts, available via `ProgressCallback` for CLI, TUI, and future GUI consumers
- **Filesystem limits warnings** — detects when the destination filesystem (exFAT, FAT32, NTFS) cannot preserve xattrs, resource forks, ACLs, sparse files, or case-sensitive names, and warns before the copy
- **Disk disconnection safety** — volume-presence guards at every phase boundary; if the external drive vanishes mid-operation, the source is never touched and both copies are preserved
- **Hash-verified copies** — SHA-256 manifests (hardware-accelerated on Apple Silicon) verify every file's content, size, mode, symlink target, and xattrs before and after the copy

### Smart Relocation (P1)

- **App/preset discovery** — `extmover presets` lists 16 known safe-to-relocate locations (Xcode DerivedData, Homebrew cache, npm, Docker, Ollama, Android SDK, etc.) with native-config hints that prefer configuration over symlinks
- **Declarative profiles** — `extmover profile validate|plan|apply|export|diff` manages versioned JSON profiles with portable volume mappings (UUID/name resolved at apply time); `apply --dry-run` prints the plan without moving anything, and `apply --parallel <n>` runs independent entries concurrently while nested sources always move descendants first
- **Conflict monitoring** — `extmover monitor` detects when apps replace managed symlinks, with resolution plans that preserve both sides; `--watch` detects changes via native FSEvents within milliseconds (falling back to polling where unavailable), and opt-in `--auto-resolve` recreates missing symlinks through the same guarded repair path as `extmover repair` (all other conflict types stay manual)
- **Backup safety warnings** — every plan warns that a symlink is not a backup; detects Time Machine configuration and external drive exclusions via `tmutil`

### Disk Space Intelligence (P3)

- **Real-time monitoring** — FSEvents-backed conflict detection (`internal/fsevents`, optional cgo wrapper with polling fallback; see ADR-0011) reports symlink replacements within milliseconds, and `/Volumes` watching makes mount/unmount changes instant
- **Disk space analyzer** — `extmover analyze <path> --json` returns a structured, size-annotated directory tree (symlinks never followed, sizes exact even when depth-limited); the Manager window's Space tab renders it as an interactive treemap with drill-down, preset "safe to move" badges, and one-click Move pre-fill
- **Suggestions dashboard** — the Manager window's Home tab shows measurable reclaim potential (`presets --detected --sizes`), ranked suggestions with Review buttons, the journal activity feed, and disk health. Detection skips preset paths that are symlinks: a symlinked path holds no local data to reclaim (ExtMover's own move leaves exactly such a link), so already-relocated items drop out of the suggestions instead of being measured as ~0 bytes. After a successful move, restore, or undo the app re-measures the dashboard automatically when sizes are on display

### Automation & Release (P2)

- **Shell completion** — `extmover completion bash|zsh|fish` generates completion scripts
- **Universal binaries** — `make build-universal` produces arm64+amd64 fat binaries via `lipo`
- **SHA-256 checksums** — `make checksums` generates `SHA256SUMS` for release verification
- **Homebrew formula** — `Formula/extmover.rb` for `brew install` (after tap publication)
- **Non-destructive uninstall** — `make uninstall` removes the binary and Finder service without touching registry, journal, manifests, or relocated data

---

## Installation

**Requirements:** macOS, Go 1.22+

```bash
git clone https://github.com/goniszewski/extmover.git
cd extmover
make build      # → bin/extmover
make install    # → ~/bin/extmover
```

Install the Finder Quick Action (right-click integration):

```bash
extmover service install
killall Finder
```

### Native macOS app

The repository also contains a native AppKit + SwiftUI app under
[`macos/`](../macos/README.md): a menu-bar status item with a popover plus a
Manager window (Home dashboard with reclaim suggestions and Quick move,
Links browser with Verify/Restore/Repair, Transfer, and a Space treemap
analyzer). The app shells out to the bundled CLI for every operation — the
registry is only ever written by the CLI child process, never by the app.
Every write requires explicit confirmation and goes through an allowlist
enum — no caller-supplied verbs or flags. It requires Xcode with a macOS SDK
(ad-hoc signing, local build only):

```bash
make -C macos all   # builds the embedded CLI, runs its tests, builds the app
open macos/build/DerivedData/Build/Products/Debug/Extmover.app
```

See [macos/README.md](../macos/README.md) for behavior details, TCC permissions,
and debug fixtures.

---

## Usage

### TUI (default)

```
extmover
```

| Key | Action |
|-----|--------|
| `m` | Move a file/directory to external disk |
| `r` | Restore selected entry |
| `f` | Repair broken symlink |
| `s` | Reveal the selected entry's source link in Finder |
| `o` | Reveal the destination (external copy) in Finder |
| `O` | Open the destination in Finder |
| `y` | Copy the source path to the clipboard |
| `Y` | Copy the destination path to the clipboard |
| `v` | Open the destination volume in Finder |
| `i` | Import existing symlinks |
| `d` | Disks panel |
| `t` | Toggle low-space warning for the selected disk (disks panel) |
| `/` | Filter entries |
| `?` | Help |
| `q` | Quit |

### CLI

```bash
extmover list [--json]                  # list tracked entries
extmover status [--json]                # live state of every entry (read model)
extmover move <src> [--to <disk>] [--dry-run] [--json] [--progress-json]
                                        # plan (--dry-run) or perform a move
extmover plan <root>... [--to <disk>] [--json]
                                        # reclaimable-space planner: what could
                                        # be moved out of the chosen folders
                                        # (strictly read-only)
extmover undo [--dry-run|--apply] [--json] [--progress-json]
                                        # reverse the most recent move
extmover verify <src> [--baseline] [--json]
                                        # compare the external copy with its SHA-256 manifest
extmover history [<src>] [--json]       # lifecycle journal, optionally filtered to one source
extmover restore <src> [--keep] [--json] [--progress-json]
                                        # restore in place
extmover repair [--plan] [<src>] [--json]
                                        # repair center: --plan is the read-only
                                        # plan; without it, relink one source
                                        # after a fresh preflight
extmover import [<root>...]             # scan roots for unregistered symlinks
extmover disks [--json]                 # list mounted externals
extmover presets [--json] [--detected] [--sizes] [--progress-json]
                                        # list safe-to-relocate locations;
                                        # --sizes measures their disk usage
extmover analyze <path> [--json] [--depth N] [--max-nodes N]
                                        # survey a directory tree's disk
                                        # usage (structured du; read-only)
extmover profile validate <file> [--json]   # validate a declarative profile
extmover profile plan <file> [--json]       # resolve a profile (dry-run)
extmover profile apply <file> [--dry-run] [--json] [--parallel <n>]
                                        # execute a profile; --dry-run prints
                                        # the plan without moving anything
extmover profile export [--name <n>] [--out <file>] [--json]
                                        # export the registry as a profile
extmover profile diff <file-a> <file-b>  # compare two profiles (exit 1 on differences)
extmover monitor [--json] [--watch] [--interval <dur>] [--backend auto|polling|fsevents] [--auto-resolve]
                                        # scan for symlink conflicts; --watch
                                        # detects via FSEvents when available
                                        # (--interval/--backend require --watch)
extmover completion bash|zsh|fish       # generate shell completion
extmover doctor [--json]                 # validate all entries (exit 1 on issues)
extmover version [--json]               # build info and JSON contract version
extmover service install|uninstall      # manage Finder Quick Action
```

For `move`, `--to` may appear before or after the source path. The selector accepts
either the external disk's displayed name or its volume UUID:

```bash
extmover move --to mac_mini_ext ~/large-directory
extmover move ~/large-directory --to FD417272-B91F-4A56-9AA8-39F5BB8CC871
```

### Structured progress (`--progress-json`)

`move`, `restore`, `undo`, and `presets --sizes` accept `--progress-json`,
which emits one NDJSON `ProgressEvent` per line on **stderr** (phase, byte
and file counts, current file, message) while the final JSON envelope stays
alone on stdout. This is the stream the macOS app's write seam consumes to
drive its live progress UI; without the flag stderr carries only warnings.

### JSON output contract

`list --json`, `disks --json`, and `version --json` each print a single versioned envelope:

```json
{
  "v": 1,
  "cmd": "list",
  "generated_at": "2026-09-11T08:30:00Z",
  "entries": [
    {
      "id": "01K5ZQ00000000000000000001",
      "source": "/Users/demo/Projects/BigLib",
      "external_path": "/Volumes/mac_mini_ext/extmover/BigLib",
      "disk_uuid": "FD417272-B91F-4A56-9AA8-39F5BB8CC871",
      "disk_name": "mac_mini_ext",
      "size_bytes": 1073741824,
      "moved_at": "2026-09-01T12:00:00Z",
      "imported": false
    }
  ]
}
```

- `v` — JSON contract version (currently `1`). `cmd` — emitting command. `generated_at` — UTC RFC 3339. All remaining fields are that command's payload: `entries` for `list`, `disks` for `disks`, and `cli_version`, `go_version`, `arch`, `build_commit` for `version`.
- **Additive tolerance:** consumers MUST ignore fields they do not recognize. New fields may be added to any envelope or payload without a version bump.
- **Breaking policy:** `v` is incremented only when an existing field changes meaning, changes type, or is removed. Consumers should fail closed on an unsupported `v` rather than guess at a newer shape.
- Payload keys are stable snake_case. Registry entries keep their existing keys (`id`, `source`, `external_path`, `disk_uuid`, `disk_name`, `size_bytes`, `moved_at`, `imported`, `notes`); disk payloads expose `uuid`, `name`, `mount_point`, `free_bytes`, `total_bytes`.

`extmover version` stamps build metadata (`cli_version`, `build_commit`) via Makefile ldflags; binaries built without them truthfully report `dev` / `unknown`.

### Argument and exit-code conventions

- `extmover <command> --help` (or `-h`) prints that command's usage line and
  exits 0, for every command.
- Flags may appear before or after positional arguments (`move --to disk src`
  and `move src --to disk` are equivalent), except where a command documents
  otherwise.
- Unknown flags and stray positional arguments are refused with exit 1 and a
  usage line — no command silently ignores an argument.
- Flag combinations that would do nothing are refused rather than accepted
  and ignored: `monitor --interval/--backend` require `--watch`, and
  `presets --progress-json` requires `--sizes`.
- Refusals exit 1 in every mode, and JSON failure envelopes carry an `error`
  member, so exit-code-gating scripts and envelope consumers always agree.

### `monitor`

`monitor` reports four conflict types: `symlink-missing`, `symlink-retargeted`, `external-missing`, and `external-drift` (the external copy's content differs from the manifest persisted at move time). One honesty note on `external-drift`: the managed symlink exists so applications keep working through the original path, and every write through it lands in the external tree — so ordinary use diverges from the move-time baseline exactly like a change made directly on the volume would. The monitor cannot tell the two apart, and the conflict's resolution plan says so instead of claiming the data changed behind your back. Inspect with `extmover verify <src>`; if the current external state is the one to keep (including your own through-link edits), accept it as the new baseline with `extmover verify <src> --baseline`. Entries with no stored manifest (imported or pre-manifest) never report drift — there is no baseline to drift from.

### `status --json`

`status` prints the shared read model produced by `internal/status` — the same classifier `list`, `doctor`, and the TUI Status column consume. Each entry carries its recorded registry fields (`id`, `source`, `external_path`, `disk_uuid`, `disk_name`, `recorded_size_bytes`, `moved_at`, `imported`) plus the live verification result (`status`, `source_kind`, `read_target`, `disk_mounted`, `disk_mount_point`, `checked_at`), the safe-action flags `repair_safe` and `restore_safe`, the one-line `restore_refusal` reason (set when the live check refuses restore for a cause not derivable from the other fields, such as operation-marker residue or a volume-root external path), and any `warnings`. A `summary` counts entries per status. The command is a read model, not a gate: entry statuses never change its exit code (use `doctor` for the exit-code gate). It exits 1 only when its own inputs fail — an unparseable flag, a stray argument, or an unreadable registry.

Statuses map deterministically to fixture states:

- `ok` — the source symlink points at the recorded external path and the external copy is reachable.
- `offline` — the link is intact and correctly aimed but the recorded disk is not mounted, so the external copy cannot be verified. Offline is never presented as broken.
- `broken_symlink` — the source is missing, replaced by a real file/directory, or the symlink points somewhere other than the recorded external path. This is locally certain, so it is reported even while the disk is offline (with a warning that the external copy is unverified).
- `broken_external` — disk mounted and link correct, but the external copy is not reachable at the recorded path (includes a volume that remounted under a new name until repair).
- `broken_both` — disk mounted, but neither the link nor the external copy is usable.

`list`, `doctor`, and the TUI's Status column all classify through this same read model — none of them re-derives the state itself, so the three surfaces cannot disagree. Each renames the five statuses for its audience:

| status | `list` / `doctor` label | TUI Status column |
| --- | --- | --- |
| `ok` | `OK` | `OK` (an imported entry shows `IMPORT`) |
| `offline` | `OFFLINE` | `OFFLINE` |
| `broken_symlink` | `BROKEN-SYMLINK` | `BAD LINK` |
| `broken_external` | `BROKEN-EXT` | `NO COPY` |
| `broken_both` | `BROKEN` | `BROKEN` |

`doctor` is the exit-code gate: it exits 1 when any entry is not `ok` — offline entries count, since their external copy cannot be verified until the disk mounts. `doctor --json` emits a `doctor` envelope with the same `entries` read model, a `problems` count, and the outcome of the size re-measurement pass (`updated_sizes`, plus `size_update_error` when the registry write failed). Unknown flags and stray arguments are refused with exit 1.

### `repair --plan` and `repair <src>` (repair center)

`extmover repair --plan [<src>] [--json]` is the repair center's read model. For every tracked entry (or one filtered source) it reports the repair-center state, the bounded actions it offers with exact paths and byte counts, residue of interrupted operations, and the entry's most recent journal event. Like `status`, it is read-only — the registry, history, pending records and tracked trees are never written. If the registry or history is unreadable, it still shows pending moves, but exits non-zero and the `--json` envelope carries an `error` member naming what could not be read, so a machine consumer cannot mistake an unloadable state for a healthy empty registry. The `--json` form is a `repair` envelope with `dry_run: true` and an `entries` array; each entry carries `state`, the underlying `status`, the recorded and live paths (`source`, `external_path`, `link_target`), `actions`, `residue`, `last_event` and `warnings`.

If a process stops during a verified move, run `extmover repair --plan --json`.
The optional `pending_moves` array is separate from registered relocations:
it shows the recorded source, original, staging and destination paths and
expected volume UUID even when the registry was never written. A valid
record means the move was prepared, not that any path was published or
verified on restart. If the expected disk is offline or mounted elsewhere,
the old destination path is not checked. An unreadable record is reported
under `pending_move_warnings` without hiding other moves. Pending records
offer inspection only; keep both copies and confirm which volume and files
are present before manual recovery.

A registered row with a move-backup marker shows **Recovery needed** in
the CLI and **RECOVERY** in the terminal list. When the saved original is
present, the repair preview identifies it alongside the external copy. The
optional JSON `move_recovery` object records the marker and, when observed,
the original path on `status` and `repair --plan` entries. The existing
link-health `status`, repair `state`, summary counts and `doctor` exit
code are unchanged; `ok` alone does not mean reclamation finished.

Every entry maps to exactly one repair-center state, derived from the same classifier as `status`:

| state | means | actions offered |
| --- | --- | --- |
| `healthy` | status `ok` | `restore-source` (when `restore_safe`, with the live byte count to copy back), `reveal` |
| `offline` | recorded disk not mounted; the copy cannot be verified, so the entry is read-only | `reveal` |
| `link-broken` | `broken_symlink` with the source missing or a symlink aimed elsewhere — includes the interrupted-repair crash window | `recreate-link` (when `repair_safe` and the relink target verifies), `restore-source` (when `restore_safe`), `reveal` |
| `destination-missing` | `broken_external`: the recorded external copy is gone, including a volume that remounted under a new name | `recreate-link` aimed at the recomputed path under the current mount point, `reveal` |
| `ambiguous` | `broken_both`, or a real file or directory at the source path — two candidate copies, so no automatic action | `reveal` |

`forget-entry` is listed for every entry and always reported unavailable: this build has no forget verb.

Only offered actions are listed. `recreate-link` is the existing `repair`; `restore-source` is the existing `restore`; `reveal` lists the exact source, link target and external paths. `repair --plan` also reports interrupted-operation residue with exact paths and sizes: a leftover `<source>.repair-tmp`, `<source>.restore-tmp`, `<source>.undo-tmp`, or `<source>.pre-symlink-backup` (residue whose metadata cannot be read is reported with the error rather than hidden), and the crash window where a previous repair already swapped the source link to the recomputed external path under the disk's current mount point but the registry still records the old path. For that window the plan offers `recreate-link` as a **registry-only completion**: the link needs no change, and a rerun of `repair <src>` updates only the recorded external path.

`extmover repair <src>` refuses to act on a stale plan. Immediately before any filesystem change — inside the registry transaction — the entry is re-evaluated with the same classifier, and the repair is refused with a one-line error naming the live state when that state is `healthy`, `offline` or `ambiguous`, or when `repair_safe` is false. A successful repair journals exactly as before.

### `move --dry-run --json`

`move --dry-run` resolves the destination exactly as the actual move would (same `--to` selection, same `<mount>/extmover/<base>` layout) and runs the shared preflight (`mover.PlanMove`) without creating any directory, file, registry entry, or copy process. The envelope carries `dry_run`, `admissible`, the resolved `source`/`destination`/`disk`, and a `plan` with logical byte totals (`logical_bytes`, file/dir/symlink counts), named `checks` (`source_exists`, `source_not_symlink`, `source_readable`, `destination_free`, `volume_identity`, `volume_external`, `volume_capacity`), and non-blocking `warnings` (symlinked ancestors, destination parent creation, unverified capacity). The exit code is 1 when the plan is inadmissible.

The actual move runs the same preflight before its first write, so the CLI, the TUI, and the Finder Quick Action cannot disagree about admissibility — a refusal surfaces as `error` with the failed `plan` in the JSON envelope. Capacity uses the logical source size plus a 5% margin against the destination volume's free space; unreadable sources and destination collisions are refused before any data is copied.

### `plan <root>... [--to <disk>] [--json]` (reclaimable-space planner)

`extmover plan` answers a different question than `move --dry-run`: *what could be moved out of the folders I choose, and what would that reclaim?* It is strictly read-only — it never moves, deletes, or writes anything, never follows a symlink, never leaves the selected roots, and offers no way to start a move from its output. Candidates are the **immediate children** of each root, each with recursive totals:

- `logical_bytes` — the sum of regular-file sizes.
- `physical_bytes` — the allocated blocks of regular files, with each hard-linked inode counted once; a sparse file honestly reports physical < logical.
- `reclaimed_bytes` — the expected reclaimed internal bytes (the physical size; moving a candidate to the external disk frees that much here).
- `file_count`, `dir_count`, `symlink_count` — same accounting as `move --dry-run` (the candidate folder itself counts as a directory); symlinks are never followed and add no content bytes.
- `plan` — the candidate's `move --dry-run` verdict, produced by the same shared preflight (`mover.PlanMove`) against the resolved destination's `<mount>/extmover/<name>` path. `plan` never re-derives those checks.

The destination is selected exactly as `move` selects one (`--to` name or UUID, else the registry default, else the first mounted external; the envelope reports it under `destination` with its `free_bytes`). With no external disk mounted the command fails like `move` does.

Paths are **excluded** (itemized with a machine-readable `reason`, never offered as candidates):

- `denylist` — the structural denylist: the system namespaces `/System`, `/usr`, `/bin`, `/sbin`, `/private`, `/Library`, `/opt`, `/Volumes` (matched by exact path or prefix), plus `~/Library` itself (exact match) and `~/Library/Containers`, `~/Library/Group Containers`, `~/Library/Mobile Documents` (exact or prefix). The rest of `~/Library`'s children remain candidate material. The list lives in one place, `internal/planner`.
- `registry-managed` — a path already tracked as a registry source.
- `external-link` — a symlink whose target resolves under a known external volume (the shape `import` tracks). A registry-managed path reports `registry-managed`, not both.
- `other-volume` — a path on another device than the scanned root (a nested mount); it is itemized and never descended into.

Roots are processed independently: a root that is itself a symlink or does not exist is **refused per root** (`refused` with reason `symlink` or `missing`) while the other roots still report; a non-directory root is refused as `not-a-directory`. An **unreadable** path is itemized with its path and error, the scan continues, and the result is marked `complete: false` — the totals then undercount what is on disk.

The scan is cancellable: SIGINT stops it promptly, prints the partial results marked incomplete (`"complete": false` in JSON, a one-line notice on stderr in text mode), and exits **130**. Nothing is ever moved by `plan`, interrupted or not.

The `--json` form is a `plan` envelope: `complete`, the scanned `roots`, `refused`, `excluded`, `unreadable`, the `candidates` array (each with `path`, `kind`, the byte and count fields above, `incomplete` when its own walk was partial or hit unreadable paths, and `plan`), the `destination`, and `totals` over the selected set (`selected_count`, `logical_bytes`, `reclaimed_bytes`, file/dir/symlink counts).

### Low-space warning

On top of the hard capacity refusal, every known destination volume carries a *low-space warning*: a threshold (bytes of free space) that triggers a compact warning in the disks panel and on the move confirm screen when the *projected* free space after the move would dip below it. The warning is informational by design — it never blocks a move, repair, or restore, and acknowledging it (pressing enter) leaves move behavior exactly unchanged.

- **Default** — with no configuration, every volume warns once free space drops below 1 GiB.
- **Per-volume overrides** — thresholds are keyed by volume UUID and always win over the global default, so a volume can opt out of a globally disabled warning (or vice versa).
- **Disable** — the warning can be turned off globally or per volume; a disabled volume never warns, even at zero free.
- **Persistence** — settings live in the registry under the additive `low_space` key and are written through the same locked, atomic transaction as entries; invalid values (negative thresholds) are rejected before anything is persisted.
- **Unknown ≠ empty** — a registered volume that is not mounted, or whose capacity cannot be measured, is shown as `unknown`, never as zero free space.
- **TUI** — the disks panel shows a `Space` state column (`ok`, `low`, `off`, `unknown`), a compact warning banner for volumes below threshold, and `t` toggles the warning for the selected disk.
- **CLI** — `move` prints `warning: low space on <disk>: …` to stderr just before the copy starts (stderr, so `--json` stdout stays a parseable envelope).

### `verify <src> [--baseline] [--json]`

`verify` answers the question the move-time fidelity check answers only once: *is the external copy still intact?* After a move the original path is a symlink into the copy, so ordinary tooling reads straight through it and cannot tell that the copy itself has drifted, been partially written, or been damaged on the external disk. `verify` re-walks the copy and compares every node against the SHA-256 manifest the move persisted — relative paths, node kinds, content hashes, sizes, permission modes, symlink targets, and (on macOS) extended attributes — and names every difference:

```
$ extmover verify ~/Projects/BigLib
Verify /Users/demo/Projects/BigLib
  external: /Volumes/mac_mini_ext/extmover/BigLib
  manifest: ~/Library/Application Support/extmover/manifests/<entry-id>.json (written 2026-09-14 10:00:00 UTC)
CHANGED src/lib.rs
    src/lib.rs: content changed
MISSING docs/old-notes.md
UNEXPECTED scratch.txt
FAILED: 118 files match; 1 changed, 1 missing, 1 unexpected
```

- **Exit codes** — `0` only when every node matches; `1` on any changed, missing, or unexpected node, an unreachable (unmounted) external copy, no stored manifest, or an untracked source.
- **Manifests** live beside the registry in `~/Library/Application Support/extmover/manifests/<entry-id>.json` — not on the external disk, so the copy stays byte-identical to what the move verified. They are written once at move time (whichever entry point performs the move) or by `verify --baseline`, and never carry file content or xattr payloads — only hashes. `undo` and `restore` remove the entry but leave its manifest file behind; orphans are harmless and safe to delete.
- **Entries without a manifest** — imported entries and anything moved by an older build — are reported as `UNVERIFIABLE` and always exit `1`, never a silent pass. The documented recovery is a baseline:
  ```bash
  extmover verify ~/Projects/BigLib --baseline
  ```
  `--baseline` hashes the external copy exactly as it stands right now and stores that as the entry's manifest (overwriting any earlier baseline). It is an explicit statement that the current state is the new reference — it cannot tell you whether the current state is still the original data.
- **`--json`** prints the v1 envelope with `ok`, `verifiable`, `source`, `external_path`, `manifest_path`, `manifest_written_at`, `files_matched`, and the difference lists `changed` (`path` + `details`), `missing`, and `unexpected`. `verifiable: false` marks envelopes where no comparison happened at all (no stored manifest, untracked source); those always carry `ok: false`. Baseline runs add `baseline_written` and `files_hashed`.

---

## Lifecycle journal (`history`)

Every completed lifecycle operation appends one JSON line to an **append-only** journal at `~/Library/Application Support/extmover/journal.jsonl`, whichever entry point performed it — the CLI, the TUI, or the Finder Quick Action (which shells out to the CLI's `move`): `move`, `undo`, `restore`, and `repair` append one record each; `import` appends one record per entry actually imported (already-registered sources are skipped by the scan and record nothing). Dry runs and refused operations record nothing. Each record carries:

- `at` — timestamp (RFC 3339, local time with offset)
- `event` — `move`, `undo`, `restore`, `repair`, or `import`
- `entry_id` — the registry entry's ID
- `source` — the tracked source path
- `external_path` — the external destination (after a repair, the relinked path)

No command ever rewrites or removes an existing line, so history outlives the registry: after a `restore` deletes the entry outright, `extmover history` still shows that path's full past. The journal is a historical record only — nothing reads it back into the registry, and `undo` never consults it.

`extmover history` prints the journal oldest-first as a table and accepts an optional source path filter (`extmover history ~/Projects/BigLib`, `~` expanded like every other path argument). `--json` prints the v1 envelope with an `events` array (empty, never `null`, when nothing matches). Like `status`, `history` is a read model: it exits `0` even when there are no records, and `1` only when the journal itself cannot be read. Lines damaged by a crash mid-append are skipped, never fatal.

**Journal failure contract:** the journal is written only after the operation it describes has fully completed, and a journal write failure never fails that operation. Every entry point enforces this through the same code path (`journal.Event`), so a move performed in the TUI is journaled — and survives a journal failure — exactly as a CLI move is. The operation still succeeds (the CLI exits with its normal code, the TUI shows its normal success status), and the loss of the record is reported on stderr as `warning: journal write failed (...)`. The event is simply not recorded.

---

## How it works

`move` first runs the shared preflight (source readable, not already a symlink, destination free, external volume identity, free capacity) and refuses inadmissible moves before writing anything. It then copies the source to the external disk with `rsync -aH --extended-attributes` (directories) or `ditto` (files), then verifies the copy against a manifest of the original — relative paths, node kinds, SHA-256 content, logical sizes, permission modes, symlink targets, and macOS extended attributes — before anything destructive happens. After verification, ExtMover syncs a pending-move record, then publishes
the staged destination without overwriting any existing path, moves the original into a private
`<source>.pre-symlink-backup/original`, and installs the link. It reclaims
the original's space only after the integrity manifest, copy, link, and
registry are synced and a fresh check still matches both copies and the
link. A staging mismatch leaves the original in place. A failed
late write, changed file, or missing volume retains the recovery copy
rather than removing it; the CLI/TUI report its path. Keep both copies
if this happens and inspect them before manual recovery. Pending records are
retired after successful, synced cleanup; `repair --plan` reports retained
records whether or not a registry entry exists. Do not retry into an existing destination or remove the recovery directory just to
clear the warning. Close applications using the source before moving
it; these checks are not filesystem snapshots, nor a guarantee against
power loss or simultaneous writes.

`extmover undo` answers the question after a wrong move: *take me back*. It
always targets the single latest move in the registry (no path argument) and
runs the move pipeline in reverse: it copies the external copy back to the
original location, verifies it against a manifest of the external original
(content, sizes, permission modes, symlink targets, extended attributes),
swaps the symlink for the restored copy, removes the external copy, and
removes the entry — inside one registry transaction. `undo --dry-run` prints
the reverse plan without writing anything; `undo --apply` (or bare `undo`,
matching `move`/`restore`) performs it. Undo refuses — leaving everything
exactly as it was — when a newer move has been registered, when the original
location is no longer the symlink the move left behind, when the external
copy is missing or unreadable, or when a move/restore/undo staging file
shows another operation is in progress. It also refuses when the external
copy has drifted from the manifest persisted at move time (changed content,
sizes, modes, or symlink targets, missing files, or unexpected files):
proceeding would delete the external copy and promote the drifted bytes to
the sole copy. Content edited through the symlink after the move is exactly
that drift; it travels home after you accept the current external state
with `extmover verify <src> --baseline` and run the undo again. Entries
moved before manifests were kept restore and undo exactly as before, behind
a single warning. With an empty registry there is nothing to undo: the command
says so and exits 1 in both text and JSON mode (the JSON envelope carries an
`error` member), consistent with every other refusal in the CLI.

`restore` copies the external copy back via `rsync -aH --extended-attributes` (directories) or `ditto` (files), verifies it against a manifest of the external original before removing the symlink, swaps the symlink for the restored copy, and (unless `--keep`) removes the external copy. Before anything is written it also compares the external copy against the manifest persisted at move time and refuses on drift — inspect it with `extmover verify <src>`, or, if the current external state is correct, accept it as the new baseline with `extmover verify <src> --baseline` and restore again. A failed verification leaves the symlink and the external copy untouched.

Restore also refuses — before any write, and again after the copy, immediately before the symlink is removed — when the source is no longer exactly the symlink the move left behind: a link retargeted at a foreign path, a real file swapped in during the copy, or any operation marker (`<source>.pre-symlink-backup`, `<source>.restore-tmp`, `<source>.undo-tmp`) at the entry's paths. Proceeding in those states would destroy the foreign link and delete the recorded external copy it no longer references. A retargeted link is a conflict, not a restore candidate: run `extmover repair <src>` to re-point it at the recorded external path first, then restore. The status read model agrees on every refusal that is knowable without hashing the external tree — link identity, reachability, operation-marker residue, and a volume-root external path all report `restore_safe: false` (with a `restore_refusal` reason), so the TUI and the app disable Restore for those entries instead of sending the user through a confirm screen into a runtime refusal. Content drift against the stored manifest is only knowable by hashing, so the engine re-validates it at runtime after the copy; that refusal surfaces in the operation's progress output.

**Restore and undo JSON envelopes** report the outcome, not the request: `kept_copy` is true when the external copy actually still exists after the operation — requested via `--keep`, or retained because drift was detected or removal failed — and a `warnings` array carries the engine's non-fatal warnings (a retained copy, a skipped cleanup) that also go to stderr. With `--keep`, a mid-operation edit through the managed symlink no longer passes silently: the re-verify runs and a divergence warning names both copies, since the promoted copy reflects the verified baseline while the retained copy holds the newer edits.

Verification limits: extended attributes are compared on macOS only; xattrs on symlinks, ACLs, BSD file flags, and modification times are not verified; the system-managed attributes `com.apple.provenance` and `com.apple.decmpfs` are excluded from comparison; device/FIFO/socket entries are refused at verification if the copy cannot reproduce them.

The registry stores the source path, external path, disk UUID, disk name, size, and move timestamp. Disk UUID is used by `repair` to re-link correctly when a volume remounts under a different path (e.g. macOS appends "1" to avoid name collisions).

---

## Registry location

```
~/Library/Application Support/extmover/registry.json
```

All mutations go through a single registry transaction: an advisory lock (`registry.json.lock`) is held across reload → mutation → serialize → write of a unique temp file → `fsync` → atomic `os.Rename` → directory `fsync`. Concurrent writers (CLI, TUI, Finder Quick Action) therefore cannot overwrite each other's entries, and a crash leaves either the previous or the new registry intact — stale `registry.json.tmp-*` files are never read and are safe to delete.

Two siblings live beside the registry: `manifests/<entry-id>.json` (the per-entry verify baselines) and `journal.jsonl` (the append-only lifecycle journal, written under its own advisory lock).

---

## Development

Run the test suite from the repository root:

```bash
make test    # go test ./... — the full Go test suite
```

---

## License

MIT — see [LICENSE](../LICENSE).
