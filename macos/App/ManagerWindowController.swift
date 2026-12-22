import AppKit
import SwiftUI

/// The activation floor ManagerWindowController.open() demands: the
/// Manager must be foregroundable even when another app is active — a
/// status-popover button click does not activate the app (see
/// SystemScenes.openSettings). Injectable so model tests can record the
/// call without asserting native focus behavior; the production default
/// is NSApp itself.
protocol ManagerActivating {
    func activateIgnoringOtherApps()
}

extension NSApplication: ManagerActivating {
    func activateIgnoringOtherApps() { activate(ignoringOtherApps: true) }
}

/// AppKit owns the Manager window: one reused NSWindow hosting ManagerView
/// in an NSHostingController. Opening it never depends on a SwiftUI scene
/// or on a SwiftUI window scene. The popover, File menu, and Finder reopen
/// event all call open(), and
/// repeated calls always bring forward the same window.
@MainActor
final class ManagerWindowController {
    static let windowTitle = "Extmover Manager"

    private let app: AppState
    private let activating: any ManagerActivating
    private var window: NSWindow?

    init(app: AppState, activating: any ManagerActivating = NSApplication.shared) {
        self.app = app
        self.activating = activating
    }

    #if DEBUG
    /// Test seam: installs a pre-built window (typically a recording
    /// NSWindow subclass) so model tests observe open()'s ordering calls
    /// without materializing the real ManagerView-hosting window.
    func installWindowForTesting(_ window: NSWindow) {
        self.window = window
    }
    #endif

    /// Activates the app and brings the single Manager window forward,
    /// creating it on first use. A closed window is kept alive (see
    /// isReleasedWhenClosed below) so the next open restores it as-is.
    func open() {
        activating.activateIgnoringOtherApps()
        let window = self.window ?? makeWindow()
        if window.isMiniaturized { window.deminiaturize(nil) }
        window.makeKeyAndOrderFront(nil)
        window.orderFrontRegardless()
    }

    private func makeWindow() -> NSWindow {
        let window = NSWindow(contentViewController: NSHostingController(
            rootView: ManagerView().environmentObject(app)))
        window.title = Self.windowTitle
        // Only Quit ends the app; a closed Manager must stay reusable.
        window.isReleasedWhenClosed = false
        // The Manager is a browsing window: open it large enough for the
        // toolbar, filter bar, category chips and list to breathe, and
        // never allow shrinking below a usable floor. The default is
        // clamped to the visible screen frame so small displays still get
        // a fully on-screen window.
        let visible = NSApp.keyWindow?.screen?.visibleFrame
            ?? NSScreen.screens.first?.visibleFrame
        let maxWidth = max(640, (visible?.width ?? 1440) - 80)
        let maxHeight = max(480, (visible?.height ?? 900) - 80)
        window.setContentSize(NSSize(width: min(820, maxWidth),
                                     height: min(780, maxHeight)))
        window.contentMinSize = NSSize(width: 640, height: 480)
        window.center()
        self.window = window
        return window
    }
}
