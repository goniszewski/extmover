# Extmover for macOS

Native AppKit + SwiftUI app (`macOS 13+`) with a regular Dock/app-menu presence
and a native status item with a popover (not `MenuBarExtra`)
that bundles the Go CLI and renders its read models. The app shells out to
the CLI for every operation — the registry is only ever written by the CLI
child process, never by this app.

## What the app does

- **Read**: `version --json`, `status --json`, `disks --json` for the panel
  and Manager window; `verify --json`, `history --json`, `repair --plan --json`
  for per-entry diagnostics.
- **Write** (explicit confirmation required): Move… (file/folder picker +
  disk selector), Restore (with keep-copy toggle), Repair (relink broken
  symlink), Undo (reverse latest move). Every write command goes through
  an allowlist enum (`WriteCommand`) — no caller-supplied verbs or flags.
  Flag-shaped arguments are refused before spawn.

## Safety model

- **Contract handshake**: all surfaces (read and write) stay disabled until
  `version --json` passes. Fails closed on version mismatch.
- **Explicit confirmation**: every mutating operation requires a confirmation
  dialog. The app never runs write commands implicitly.
- **Entry safety flags**: Restore and Repair buttons are gated on the CLI's
  `restore_safe` / `repair_safe` flags from `status --json`.
- **Bounded execution**: write commands use the same bounded runner as
  diagnostics — timeout, output caps, cancellation, owned-child TERM/KILL.
- **Dry-run disambiguation**: the mutating repair decoder refuses envelopes
  carrying `dry_run: true` (the read-only plan form).

## Build and run

```sh
make -C macos all          # builds CLI, runs tests, builds app
open macos/build/DerivedData/Build/Products/Debug/Extmover.app
```

- Requires Xcode with a macOS SDK. Signing is ad-hoc (`-` identity) — no
  Apple Developer account (see `docs/adr/0009`; Developer ID signing and
  notarization stay deferred).
- The Go CLI is embedded after `xcodebuild` by the `assemble` step in
  `macos/Makefile` (ad-hoc-signed at `<bundle>/Contents/Resources/cli/extmover`,
  then the bundle is re-sealed); `make -C macos build` is the entry point.
- The CLI build uses the default Go module cache — no `GOMODCACHE`
  override (a host-specific workaround was removed; it broke the build
  on every other machine).

## Distribution (self-signed DMG)

```sh
make -C macos dmg          # Release build → ad-hoc sign → dist/Extmover-<version>.dmg
```

Produces `dist/Extmover-<version>.dmg` (gitignored artifact directory) with
the Release-built app and an `Applications` symlink for drag-install. The
app, the embedded CLI, and the DMG file itself are all ad-hoc signed, and
`dist/SHA256SUMS` is refreshed so the artifact is verifiable with
`shasum -a 256 -c dist/SHA256SUMS`.

Gatekeeper behavior, stated truthfully: a locally created DMG carries no
quarantine flag, so it opens directly. A copy downloaded by someone else
prompts once — **right-click → Open** accepts the ad-hoc signature (or
`xattr -d com.apple.quarantine` on the app). This is not Developer ID
signing and not notarization; it identifies the build as yours, nothing
more.

## What the app shows

- A native status item in the menu bar with a compact popover: verdict,
  link-state distribution, disk/link counts, last-checked time, and the
  actions Refresh (⌘R), Open Manager (⌘O), Settings (⌘,), Quit (⌘Q).
- A Manager window with the same truth as a table, opened at launch or from
  the popover, File menu, or Dock.
- Five states from `status --json`, each rendered as word + symbol + color:
  `ok` Linked · `offline` Sleeping · `broken_symlink` Link broken ·
  `broken_external` Copy missing · `broken_both` Link and copy broken.

## Behavior

- At launch the app runs `version --json` against the bundled binary and
  **fails closed** on any contract version other than `v1`: the panel shows
  expected and received versions and every operation surface stays disabled
  until the handshake passes (Retry re-runs it).
- Mount/unmount/volume-rename notifications from `NSWorkspace` coalesce into
  one debounced refresh (0.5 s window) — no polling.
- Regular app: launch opens the Manager and installs the status item.
  Open Manager is also available from the File menu (⌘O), the popover,
  and Finder/Dock reopening. Closing the Manager or Settings leaves status
  monitoring running; Quit is the explicit exit path.
- Single instance: Finder reopening a running app brings back the Manager;
  a direct second process activates the existing app and exits.
- Unknown additive JSON fields are ignored (the contract's consumer rule).

## Permissions (TCC)

The first check on a removable disk triggers macOS's removable-volumes
prompt (`NSRemovableVolumesUsageDescription` in `Info.plist`). Grant it, or
reset with:

```sh
tccutil reset SystemPolicyRemovableVolumes dev.goniszewski.extmover.app
```

## Debug affordances (DEBUG builds only)

`--fixture-version <file> --fixture-status <file> --fixture-disks <file>
--fixture-presets <file>` launch arguments serve golden JSON fixture files
instead of spawning the CLI (same decode path), useful for screenshots and
UI states; `--fixture-verify/--fixture-history/--fixture-plan/--fixture-analyze`
serve the diagnostic seams. `--debug-capture <dir>` renders the Manager,
panel, Home dashboard, Space analyzer, and tutorial window to PNGs off-screen
and terminates — see `docs/assets/fixtures/` for the README screenshot set.

## Layout

```
macos/
  Makefile                    cli / build / test orchestration
  Extmover.xcodeproj          hand-maintained project (filesystem-synchronized groups)
  App/                        SwiftUI app sources + Info.plist
  Tests/                      XCTest suites + golden JSON fixtures
  CLI/extmover                built Go binary (not committed)
```
