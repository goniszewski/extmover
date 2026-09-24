# Extmover for macOS (menu-bar-only status item shell)

Native AppKit + SwiftUI app (`macOS 13+`) running as a menu-bar-only
(`LSUIElement`) agent: a native status item and popover (not `MenuBarExtra`)
that bundles the Go CLI and renders its read-only read models. This first
app slice is deliberately **read-only**:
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

- A native status item in the menu bar with a compact popover: verdict,
  link-state distribution, disk/link counts, last-checked time, and the
  actions Refresh (⌘R), Open Manager (⌘O), Settings (⌘,), Quit (⌘Q).
- A Manager window with the same truth as a table, opened from the popover;
  there is no Dock icon.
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
- Menu-bar-only agent (`LSUIElement`): launch opens no window and shows
  only the status item, which is re-inserted on every launch. The Manager
  is opened from the popover (Open Manager, ⌘O). The app menu appears only
  while an Extmover window is active and is not an access path. Closing
  the Manager or Settings leaves status monitoring running; Quit in the
  popover is the explicit exit path.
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
