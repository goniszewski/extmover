<div align="center">
  <img alt="Extmover icon" src="docs/assets/icon.png" width="128">
  <h1>Extmover</h1>
  <p>Move large folders to an external disk, leave a symlink behind — reclaim space on your Mac without breaking anything.</p>
</div>

<br>

![Platform: macOS](https://img.shields.io/badge/platform-macOS-lightgrey)
![Go 1.22+](https://img.shields.io/badge/Go-1.22%2B-00ADD8)
[![License: MIT](https://img.shields.io/badge/license-MIT-green.svg)](./LICENSE)

Extmover relocates what eats your internal drive — caches, build artifacts, media libraries — to an external disk. A symlink stays at the original path, so apps and scripts keep working unchanged. Every move is tracked in a persistent registry, with hash-verified copies, one-command undo, restore, and repair.

> [!IMPORTANT]
> A symlink is not a backup. Keep Time Machine (or another copy) covering the external disk — and keep the disk mounted: unplug it and the links sleep until it returns.

## Screenshots

The app screenshots use synthetic demo data (fictional user `demo`, disk "Samsung T7"); the TUI captures below ran against a disposable demo home and a disk image named "Samsung T7".

| Home — what you could reclaim | Links — everything you've moved |
| --- | --- |
| ![Home dashboard: reclaimable-space headline, donut chart, ranked suggestions with Quick move](docs/assets/home.png) | ![Links list: status chips, category tabs, warnings, disk capacity](docs/assets/links.png) |

| Space — interactive treemap | First-run tutorial |
| --- | --- |
| ![Space analyzer: treemap survey of a caches folder](docs/assets/space.png) | ![Tutorial window explaining the move-and-link loop, with a show-on-startup toggle](docs/assets/tutorial.png) |

### CLI / TUI

`extmover` with no arguments opens the terminal UI — same registry, same truth as the app:

| Main list — every tracked entry with its live status | Move confirm gate — nothing moves without an explicit yes |
| --- | --- |
| ![TUI main list: tracked entries with disk, size, age and OK / BAD LINK status](docs/assets/tui-list.png) | ![TUI move confirm: exact source and destination, disk, and warnings before anything is written](docs/assets/tui-confirm.png) |

Demo — a folder moved end-to-end (path → disk → confirm → hash-verified copy → symlink left behind):

![TUI demo: moving a folder to an external disk](docs/assets/tui-demo.gif)

[Full-quality video (mp4)](docs/assets/tui-demo.mp4)

## Quick start

Requires macOS 13 (Ventura) or later — the floor Go itself supports; release
binaries pin their deployment target to it explicitly.

### One-line install

```sh
curl -fsSL https://raw.githubusercontent.com/goniszewski/extmover/main/install.sh | sh
```

Downloads the release CLI, **verifies its SHA-256 against the release's `SHA256SUMS` before installing anything**, and installs to `~/bin` (override with `INSTALL_DIR=/some/dir`; pin a version with `VERSION=v0.1.0`). A checksum mismatch refuses the install. Then `extmover` launches the TUI. The script is served from this repo's `main` branch ([install.sh](install.sh)) so it can be audited before piping it to `sh`; the trust root is the HTTPS connection to GitHub, same as any `curl | sh` installer. Note: the script itself is not a release asset — releases are cut locally by the maintainer and their assets uploaded by hand, so the binary download requires a published release.

### Manual download

Grab the artifacts from the [latest release](https://github.com/goniszewski/extmover/releases/latest) — no Xcode or Go needed:

```sh
# CLI (universal binary: Apple Silicon + Intel)
curl -LO https://github.com/goniszewski/extmover/releases/latest/download/extmover
curl -LO https://github.com/goniszewski/extmover/releases/latest/download/SHA256SUMS
grep ' extmover$' SHA256SUMS | shasum -a 256 -c -   # verify just the CLI
install -m 755 extmover ~/bin/extmover
extmover                                          # launches the TUI
```

**App**: the native macOS app (menu-bar popover + Manager window: Home dashboard with reclaim suggestions and Quick move, Links browser, Transfer, Space treemap). The DMG is a **local build**, not an automatically published release asset: run `make -C macos dmg` → `dist/Extmover-<version>.dmg`, open it, and drag Extmover to Applications. It is ad-hoc signed (no Apple Developer account): a downloaded copy prompts once — **right-click → Open** accepts it. Tip: downloading all release assets into one folder lets plain `shasum -a 256 -c SHA256SUMS` verify everything at once.

Optional Finder integration (right-click any folder → *Move to External*):

```sh
extmover service install
killall Finder
```

### Build from source

**Requirements:** macOS, Go 1.22+ (CLI) · Xcode (app)

```sh
git clone https://github.com/goniszewski/extmover.git
cd extmover
make build      # → bin/extmover
make install    # → ~/bin/extmover
```

App (dev build + shippable DMG):

```sh
make -C macos build        # → macos/build/DerivedData/.../Extmover.app
make -C macos dmg          # → dist/Extmover-<version>.dmg (ad-hoc signed)
open macos/build/DerivedData/Build/Products/Debug/Extmover.app
```

Details: [macos/README.md](macos/README.md).

## What it does

- **Move** any file or directory to an external disk; a symlink is left in its place
- **Undo** the most recent move, or **restore** an item back — both refuse loudly rather than partially apply
- **Repair** broken symlinks when a disk remounts under a different path
- **Verify** the external copy against the SHA-256 manifest written at move time
- **Status** — one truthful live read model per entry (`ok`, `offline`, `broken_symlink`, `broken_external`, `broken_both`)
- **Home dashboard** — measures known caches (npm, DerivedData, Homebrew…) and ranks what you could reclaim
- **Space analyzer** — survey any folder as an interactive treemap
- **Dry-run** — plan a move and get collision, readability, volume-identity, and capacity verdicts before anything is written
- **Crash recovery** — pending-move intents survive crashes; if the disk vanishes mid-copy the source is never touched
- **History** — an append-only JSONL journal of every lifecycle event
- **Finder Quick Action** — right-click any folder → *Move to External*

## How it works

```text
move <source> --to <disk>
  -> preflight (collisions, readability, volume identity, capacity)
  -> SHA-256 manifest of the source
  -> copy to <disk>/extmover/<name> (volume presence checked at every phase)
  -> verify the copy against the manifest
  -> swap the source for a symlink, register the entry, reclaim the original
```

`status` re-classifies every entry live, so `list`, `doctor`, the TUI, and the app can never disagree about what state a link is in.

## Commands

```sh
extmover                                        # TUI (default)
extmover move <src> --to <disk> [--dry-run] [--json]
extmover status | list | disks | doctor [--json]
extmover undo | restore | repair | verify | history ...
extmover plan <root>...                         # what could move out of these folders (read-only)
extmover presets --detected --sizes             # known safe-to-relocate locations
extmover analyze <path> --json                  # structured disk-usage survey
```

Full command reference, JSON output contract, and read-model semantics: **[docs/cli-reference.md](docs/cli-reference.md)** · man page: [docs/extmover.1](docs/extmover.1) · `extmover <command> --help`

## Documentation

- [Docs index](docs/README.md) — all guides, ADRs, and references
- [CLI reference](docs/cli-reference.md) — every command and the JSON contract
- [Architecture Decision Records](docs/adr/) — numbered design decisions
- [Security policy](SECURITY.md) — trust model and reporting
- [Contributing guide](CONTRIBUTING.md) — setup, ground rules, workflow
- [Changelog](CHANGELOG.md) — release history

## Data & safety

- Registry: `~/Library/Application Support/extmover/registry.json`; append-only journal: `journal.jsonl` next to it
- Hash-verified copies: SHA-256 manifests (hardware-accelerated on Apple Silicon) check content, size, mode, symlink targets, and xattrs before and after every copy
- The macOS app never writes the registry — only the CLI child process does, and only after explicit confirmation

### Known limitations (accepted risks, data-safe)

- A crash in the narrow window after a restore/undo untracks the entry but before the external copy is deleted leaves the external copy and its operation marker on disk with no registry entry pointing at them, so `repair --plan` (which works from registry entries) cannot see them. Nothing is lost — the restored copy at the source is complete and verified — but the orphaned external copy needs manual removal. Entry-independent residue scanning would close this; it is not implemented.
- Operation markers are derived from the registry's recorded source path. A hand-edited registry with a non-canonical source path (symlinks, `..` segments) can desynchronize marker paths from the real location; hand-editing the registry is outside the supported contract.
- Once an operation's first atomic rename runs, cancellation is deliberately not honored until the operation completes — a cancel cannot strand a half-published state. Ctrl-C during that (short) window waits for the operation to finish.

## Development

```sh
make build         # CLI → bin/extmover
make test          # Go tests
make -C macos all  # embed CLI, run Swift tests, build the app
```

CI runs locally first — run lint, tests, and build before pushing (see [AGENTS.md](AGENTS.md)). Architecture decisions live in [docs/adr/](docs/adr/). README screenshots regenerate from the synthetic fixtures in [docs/assets/fixtures/](docs/assets/fixtures/): home/space/tutorial via the app's DEBUG capture mode (see `macos/App/DebugCapture.swift`), links as a native window capture (AppKit-backed pickers don't render off-screen). The TUI stills and demo video are captured from a disposable demo home: the TUI runs in tmux inside a Terminal window, frames are grabbed with `screencapture -l` (immune to window occlusion) and assembled with ffmpeg.

## License

MIT — see [LICENSE](LICENSE).
