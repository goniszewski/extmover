# ADR-0009: Release Engineering — Universal Binaries, Checksums, Homebrew, Uninstall

Date: 2026-10-09
Status: Accepted

## Context

The P2 milestone requires "Homebrew, universal binaries, signing/
notarization, checksums, non-destructive uninstall, and accurate docs."
This ADR covers the achievable subset: universal binaries, SHA-256
checksums, Homebrew formula, and non-destructive uninstall. Code signing
and notarization require an Apple Developer account and are deferred.

## Decision

### Universal binaries (Makefile `build-universal`)

Build separate arm64 and amd64 binaries via Go cross-compilation, then
merge with `lipo -create`. Output is a single Mach-O universal binary
that runs natively on both Apple Silicon and Intel Macs.

```
GOARCH=arm64 go build -o dist/extmover-arm64 ./cmd/extmover
GOARCH=amd64 go build -o dist/extmover-amd64 ./cmd/extmover
lipo -create -output dist/extmover dist/extmover-arm64 dist/extmover-amd64
```

### SHA-256 checksums (Makefile `checksums`)

Generate `SHA256SUMS` in the dist directory using `shasum -a 256`.
Users verify downloads with `shasum -a 256 -c SHA256SUMS`.

### Release archive (Makefile `dist`)

Target `dist` produces:
- `extmover` — universal binary
- `extmover-<version>-darwin-universal.tar.gz` — gzipped archive
- `SHA256SUMS` — checksums for all artifacts

### Homebrew formula (`Formula/extmover.rb`)

Standard Homebrew formula that installs the prebuilt universal binary.
Includes:
- macOS dependency declaration
- Informative caveats about backup safety
- Test block verifying version and JSON contract

~~The formula's SHA-256 is a placeholder to be replaced at release time
with the actual tarball checksum.~~ Superseded by ADR-0015: the CI release
workflow now writes the real SHA-256 via `scripts/formula.sh` and commits
it to `main`; `make formula-check` fails on any placeholder stub.

### Non-destructive uninstall (Makefile `uninstall`)

Removes only:
- The binary at `~/bin/extmover`
- The Finder Quick Action workflow

**Never touches:**
- Registry (`~/Library/Application Support/extmover/registry.json`)
- Journal (`~/Library/Application Support/extmover/journal.jsonl`)
- Manifests (`~/Library/Application Support/extmover/manifests/`)
- Pending-move records (`~/Library/Application Support/extmover/pending-moves/`)
- Any relocated data or symlinks

Users who want full removal must manually delete the application
support directory. This prevents accidental data loss.

### Deferred: signing & notarization

Requires Apple Developer account ($99/year). The Makefile and formula
are structured to accommodate signing when available:
- `codesign --sign "Developer ID Application" dist/extmover`
- `xcrun notarytool submit dist/*.tar.gz`

## Consequences

- Users on both Apple Silicon and Intel Macs get a single binary.
- Release artifacts are verifiable via SHA-256 checksums.
- Homebrew installation is available (after tap publication).
- Uninstall is safe by default — data is never at risk.
- CI/CD can invoke `make dist` for automated releases.
