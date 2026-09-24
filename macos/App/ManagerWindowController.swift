import AppKit
import SwiftUI

/// AppKit owns the Manager window: one reused NSWindow hosting ManagerView
/// in an NSHostingController. Opening it never depends on a SwiftUI scene
/// or on an app menu, which is what a menu-bar-only (LSUIElement) agent
/// needs — the popover and the Finder reopen event both call open(), and
/// repeated calls always bring forward the same window.
@MainActor
final class ManagerWindowController {
    static let windowTitle = "Extmover Manager"

    private let app: AppState
    private var window: NSWindow?

    init(app: AppState) {
        self.app = app
    }

    /// Activates the app and brings the single Manager window forward,
    /// creating it on first use. A closed window is kept alive (see
    /// isReleasedWhenClosed below) so the next open restores it as-is.
    func open() {
        NSApp.activate(ignoringOtherApps: true)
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
        window.center()
        self.window = window
        return window
    }
}
