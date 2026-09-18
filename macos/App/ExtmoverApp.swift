import AppKit
import SwiftUI

@main
struct ExtmoverApp: App {
    @NSApplicationDelegateAdaptor(AppDelegate.self) private var delegate
    @AppStorage("showMenuBarExtra") private var showMenuBarExtra = true

    var body: some Scene {
        MenuBarExtra(isInserted: $showMenuBarExtra) {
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

    func applicationWillFinishLaunching(_ notification: Notification) {
        // A second launch activates the existing instance and exits; two
        // instances would mean two mount watchers and duplicated refreshes.
        if SingleInstance.enforce(bundleID: Bundle.main.bundleIdentifier ?? "dev.goniszewski.extmover.app") {
            exit(0)
        }
    }

    func applicationDidFinishLaunching(_ notification: Notification) {
        // Under XCTest the host app must not run its own launch sequence:
        // a synchronous child wait inside the launch notification deadlocks
        // the test runner (tests would be pumped from within waitUntilExit
        // on the main thread). Tests drive AppState directly.
        if Self.isRunningTests { return }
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

    static let isRunningTests = NSClassFromString("XCTestCase") != nil
}

/// Shared helpers for opening system scenes on the macOS 13 deployment
/// target (the modern environment actions are macOS 14+).
enum SystemScenes {
    static func openSettings() {
        if #available(macOS 14.0, *) {
            NSApp.activate()
            NSApp.sendAction(Selector(("showSettingsWindow:")), to: nil, from: nil)
        } else {
            NSApp.activate(ignoringOtherApps: true)
            NSApp.sendAction(Selector(("showSettingsWindow:")), to: nil, from: nil)
        }
    }
}
