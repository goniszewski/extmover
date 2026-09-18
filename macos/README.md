# Extmover for macOS (read-only MenuBarExtra shell)

Native SwiftUI menu-bar app (`macOS 13+`) that bundles the Go CLI and renders
its read-only read models. This first app slice is deliberately **read-only**:
it runs only `version --json`, `status --json`, and `disks --json`. Move,
Restore, Repair, and Forget controls come later; the registry is only ever
written by the CLI child process, never by this app.

## Build and run

```sh
make -C macos all          # builds CLI (GOMODCACHE override), runs tests, builds app
open macos/build/DerivedData/Build/Products/Debug/Extmover.app
```

- Requires Xcode with a macOS SDK. Signing is ad-hoc (`-` identity) — local
  build only, no distribution readiness is implied or claimed.
- The Go CLI is embedded after `xcodebuild` by the `assemble` step in
  `macos/Makefile` (ad-hoc-signed at `<bundle>/Contents/Resources/cli/extmover`,
  then the bundle is re-sealed); `make -C macos build` is the entry point.
- This host's default Go module cache is corrupted; `GOMODCACHE`
  defaults to the documented workaround override in `macos/Makefile`.

## What the app shows

- A `MenuBarExtra(.window)` panel: verdict line, one row per registry entry
  with its state chip, per-disk capacity cards, last-checked time, and the
  actions Refresh (⌘R), Open Manager (⌘O), Settings (⌘,), Quit (⌘Q).
- A regular manager window with the same truth as a table.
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
- Single instance: a second launch activates the existing app and exits.
- Unknown additive JSON fields are ignored (the contract's consumer rule).
- `LSUIElement` agent app; hiding or removing the menu bar extra never
  corrupts state — the manager window shows the same data.

## Permissions (TCC)

The first check on a removable disk triggers macOS's removable-volumes
prompt (`NSRemovableVolumesUsageDescription` in `Info.plist`). Grant it, or
reset with:

```sh
tccutil reset SystemPolicyRemovableVolumes dev.goniszewski.extmover.app
```

## Debug affordances (DEBUG builds only)

`--fixture-version <file> --fixture-status <file> --fixture-disks <file>`
launch arguments serve golden JSON fixture files instead of spawning the CLI
(same decode path), useful for screenshots and UI states.

## Layout

```
macos/
  Makefile                    cli / build / test orchestration
  Extmover.xcodeproj          hand-maintained project (filesystem-synchronized groups)
  App/                        SwiftUI app sources + Info.plist
  Tests/                      XCTest suites + golden JSON fixtures
  CLI/extmover                built Go binary (not committed)
```
