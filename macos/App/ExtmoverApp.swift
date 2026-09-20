import AppKit
import SwiftUI

@main
struct ExtmoverApp: App {
    @NSApplicationDelegateAdaptor(AppDelegate.self) private var delegate

    var body: some Scene {
        MenuBarExtra(isInserted: .constant(true)) {
            PanelView()
                .environmentObject(delegate.app)
        } label: {
            MenuBarLabel(app: delegate.app)
        }
        .menuBarExtraStyle(.window)

        Window("Extmover Manager", id: "manager") {
            ManagerView()
                .environmentObject(delegate.app)
        }

        Settings {
            SettingsView()
                .environmentObject(delegate.app)
        }
    }
}

/// The menu bar extra's icon: a template-style system symbol the system
/// recolors for every menu bar appearance. The accessibility label carries
/// the state in words so VoiceOver announces it without opening anything.
/// DEBUG only: `--debug-open-manager` opens the manager window at launch so
/// the UI can be inspected without UI scripting.
struct MenuBarLabel: View {
    let app: AppState
    @Environment(\.openWindow) private var openWindow

    var body: some View {
        Image(systemName: app.menuBarSymbol)
            .accessibilityLabel(app.menuBarAccessibilityLabel)
            .onAppear {
                #if DEBUG
                if ProcessInfo.processInfo.arguments.contains("--debug-open-manager") {
                    DispatchQueue.main.async {
                        NSApp.activate(ignoringOtherApps: true)
                        openWindow(id: "manager")
                    }
                }
                if ProcessInfo.processInfo.arguments.contains("--debug-open-settings") {
                    DispatchQueue.main.async {
                        SystemScenes.openSettings()
                    }
                }
                #endif
            }
    }
}

/// Owns the AppState lifetime and the launch sequence: single-instance
/// guard, version handshake, and the mount watcher.
@MainActor
final class AppDelegate: NSObject, NSApplicationDelegate {
    let app: AppState
    private var mountWatcher: MountWatcher?

    override init() {
        app = AppState.bootstrap()
        super.init()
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
        DispatchQueue.main.async { [app] in
            app.startIfNeeded()
        }
        mountWatcher = MountWatcher { [weak self] in
            self?.app.requestRefresh()
        }
        #if DEBUG
        if DebugCapture.requested() {
            DebugCapture.runAndTerminate(app: app)
        }
        #endif
    }

    /// Extmover is a menu-bar agent. Closing its manager or settings window
    /// must never end the status watcher; Quit is the explicit exit path.
    func applicationShouldTerminateAfterLastWindowClosed(_ sender: NSApplication) -> Bool {
        false
    }

    static let isRunningTests = ProcessInfo.processInfo.environment["XCTestConfigurationFilePath"] != nil
        || ProcessInfo.processInfo.environment["XCTestBundlePath"] != nil
        || NSClassFromString("XCTestCase") != nil
}

/// Shared helpers for opening system scenes on the macOS 13 deployment
/// target (the modern environment actions are macOS 14+).
enum SystemScenes {
    static func openManager(openWindow: OpenWindowAction) {
        openWindow(id: "manager")
        activateAndRaiseWindow(titled: "Extmover Manager")
    }

    static func openSettings() {
        // A MenuBarExtra panel does not reliably activate its agent. Invoke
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


    private static func activateAndRaiseWindow(titled title: String) {
        NSApp.activate(ignoringOtherApps: true)
        DispatchQueue.main.async {
            raiseWindow(matching: { $0.title == title })
            // SwiftUI can create the scene one run-loop later on first use.
            DispatchQueue.main.asyncAfter(deadline: .now() + 0.1) {
                raiseWindow(matching: { $0.title == title })
            }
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
