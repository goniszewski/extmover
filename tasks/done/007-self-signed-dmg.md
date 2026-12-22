# Ship a self-signed DMG for the macOS app

The app was local-build-only (ad-hoc signed Debug bundle in DerivedData).
Users had no installable artifact.

**Proposed change**
- `make -C macos dmg`: Release build → ad-hoc sign (app, embedded CLI, DMG
  file) → `dist/Extmover-<version>.dmg` with an Applications symlink →
  refresh `dist/SHA256SUMS`
- Document Gatekeeper behavior truthfully (local image opens directly;
  downloaded copy: right-click → Open)
- Developer ID signing + notarization remain deferred (ADR-0009, no Apple
  Developer account)

## Resolution — DONE (verified 2026-12-22)

Implemented in `macos/Makefile`: the build is parameterized by `CONFIG`
(Debug default for the dev loop; `dmg` forces Release), and the new `dmg`
target stages app + Applications symlink, creates the UDZO image with
hdiutil, ad-hoc signs the DMG file, verifies it (`hdiutil verify` VALID,
`codesign --verify` OK), and refreshes checksums. The root `checksums`
target was fixed to exclude SHA256SUMS itself (a self-referential line
would fail `shasum -c`). Verified end-to-end: mounted image contains the
Release app whose signature verifies `--deep --strict`, and the embedded
CLI answers `version --json`. Docs: `macos/README.md` (Distribution
section), root README quick start, this board entry. Full Swift suite
296/296 green; registry/journal canary byte-identical.

Artifact: `dist/Extmover-<version>.dmg` (gitignored; upload to a GitHub
release manually when tagging).
