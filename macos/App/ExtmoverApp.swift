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
        .commands {
            CommandGroup(after: .newItem) {
                Button("Open Manager") {
                    AppDelegate.openManagerWindow()
                }
                .keyboardShortcut("o")
            }
        }
    }
}

/// Owns the AppState lifetime and the launch sequence: single-instance
/// guard, version handshake, and the mount watcher. The Manager window is
/// AppKit-owned (ManagerWindowController); the status item remains available
/// beside the regular Dock and app-menu entry points.
@MainActor
final class AppDelegate: NSObject, NSApplicationDelegate {
    let app: AppState
    private let managerWindow: ManagerWindowController
    private let aboutWindow: AboutWindowController
    private let tutorialWindow: TutorialWindowController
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
        aboutWindow = AboutWindowController(app: app)
        tutorialWindow = TutorialWindowController()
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
        // A second launch activates the existing instance, asks
        // LaunchServices to reopen it — bringing its Manager back through
        // the reopen handler — and exits. The early return keeps this
        // duplicate from installing its own status item or mount watcher;
        // the brief grace period lets LaunchServices take the hand-off
        // before the process goes away.
        if SingleInstance.enforce(bundleID: Bundle.main.bundleIdentifier ?? "dev.goniszewski.extmover.app") {
            DispatchQueue.main.asyncAfter(deadline: .now() + 0.5) { exit(0) }
            return
        }
        // "About Extmover" opens our own About window (author, source
        // repository, license) instead of the generic system panel. The
        // SwiftUI scene graph builds the main menu, so retarget on the
        // next runloop turn, once the menu exists. If the item cannot be
        // found, the standard panel keeps working untouched.
        DispatchQueue.main.async { [weak self] in
            guard let self else { return }
            guard let item = AboutWindowController.standardAboutMenuItem(in: NSApp.mainMenu) else { return }
            item.target = self
            item.action = #selector(AppDelegate.showAbout(_:))
        }
        statusBarController = StatusBarController(app: app, openManager: { [weak self] in
            self?.openManager()
        })
        DispatchQueue.main.async { [app] in
            // The handshake runs its children off the main actor under
            // the bounded read path; the actor stays responsive.
            Task { await app.startIfNeeded() }
        }
        mountWatcher = MountWatcher { [weak self] in
            self?.app.requestRefresh()
        }
        // A regular app must present a focused window when launched from Finder.
        // The status item remains available after the Manager is closed.
        DispatchQueue.main.async { [weak self] in
            self?.openManager()
        }
        // First-run onboarding: the quick tutorial opens over the Manager
        // unless the user opted out — the toggle lives in the tutorial
        // window itself and in Settings, and persists across launches.
        // Dispatched after the Manager open so the tutorial ends frontmost.
        // A debug capture run never shows it: the capture renders the
        // tutorial off-screen itself and terminates.
        #if DEBUG
        let isCapturing = DebugCapture.requested()
        #else
        let isCapturing = false
        #endif
        if TutorialLaunch.shouldShowOnLaunch() && !isCapturing {
            DispatchQueue.main.async { [weak self] in
                self?.tutorialWindow.open()
            }
        }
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

    /// Finder sends a reopen event to a running app instead of relaunching
    /// it. Opening Extmover again always brings the Manager back.
    func applicationShouldHandleReopen(_ sender: NSApplication, hasVisibleWindows flag: Bool) -> Bool {
        openManager()
        return false
    }

    /// The retargeted About menu item's action: opens the app-owned
    /// About window rather than the standard system panel.
    @objc func showAbout(_ sender: Any?) {
        aboutWindow.open()
    }

    /// Opens the quick tutorial on demand (Settings' "Show Tutorial
    /// Now" button), independent of the launch-time opt-out.
    func openTutorial() {
        tutorialWindow.open()
    }

    /// Routes to the live app delegate's opener for default closures that
    /// cannot capture it (PanelView's default, the status item's default).
    /// No-op when Extmover's delegate is not installed, as in the hosted
    /// test runner.
    static func openManagerWindow() {
        (NSApp.delegate as? AppDelegate)?.openManager()
    }

    /// The tutorial's on-demand router, mirroring openManagerWindow().
    static func openTutorialWindow() {
        (NSApp.delegate as? AppDelegate)?.openTutorial()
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
