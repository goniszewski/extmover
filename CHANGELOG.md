# Changelog

All notable changes to Extmover will be documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

### Added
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

### Fixed
- Transfer view now offers only real CLI modes; writes chain truthfully
  through the CLI child process.
- Preset detection skips symlinked preset paths.
- Restore refuses retargeted symlinks and operation markers.
- Full-pill tab hit areas in the Manager window; collapse recommendations
  behind a toggle.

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
