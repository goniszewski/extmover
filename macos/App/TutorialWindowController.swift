import AppKit
import SwiftUI

/// AppKit owns the tutorial window, mirroring AboutWindowController:
/// one reused NSWindow hosting TutorialView in an NSHostingController.
/// The app delegate opens it at launch when TutorialLaunch allows, and
/// Settings reopens it on demand through the same open().
@MainActor
final class TutorialWindowController {
    static let windowTitle = "Welcome to Extmover"

    private let activating: any ManagerActivating
    private var window: NSWindow?

    init(activating: any ManagerActivating = NSApplication.shared) {
        self.activating = activating
    }

    #if DEBUG
    /// Test seam: installs a pre-built window (typically a recording
    /// NSWindow subclass) so model tests observe open()'s ordering calls
    /// without materializing the real TutorialView-hosting window.
    func installWindowForTesting(_ window: NSWindow) {
        self.window = window
    }
    #endif

    /// Activates the app and brings the single tutorial window forward,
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
            rootView: TutorialView(onDismiss: { [weak self] in self?.window?.close() })))
        window.title = Self.windowTitle
        window.isReleasedWhenClosed = false
        // A transient onboarding window: close button only.
        window.styleMask.remove(.miniaturizable)
        window.styleMask.remove(.resizable)
        window.setContentSize(NSSize(width: 520, height: 400))
        window.center()
        self.window = window
        return window
    }
}
