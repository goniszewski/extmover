import AppKit
import SwiftUI

/// AppKit owns the About window, mirroring ManagerWindowController: one
/// reused NSWindow hosting AboutView in an NSHostingController. The app
/// delegate retargets the system About menu item to open(), so
/// "About Extmover" shows this window instead of the generic panel.
@MainActor
final class AboutWindowController {
    static let windowTitle = "About Extmover"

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
    /// without materializing the real AboutView-hosting window.
    func installWindowForTesting(_ window: NSWindow) {
        self.window = window
    }
    #endif

    /// Activates the app and brings the single About window forward,
    /// creating it on first use. A closed window is kept alive
    /// (isReleasedWhenClosed below) so the next open restores it as-is.
    func open() {
        activating.activateIgnoringOtherApps()
        let window = self.window ?? makeWindow()
        if window.isMiniaturized { window.deminiaturize(nil) }
        window.makeKeyAndOrderFront(nil)
        window.orderFrontRegardless()
    }

    private func makeWindow() -> NSWindow {
        let window = NSWindow(contentViewController: NSHostingController(
            rootView: AboutView(app: app)))
        window.title = Self.windowTitle
        window.isReleasedWhenClosed = false
        // An About window is transient information: close button only.
        window.styleMask.remove(.miniaturizable)
        window.styleMask.remove(.resizable)
        window.setContentSize(NSSize(width: 440, height: 440))
        window.center()
        self.window = window
        return window
    }

    /// The system About menu item: the one whose action is the standard
    /// about-panel selector, wherever it nests in the menu hierarchy.
    /// Returns nil when the menu (or the item) is absent, so a caller
    /// can fall back to the standard panel untouched.
    static func standardAboutMenuItem(in menu: NSMenu?) -> NSMenuItem? {
        guard let menu else { return nil }
        for item in menu.items {
            if item.action == #selector(NSApplication.orderFrontStandardAboutPanel(_:)) {
                return item
            }
            if let found = standardAboutMenuItem(in: item.submenu) {
                return found
            }
        }
        return nil
    }
}
