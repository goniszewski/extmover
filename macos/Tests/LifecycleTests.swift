import AppKit
import XCTest
@testable import Extmover

/// Single-instance decision logic with fake running applications, plus a
/// real-NSWorkspace mount-event simulation proving the watcher routes
/// events into the debounced refresh.
@MainActor
final class LifecycleTests: XCTestCase {
    private struct FakeApp: SingleInstance.RunningAppLike {
        let bundleIdentifier: String?
        let processIdentifier: pid_t
        var activated = false
        func activateApp() {}
    }

    func testExistingInstanceFoundAndCurrentProcessExcluded() {
        let bundleID = "dev.goniszewski.extmover.app"
        let others = [
            FakeApp(bundleIdentifier: "com.other.app", processIdentifier: 100),
            FakeApp(bundleIdentifier: bundleID, processIdentifier: 200),
            FakeApp(bundleIdentifier: bundleID, processIdentifier: 300),
        ]
        let found = SingleInstance.existingInstance(bundleID: bundleID, currentPID: 300, runningApps: others)
        XCTAssertEqual(found?.processIdentifier, 200)
        // The current process is never its own "other instance".
        XCTAssertNil(SingleInstance.existingInstance(bundleID: bundleID, currentPID: 200, runningApps: [
            FakeApp(bundleIdentifier: bundleID, processIdentifier: 200),
        ]))
        XCTAssertNil(SingleInstance.existingInstance(bundleID: bundleID, currentPID: 999, runningApps: [
            FakeApp(bundleIdentifier: "com.other.app", processIdentifier: 100),
        ]))
    }

    func testClosingLastWindowDoesNotTerminateMenuBarAgent() {
        let delegate = AppDelegate()
        XCTAssertFalse(delegate.applicationShouldTerminateAfterLastWindowClosed(NSApp))
    }

    /// Mount-event simulation: post real NSWorkspace notifications and prove
    /// exactly one debounced refresh happens.
    func testMountEventSimulationTriggersOneDebouncedRefresh() async throws {
        let runner = FakeCLIRunner(responses: [
            "version": .success(Fixtures.data("version_v1")),
            "status": .success(Fixtures.data("status_five_states")),
            "disks": .success(Fixtures.data("disks_v1")),
        ])
        let app = AppState(runner: runner, debounceInterval: 0.4)
        app.startIfNeeded()
        let before = app.refreshCount

        let watcher = MountWatcher { app.requestRefresh() }
        defer { withExtendedLifetime(watcher) {} }

        let center = NSWorkspace.shared.notificationCenter
        let url = URL(fileURLWithPath: "/tmp/extmover-simulated-mount")
        center.post(name: NSWorkspace.didMountNotification, object: nil,
                    userInfo: [NSWorkspace.volumeURLUserInfoKey: url])
        center.post(name: NSWorkspace.didRenameVolumeNotification, object: nil,
                    userInfo: [NSWorkspace.volumeURLUserInfoKey: url,
                               NSWorkspace.localizedVolumeNameUserInfoKey: "Simulated"])
        center.post(name: NSWorkspace.didUnmountNotification, object: nil,
                    userInfo: [NSWorkspace.volumeURLUserInfoKey: url])

        try await Task.sleep(nanoseconds: 1_500_000_000)
        XCTAssertEqual(app.refreshCount, before + 1, "three mount events coalesce into exactly one refresh")
    }
}
