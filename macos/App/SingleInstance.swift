import AppKit

/// Single-instance behavior: a second launch activates the existing
/// instance and exits. Mount watchers and refresh state must not double up.
/// (Standalone CLI/TUI/Finder-service processes are not affected by this —
/// the guard only considers apps with this app's bundle identifier.)
enum SingleInstance {
    protocol RunningAppLike {
        var bundleIdentifier: String? { get }
        var processIdentifier: pid_t { get }
        func activateApp()
    }

    /// Returns another running application with the same bundle identifier,
    /// excluding the current process; nil when this is the only instance.
    static func existingInstance(bundleID: String, currentPID: pid_t, runningApps: [RunningAppLike]) -> RunningAppLike? {
        runningApps.first { $0.bundleIdentifier == bundleID && $0.processIdentifier != currentPID }
    }

    /// Activates an already-running instance and returns true when the
    /// caller should exit.
    static func enforce(bundleID: String) -> Bool {
        let apps: [RunningAppLike] = NSWorkspace.shared.runningApplications
        guard let other = existingInstance(bundleID: bundleID,
                                           currentPID: ProcessInfo.processInfo.processIdentifier,
                                           runningApps: apps) else { return false }
        other.activateApp()
        return true
    }
}

extension NSRunningApplication: SingleInstance.RunningAppLike {
    public func activateApp() {
        activate(options: [])
    }
}
