import AppKit
import SwiftUI

@main
struct ExtmoverApp: App {
    @NSApplicationDelegateAdaptor(AppDelegate.self) private var delegate

    var body: some Scene {
        Settings {
            SettingsView()
                .environmentObject(delegate.app)
        }
    }
}

/// Owns the AppState lifetime and the launch sequence: single-instance
/// guard, version handshake, and the mount watcher. The Manager window is
/// AppKit-owned (ManagerWindowController) and is never opened at launch:
/// the status item is the only surface launch shows.
@MainActor
final class AppDelegate: NSObject, NSApplicationDelegate {
    let app: AppState
    private let managerWindow: ManagerWindowController
    private var mountWatcher: MountWatcher?
    private var statusBarController: StatusBarController?

    /// The single Manager-opening entry point: the popover's Manager
    /// button and the Finder reopen handler both call it. Injectable so
    /// tests can record calls; wired to the real opener in init (after
    /// super.init, since it needs self).
    var openManager: () -> Void = {}

    override init() {
        app = AppState.bootstrap()
        managerWindow = ManagerWindowController(app: app)
        super.init()
        openManager = { [weak self] in
            guard let self = self else { return }
            self.managerWindow.open()
        }
    }

    func applicationDidFinishLaunching(_ notification: Notification) {
        // Under XCTest the host app must not run its own launch sequence:
        // a synchronous child wait inside the launch notification deadlocks
        // the test runner (tests would be pumped from within waitUntilExit
        // on the main thread). Tests drive AppState directly.
        if Self.isRunningTests { return }
        // A second launch activates the existing instance and exits; two
        // instances would mean two mount watchers and duplicated refreshes.
        if SingleInstance.enforce(bundleID: Bundle.main.bundleIdentifier ?? "dev.goniszewski.extmover.app") {
            exit(0)
        }
        statusBarController = StatusBarController(app: app, openManager: { [weak self] in
            self?.openManager()
        })
        DispatchQueue.main.async { [app] in
            app.startIfNeeded()
        }
        mountWatcher = MountWatcher { [weak self] in
            self?.app.requestRefresh()
        }
        // Launch opens no window; the Manager is reached through the status
        // item, and a Finder reopen brings it back.
        #if DEBUG
        if DebugCapture.requested() {
            DebugCapture.runAndTerminate(app: app)
        }
        #endif
    }

    /// Extmover monitors disks in the background. Closing its windows
    /// must never end the status watcher; Quit is the explicit exit path.
    func applicationShouldTerminateAfterLastWindowClosed(_ sender: NSApplication) -> Bool {
        false
    }

    /// Finder sends a reopen event to a running agent instead of relaunching
    /// it. Opening Extmover again is the recovery path when macOS hides the
    /// status item: it always brings the Manager back.
    func applicationShouldHandleReopen(_ sender: NSApplication, hasVisibleWindows flag: Bool) -> Bool {
        openManager()
        return false
    }

    /// Routes to the live app delegate's opener for default closures that
    /// cannot capture it (PanelView's default, the status item's default).
    /// No-op when Extmover's delegate is not installed, as in the hosted
    /// test runner.
    static func openManagerWindow() {
        (NSApp.delegate as? AppDelegate)?.openManager()
    }

    static let isRunningTests = ProcessInfo.processInfo.environment["XCTestConfigurationFilePath"] != nil
        || ProcessInfo.processInfo.environment["XCTestBundlePath"] != nil
        || NSClassFromString("XCTestCase") != nil
}

/// Shared helpers for opening system scenes on the macOS 13 deployment
/// target (the modern environment actions are macOS 14+).
enum SystemScenes {
    static func openSettings() {
        // A status popover does not reliably activate its app. Invoke
        // the real Settings menu item (the same command as Command-comma)
        // after activation instead of relying on an undocumented selector.
        NSApp.activate(ignoringOtherApps: true)
        DispatchQueue.main.async {
            if let item = settingsMenuItem(in: NSApp.mainMenu), let action = item.action {
                NSApp.sendAction(action, to: item.target, from: item)
            }
            raiseWindow(matching: { window in
                window.title.localizedCaseInsensitiveContains("settings")
                    || window.identifier?.rawValue.localizedCaseInsensitiveContains("settings") == true
            })
        }
    }

    private static func raiseWindow(matching predicate: (NSWindow) -> Bool) {
        guard let window = NSApp.windows.first(where: predicate) else { return }
        if window.isMiniaturized { window.deminiaturize(nil) }
        window.makeKeyAndOrderFront(nil)
        window.orderFrontRegardless()
    }

    private static func settingsMenuItem(in menu: NSMenu?) -> NSMenuItem? {
        guard let menu else { return nil }
        for item in menu.items {
            if item.keyEquivalent == "," { return item }
            if let nested = settingsMenuItem(in: item.submenu) { return nested }
        }
        return nil
    }
}
