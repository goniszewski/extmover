import AppKit
import XCTest
@testable import Extmover

/// Single-instance decision logic — including the duplicate-launch reopen
/// hand-off — with fake running applications, the DEBUG fixture
/// open-argument parsing, plus a real-NSWorkspace mount-event simulation
/// proving the watcher routes events into the debounced refresh.
@MainActor
final class LifecycleTests: XCTestCase {
    private final class FakeApp: SingleInstance.RunningAppLike {
        let bundleIdentifier: String?
        let processIdentifier: pid_t
        let bundleURL: URL?
        var isTerminated = false
        private(set) var activated = false
        init(bundleIdentifier: String?, processIdentifier: pid_t, bundleURL: URL? = nil) {
            self.bundleIdentifier = bundleIdentifier
            self.processIdentifier = processIdentifier
            self.bundleURL = bundleURL
        }
        func activateApp() { activated = true }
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

    // MARK: Duplicate-launch hand-off

    /// A duplicate launch activates the existing matching instance and
    /// requests exactly one reopen of that instance's bundle — the same
    /// reopen path a Finder re-open takes — never targeting the duplicate
    /// itself or another app.
    func testDuplicateLaunchRequestsOneReopenOfExistingInstance() {
        let bundleID = "dev.goniszewski.extmover.app"
        let existing = FakeApp(bundleIdentifier: bundleID, processIdentifier: 200,
                               bundleURL: URL(fileURLWithPath: "/tmp/Fake Existing.app"))
        let unrelated = FakeApp(bundleIdentifier: "com.other.app", processIdentifier: 100,
                                bundleURL: URL(fileURLWithPath: "/tmp/Unrelated.app"))
        let duplicate = FakeApp(bundleIdentifier: bundleID, processIdentifier: 300,
                                bundleURL: URL(fileURLWithPath: "/tmp/Fake Duplicate.app"))

        var reopens: [URL] = []
        let shouldExit = SingleInstance.enforce(bundleID: bundleID, currentPID: 300,
                                                runningApps: [unrelated, existing, duplicate],
                                                requestReopen: { reopens.append($0) })

        XCTAssertTrue(shouldExit, "the duplicate must exit after the hand-off")
        XCTAssertEqual(reopens.count, 1, "the existing instance's Manager is requested exactly once")
        XCTAssertEqual(reopens.first, existing.bundleURL, "the reopen targets the existing instance's bundle")
        XCTAssertTrue(existing.activated, "the existing instance is still activated")
        XCTAssertFalse(duplicate.activated, "the duplicate never activates itself")
        XCTAssertFalse(unrelated.activated, "no other app is touched")
    }

    /// A launch with no matching running instance is the first instance:
    /// no hand-off, no reopen request, and the normal launch proceeds.
    func testFirstLaunchProceedsWithoutHandOff() {
        let bundleID = "dev.goniszewski.extmover.app"
        let solo = FakeApp(bundleIdentifier: bundleID, processIdentifier: 300,
                           bundleURL: URL(fileURLWithPath: "/tmp/Fake Solo.app"))
        var reopens: [URL] = []
        let shouldExit = SingleInstance.enforce(bundleID: bundleID, currentPID: 300,
                                                runningApps: [solo],
                                                requestReopen: { reopens.append($0) })
        XCTAssertFalse(shouldExit)
        XCTAssertTrue(reopens.isEmpty)
        XCTAssertFalse(solo.activated)
    }

    /// A running instance without a resolvable bundle URL still gets the
    /// activation floor, but no reopen request is fabricated against a
    /// guessed target.
    func testHandOffWithoutBundleURLStaysActivationOnly() {
        let bundleID = "dev.goniszewski.extmover.app"
        let existing = FakeApp(bundleIdentifier: bundleID, processIdentifier: 200, bundleURL: nil)
        var reopens: [URL] = []
        let shouldExit = SingleInstance.enforce(bundleID: bundleID, currentPID: 300,
                                                runningApps: [existing],
                                                requestReopen: { reopens.append($0) })
        XCTAssertTrue(shouldExit)
        XCTAssertTrue(existing.activated)
        XCTAssertTrue(reopens.isEmpty, "no bundle URL, no reopen request")
    }

    // MARK: DEBUG open arguments

    /// The --fixture-* open arguments parse into per-command fixture files
    /// served in place of the bundled CLI; an unconfigured command fails
    /// closed. (FixtureCLIRunner is a DEBUG-only type; the test action
    /// builds Debug.)
    #if DEBUG
    func testFixtureOpenArgumentsParseIntoPerCommandFixtures() throws {
        let tmp = FileManager.default.temporaryDirectory
            .appendingPathComponent("extmover-lifecycle-fixture-\(UUID().uuidString)", isDirectory: true)
        try FileManager.default.createDirectory(at: tmp, withIntermediateDirectories: true)
        let versionURL = tmp.appendingPathComponent("version.json")
        let payload = Data("{\"version\":\"v1\"}".utf8)
        try payload.write(to: versionURL)
        addTeardownBlock { [versionURL, tmp] in
            try? FileManager.default.removeItem(at: versionURL)
            try? FileManager.default.removeItem(at: tmp)
        }

        let runner = FixtureCLIRunner(arguments: ["Extmover", "--fixture-version", versionURL.path])

        XCTAssertEqual(runner.fixtures, ["version": versionURL])
        XCTAssertEqual(try runner.run(["version"]), payload)
        XCTAssertThrowsError(try runner.run(["status"]), "an unconfigured command must fail closed")
    }
    #endif

    func testClosingLastWindowDoesNotTerminateApp() {
        let delegate = AppDelegate()
        XCTAssertFalse(delegate.applicationShouldTerminateAfterLastWindowClosed(NSApp))
    }

    func testNativeStatusItemOpensCompactPopover() async throws {
        let app = AppState(runner: FakeCLIRunner(responses: [:]))
        let controller = StatusBarController(app: app)
        addTeardownBlock { controller.removeFromStatusBar() }
        XCTAssertTrue(controller.isVisible)
        XCTAssertNotNil(controller.statusButton?.image)
        for _ in 0..<20 where controller.statusButton?.window == nil {
            try await Task.sleep(nanoseconds: 50_000_000)
        }
        XCTAssertNotNil(controller.statusButton?.window)
        controller.togglePopover()
        try await waitForPopover(controller, shown: true)
        XCTAssertTrue(controller.isPopoverShown)
        controller.togglePopover()
        try await waitForPopover(controller, shown: false)
        XCTAssertFalse(controller.isPopoverShown)
    }

    // MARK: Regular app with a native status item

    /// The regular app retains a Dock icon and app menu alongside its status item.
    func testInfoPlistKeepsRegularAppMenu() {
        XCTAssertNil(Bundle.main.object(forInfoDictionaryKey: "LSUIElement"))
    }

    /// Repeated opens route through one AppKit-owned window: two opener
    /// calls must leave exactly one Manager window, and it must be visible.
    func testManagerOpenerShowsExactlyOneVisibleWindow() {
        let delegate = AppDelegate()
        addTeardownBlock {
            NSApp.windows
                .filter { $0.title == ManagerWindowController.windowTitle }
                .forEach { $0.close() }
        }

        delegate.openManager()
        delegate.openManager()

        let windows = NSApp.windows.filter { $0.title == ManagerWindowController.windowTitle }
        XCTAssertEqual(windows.count, 1, "repeated opens must reuse one Manager window")
        XCTAssertTrue(windows.first?.isVisible ?? false)
    }

    /// Finder reopen is routed to the Manager opener unconditionally.
    func testReopenBringsManagerBackThroughSingleOpener() {
        let delegate = AppDelegate()
        var calls = 0
        delegate.openManager = { calls += 1 }

        let handled = delegate.applicationShouldHandleReopen(NSApp, hasVisibleWindows: false)

        XCTAssertFalse(handled, "reopen is handled by bringing the Manager back")
        XCTAssertEqual(calls, 1)
    }

    /// The popover's Manager button performs the injected opener exactly
    /// once and dismisses the popover.
    func testPopoverOpenManagerActionCallsOpenerOnceAndClosesPopover() async throws {
        let app = AppState(runner: FakeCLIRunner(responses: [:]))
        var calls = 0
        let controller = StatusBarController(app: app, openManager: { calls += 1 })
        addTeardownBlock { controller.removeFromStatusBar() }
        for _ in 0..<20 where controller.statusButton?.window == nil {
            try await Task.sleep(nanoseconds: 50_000_000)
        }
        XCTAssertNotNil(controller.statusButton?.window)

        controller.togglePopover()
        try await waitForPopover(controller, shown: true)
        XCTAssertTrue(controller.isPopoverShown)

        controller.performOpenManagerAction()
        XCTAssertEqual(calls, 1, "one action press performs the opener exactly once")
        try await waitForPopover(controller, shown: false)
        XCTAssertFalse(controller.isPopoverShown, "the popover is dismissed when the Manager opens")
    }

    private func waitForPopover(_ controller: StatusBarController, shown: Bool) async throws {
        for _ in 0..<20 {
            if controller.isPopoverShown == shown { return }
            try await Task.sleep(nanoseconds: 50_000_000)
        }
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
        await app.startIfNeeded()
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

    /// Negative control for the unmount/remount boundary: while the Manager
    /// window is open, a mount-event storm must coalesce into one debounced
    /// refresh — even when the refreshed status reports broken links — and
    /// must never open, re-open, or foreground a window. The Manager opener
    /// is the app's single window-opening entry point, so zero opener calls
    /// plus a stable window set proves no repeated foreground window.
    func testMountStormWhileManagerOpenTriggersNoForegroundWindow() async throws {
        let runner = FakeCLIRunner(responses: [
            "version": .success(Fixtures.data("version_v1")),
            "status": .success(Fixtures.data("status_five_states")),
            "disks": .success(Fixtures.data("disks_v1")),
        ])
        let app = await AppState.started(runner: runner, debounce: 0.4)
        XCTAssertTrue(app.needsAttention, "the fixture status must report broken links for this control")

        let delegate = AppDelegate()
        addTeardownBlock {
            NSApp.windows
                .filter { $0.title == ManagerWindowController.windowTitle }
                .forEach { $0.close() }
        }
        delegate.openManager()
        let managerWindows = {
            NSApp.windows.filter { $0.title == ManagerWindowController.windowTitle }
        }
        XCTAssertEqual(managerWindows().count, 1)
        XCTAssertTrue(managerWindows().first?.isVisible ?? false)

        // After the real open, any further opener call is a repeated
        // foreground window; count them through the single entry point.
        var openerCalls = 0
        delegate.openManager = { openerCalls += 1 }

        final class KeyCounter { var count = 0 }
        let keyActivations = KeyCounter()
        let observer = NotificationCenter.default.addObserver(
            forName: NSWindow.didBecomeKeyNotification,
            object: managerWindows().first, queue: .main
        ) { _ in keyActivations.count += 1 }
        defer { NotificationCenter.default.removeObserver(observer) }

        let watcher = MountWatcher { app.requestRefresh() }
        defer { withExtendedLifetime(watcher) {} }

        let center = NSWorkspace.shared.notificationCenter
        let url = URL(fileURLWithPath: "/tmp/extmover-simulated-mount")
        center.post(name: NSWorkspace.didUnmountNotification, object: nil,
                    userInfo: [NSWorkspace.volumeURLUserInfoKey: url])
        center.post(name: NSWorkspace.didMountNotification, object: nil,
                    userInfo: [NSWorkspace.volumeURLUserInfoKey: url])
        center.post(name: NSWorkspace.didRenameVolumeNotification, object: nil,
                    userInfo: [NSWorkspace.volumeURLUserInfoKey: url,
                               NSWorkspace.localizedVolumeNameUserInfoKey: "Simulated"])

        try await Task.sleep(nanoseconds: 1_500_000_000)
        XCTAssertEqual(app.refreshCount, 2, "launch refresh plus exactly one debounced refresh for the storm")
        XCTAssertEqual(openerCalls, 0, "the mount storm must not route into the Manager opener")
        XCTAssertEqual(keyActivations.count, 0, "no window became key again during the storm")
        XCTAssertEqual(managerWindows().count, 1, "the storm must not open another Manager window")
        XCTAssertTrue(managerWindows().first?.isVisible ?? false)
    }
}
