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

The screenshots use synthetic demo data (fictional user `demo`, disk "Samsung T7").

| Home — what you could reclaim | Links — everything you've moved |
| --- | --- |
| ![Home dashboard: reclaimable-space headline, donut chart, ranked suggestions with Quick move](docs/assets/home.png) | ![Links list: status chips, category tabs, warnings, disk capacity](docs/assets/links.png) |

| Space — interactive treemap | First-run tutorial |
| --- | --- |
| ![Space analyzer: treemap survey of a caches folder](docs/assets/space.png) | ![Tutorial window explaining the move-and-link loop, with a show-on-startup toggle](docs/assets/tutorial.png) |

## Quick start

### CLI

**Requirements:** macOS, Go 1.22+

```sh
git clone https://github.com/goniszewski/extmover.git
cd extmover
make build      # → bin/extmover
make install    # → ~/bin/extmover
extmover        # launches the TUI
```

Optional Finder integration (right-click any folder → *Move to External*):

```sh
extmover service install
killall Finder
```

### Native macOS app

A SwiftUI + AppKit app (menu-bar popover + Manager window) that bundles the CLI: a Home dashboard with measured reclaim suggestions and one-click Quick move, a Links browser with Verify/Restore/Repair, Transfer, and a Space treemap analyzer.

```sh
make -C macos build        # dev build → macos/build/DerivedData/.../Extmover.app
make -C macos dmg          # shippable self-signed DMG → dist/Extmover-<version>.dmg
open macos/build/DerivedData/Build/Products/Debug/Extmover.app
```

Requires Xcode (ad-hoc signing, local build only). The DMG is ad-hoc signed (no Apple Developer account): a locally created image opens directly; a downloaded copy prompts once — right-click → Open. Details: [macos/README.md](macos/README.md).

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

## Data & safety

- Registry: `~/Library/Application Support/extmover/registry.json`; append-only journal: `journal.jsonl` next to it
- Hash-verified copies: SHA-256 manifests (hardware-accelerated on Apple Silicon) check content, size, mode, symlink targets, and xattrs before and after every copy
- The macOS app never writes the registry — only the CLI child process does, and only after explicit confirmation

## Development

```sh
make build         # CLI → bin/extmover
make test          # Go tests
make -C macos all  # embed CLI, run Swift tests, build the app
```

CI runs locally only (private repository) — run lint, tests, and build before pushing. Architecture decisions live in [docs/adr/](docs/adr/). README screenshots regenerate from the synthetic fixtures in [docs/assets/fixtures/](docs/assets/fixtures/): home/space/tutorial via the app's DEBUG capture mode (see `macos/App/DebugCapture.swift`), links as a native window capture (AppKit-backed pickers don't render off-screen).

## License

MIT — see [LICENSE](LICENSE).
