import AppKit

/// Single-instance behavior: a second launch activates the existing
/// instance, asks LaunchServices to reopen it — which brings its Manager
/// back through the app's reopen handler — and exits. Mount watchers and
/// refresh state must not double up. (Standalone CLI/TUI/Finder-service
/// processes are not affected by this — the guard only considers apps with
/// this app's bundle identifier.)
enum SingleInstance {
    protocol RunningAppLike {
        var bundleIdentifier: String? { get }
        var processIdentifier: pid_t { get }
        var bundleURL: URL? { get }
        /// AppKit's own liveness bookkeeping: a terminated entry can linger
        /// in the workspace's running list and must never be an owner.
        var isTerminated: Bool { get }
        func activateApp()
    }

    /// Returns another live running application with the same bundle
    /// identifier, excluding the current process; nil when this process is
    /// the only live instance. Terminated entries are never owners — a
    /// hand-off to one would exit this duplicate while no live instance
    /// exists.
    static func existingInstance(bundleID: String, currentPID: pid_t, runningApps: [RunningAppLike]) -> RunningAppLike? {
        runningApps.first {
            $0.bundleIdentifier == bundleID
                && $0.processIdentifier != currentPID
                && !$0.isTerminated
        }
    }

    /// Hands the launch off to the already-running instance and returns
    /// true when the caller should exit.
    static func enforce(bundleID: String) -> Bool {
        enforce(bundleID: bundleID,
                currentPID: ProcessInfo.processInfo.processIdentifier,
                runningApps: NSWorkspace.shared.runningApplications,
                requestReopen: requestReopenViaLaunchServices)
    }

    /// Injectable form: activate the matching instance and request exactly
    /// one reopen of its bundle — the same reopen path a Finder re-open
    /// takes — so its Manager comes back even when it was closed. Without a
    /// resolvable bundle URL only the activation floor remains. An owner
    /// that terminates during the activation cancels the hand-off; this
    /// launch then proceeds as the owner.
    static func enforce(bundleID: String,
                        currentPID: pid_t,
                        runningApps: [RunningAppLike],
                        requestReopen: (URL) -> Void) -> Bool {
        guard let other = existingInstance(bundleID: bundleID,
                                           currentPID: currentPID,
                                           runningApps: runningApps) else { return false }
        other.activateApp()
        if other.isTerminated {
            // The owner died during the hand-off: a reopen request aimed
            // at its bundle would make LaunchServices start yet another
            // process, so this launch proceeds as the owner instead.
            return false
        }
        if let url = other.bundleURL {
            requestReopen(url)
        }
        return true
    }

    /// Asks LaunchServices to open the running instance's bundle. For an
    /// already-running app LaunchServices delivers a reopen event instead
    /// of starting a second process; the event originates from
    /// LaunchServices, so no Apple-events (TCC) permission is involved.
    static func requestReopenViaLaunchServices(to bundleURL: URL) {
        let configuration = NSWorkspace.OpenConfiguration()
        configuration.activates = true
        NSWorkspace.shared.openApplication(at: bundleURL, configuration: configuration) { _, _ in
            // Informational only: the duplicate exits right after the
            // hand-off; LaunchServices owns the reopen delivery.
        }
    }
}

extension NSRunningApplication: SingleInstance.RunningAppLike {
    public func activateApp() {
        activate(options: [])
    }
}
