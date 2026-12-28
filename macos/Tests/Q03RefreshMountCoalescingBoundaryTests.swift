import AppKit
import XCTest
@testable import Extmover

/// Q03 — the refresh mount coalescing boundary: repeated synthetic mount
/// notifications arriving during a slow refresh and around app shutdown must
/// stay bounded — every burst collapses into exactly one debounced refresh
/// (one status+disks child round), last-good status survives a mid-session
/// failed child, and no notification payload ever reaches the CLI argv.
///
/// Hunt verdict on the current implementation: the named interleavings are
/// already safe. `requestRefresh` cancels and replaces its debounce task in
/// one main-actor step; the task re-checks cancellation before refreshing;
/// the phase gate keeps a failed refresh from respawning; and the watcher
/// drops the notification payload (`_ in`). These tests pin each property so
/// a regression (per-event spawns, an uncancelled duplicate window, a
/// last-good overwrite, a payload leak) fails here first. No real mounts, no
/// volume access: notifications carry synthetic unowned paths that only ever
/// exist as bytes in `userInfo`.
@MainActor
final class Q03RefreshMountCoalescingBoundaryTests: XCTestCase {

    /// A synthetic volume path that belongs to nobody: never created, never
    /// touched — it only rides the notification payload to prove the payload
    /// is dropped before it can reach a child.
    private static let unownedVolume = "/Volumes/Q03-Unowned-Volume"

    // MARK: - Burst during a slow refresh

    /// Five notifications delivered on the main queue while a refresh is
    /// still in flight coalesce into exactly one further refresh — one
    /// extra status+disks round, never five. DELIBERATE UPDATE: the slow
    /// child no longer blocks the main thread (read-only children run off
    /// the main actor under the bounded read path), so the burst arrives
    /// mid-refresh on a responsive main queue; the serial refresh chain
    /// queues exactly one trailing round behind the in-flight one instead
    /// of dropping it or spawning a concurrent child.
    func testBurstQueuedBehindSlowRefreshCoalescesIntoOneRefresh() async throws {
        let center = NotificationCenter()
        let runner = Q03SlowStatusRunner(responses: Self.readyResponses())
        let app = AppState(runner: runner, debounceInterval: 0.1)
        await app.startIfNeeded()
        let before = app.refreshCount
        // The handshake's read round: version, then the status+disks
        // refresh, then the one-shot presets guidance load (added with the
        // native-config guidance cards). The presets call may fail
        // silently — loadPresets is non-fatal by design — but it is
        // still spawned and recorded here.
        XCTAssertEqual(runner.calls.map { $0.first ?? "" },
                       ["version", "status", "disks", "presets"],
                       "precondition: handshake spawned version+status+disks+presets")

        let watcher = MountWatcher(center: center) { app.requestRefresh() }
        defer { withExtendedLifetime(watcher) {} }

        // The slow child: run(["status"]) sleeps on a detached worker
        // while a background burst is delivered onto the responsive main
        // queue mid-refresh.
        runner.onStatus = {
            let burst = center
            Thread.detachNewThread {
                for _ in 0..<5 {
                    burst.post(name: NSWorkspace.didMountNotification, object: nil, userInfo: nil)
                }
            }
            Thread.sleep(forTimeInterval: 0.35)
        }

        app.requestRefresh()
        // The initial pending refresh, plus the single coalesced round that
        // absorbs everything queued behind the slow child.
        try await Self.waitForCount(app, expected: before + 2,
                                    "the queued burst must add exactly one refresh")
        try await Self.assertCountStays(app, at: before + 2, for: 0.6,
                                        "no per-notification tail refreshes may follow the burst")

        let statusCalls = runner.calls.filter { $0.first == "status" }.count
        XCTAssertEqual(statusCalls, 3,
                       "handshake, slow refresh, and one coalesced round — no spawn per notification")
    }

    // MARK: - Mount then unmount

    /// A mount immediately followed by an unmount is two watcher callbacks
    /// but one refresh round: the pair collapses, and the single refresh
    /// reads the child's current truth rather than replaying either edge.
    func testMountThenUnmountPairYieldsExactlyOneRefreshRound() async throws {
        let center = NotificationCenter()
        let runner = Self.readyRunner()
        let app = await AppState.started(runner: runner, debounce: 0.3)
        let before = app.refreshCount
        let callsBefore = runner.calls.count

        let watcher = MountWatcher(center: center) { app.requestRefresh() }
        defer { withExtendedLifetime(watcher) {} }

        center.post(name: NSWorkspace.didMountNotification, object: nil,
                    userInfo: [NSWorkspace.volumeURLUserInfoKey: URL(fileURLWithPath: Self.unownedVolume)])
        center.post(name: NSWorkspace.didUnmountNotification, object: nil,
                    userInfo: [NSWorkspace.volumeURLUserInfoKey: URL(fileURLWithPath: Self.unownedVolume)])

        try await Self.waitForCount(app, expected: before + 1,
                                    "the mount/unmount pair must coalesce into one refresh")
        try await Self.assertCountStays(app, at: before + 1, for: 0.6,
                                        "neither edge of the pair may schedule a second refresh")

        XCTAssertEqual(Array(runner.calls[callsBefore...].map { $0.first }),
                       ["status", "disks"],
                       "the coalesced round is exactly one status+disks child pass")
        XCTAssertEqual(app.status?.summary.total, 5,
                       "the pair's single refresh shows the child's current snapshot")
    }

    // MARK: - Refresh pending

    /// A mount event arriving while a refresh is already pending restarts
    /// the debounce window instead of stacking a second one: two events half
    /// a window apart still produce exactly one refresh, after the last one.
    func testEventInsidePendingWindowRestartsItWithoutSecondRefresh() async throws {
        let runner = Self.readyRunner()
        let app = await AppState.started(runner: runner, debounce: 0.3)
        let before = app.refreshCount

        app.requestRefresh()
        try await Task.sleep(nanoseconds: 150_000_000) // half the window: the first is still pending
        app.requestRefresh()

        try await Self.waitForCount(app, expected: before + 1,
                                    "the restarted window must fire exactly one refresh")
        try await Self.assertCountStays(app, at: before + 1, for: 0.6,
                                        "the superseded window must never fire its own refresh")
    }

    // MARK: - Shutdown

    /// Stopping the watcher with a refresh already pending is the shutdown
    /// boundary: the in-flight coalesced work still completes — exactly one
    /// bounded round — and events arriving after the stop contribute nothing.
    func testStopMidPendingCompletesOneBoundedRefreshAndSilencesLaterEvents() async throws {
        let center = NotificationCenter()
        let runner = Self.readyRunner()
        let app = await AppState.started(runner: runner, debounce: 0.3)
        let before = app.refreshCount
        let callsBefore = runner.calls.count

        let watcher = MountWatcher(center: center) { app.requestRefresh() }
        app.requestRefresh()
        watcher.stop()

        // Events delivered after the stop find no observer and must not
        // resurrect the event source.
        for _ in 0..<3 {
            center.post(name: NSWorkspace.didMountNotification, object: nil,
                        userInfo: [NSWorkspace.volumeURLUserInfoKey: URL(fileURLWithPath: Self.unownedVolume)])
        }

        try await Self.waitForCount(app, expected: before + 1,
                                    "the already-pending refresh completes exactly once")
        try await Self.assertCountStays(app, at: before + 1, for: 0.6,
                                        "post-stop events must not schedule more work")
        XCTAssertEqual(runner.calls.count - callsBefore, 2,
                       "the shutdown boundary leaves exactly one status+disks round")
    }

    /// A watcher stopped before any request makes the whole mount surface
    /// inert: bursts delivered afterwards never refresh and never spawn.
    func testEventsAfterStopNeverRefreshOrSpawn() async throws {
        let center = NotificationCenter()
        let runner = Self.readyRunner()
        let app = await AppState.started(runner: runner, debounce: 0.1)
        let before = app.refreshCount
        let callsBefore = runner.calls.count

        let watcher = MountWatcher(center: center) { app.requestRefresh() }
        watcher.stop()
        for _ in 0..<5 {
            center.post(name: NSWorkspace.didMountNotification, object: nil,
                        userInfo: [NSWorkspace.volumeURLUserInfoKey: URL(fileURLWithPath: Self.unownedVolume)])
        }

        try await Self.assertCountStays(app, at: before, for: 0.6,
                                        "a stopped watcher's events must not refresh")
        XCTAssertEqual(runner.calls.count, callsBefore, "and must not spawn the CLI")
    }

    // MARK: - Failed child

    /// A refresh whose child fails mid-session keeps the last good snapshot
    /// untouched (status, disks, lastChecked, refresh count), closes the
    /// gate, and turns further mount bursts fully inert — a storm must never
    /// hammer a broken CLI. Recovering the handshake reopens the surface.
    func testFailedChildMidSessionKeepsLastGoodAndMountBurstStaysInert() async throws {
        let runner = Self.readyRunner()
        let app = await AppState.started(runner: runner, debounce: 0.1)
        XCTAssertEqual(app.refreshCount, 1, "precondition: one good refresh")
        let lastGoodStatus = app.status
        let lastGoodDisks = app.disks
        let lastGoodChecked = app.lastChecked

        runner.responses["status"] = .failure(ContractError.cliFailed(exitCode: 1, stderr: "registry unreadable (Q03)"))
        app.requestRefresh()
        let failed = await Self.waitFor { app.phase != .ready }
        XCTAssertTrue(failed, "the failed child must close the gate")
        guard case .failed(let message) = app.phase else {
            return XCTFail("expected the failed phase, got \(app.phase)")
        }
        XCTAssertTrue(message.contains("registry unreadable (Q03)"), "the child's error surfaces verbatim")

        // Last-good status: everything published before the failure stays.
        XCTAssertEqual(app.status, lastGoodStatus, "a failed refresh never overwrites the snapshot")
        XCTAssertEqual(app.disks, lastGoodDisks)
        XCTAssertEqual(app.lastChecked, lastGoodChecked)
        XCTAssertEqual(app.refreshCount, 1, "a failed refresh is not a completed refresh")

        // The mount storm against a broken CLI is fully inert.
        let callsAtFailure = runner.calls.count
        for _ in 0..<5 { app.requestRefresh() }
        try await Self.assertCountStays(app, at: 1, for: 0.6,
                                        "no burst event may refresh behind a closed gate")
        XCTAssertEqual(runner.calls.count, callsAtFailure,
                       "and no burst event may spawn the CLI while it is failing")

        // Recovery reopens the surface; events refresh again.
        runner.responses["status"] = .success(Fixtures.data("status_five_states"))
        await app.retryHandshake()
        XCTAssertEqual(app.phase, .ready)
        let recovered = app.refreshCount
        app.requestRefresh()
        try await Self.waitForCount(app, expected: recovered + 1,
                                    "after recovery a mount event refreshes again")
    }

    // MARK: - No unowned volume access

    /// A burst carrying unowned volume payloads produces the standard fixed
    /// response — one coalesced status+disks round — and no part of the
    /// payload (path or name) ever reaches a child argv.
    func testUnownedVolumePayloadNeverReachesTheChild() async throws {
        let center = NotificationCenter()
        let runner = Self.readyRunner()
        let app = await AppState.started(runner: runner, debounce: 0.1)
        let before = app.refreshCount
        let callsBefore = runner.calls.count

        let watcher = MountWatcher(center: center) { app.requestRefresh() }
        defer { withExtendedLifetime(watcher) {} }

        for _ in 0..<5 {
            center.post(name: NSWorkspace.didMountNotification, object: nil, userInfo: [
                NSWorkspace.volumeURLUserInfoKey: URL(fileURLWithPath: Self.unownedVolume),
                NSWorkspace.localizedVolumeNameUserInfoKey: "Q03-Unowned-Volume",
            ])
        }

        try await Self.waitForCount(app, expected: before + 1,
                                    "the unowned-volume burst coalesces like any other")
        try await Self.assertCountStays(app, at: before + 1, for: 0.6,
                                        "no tail refreshes follow the burst")

        let newCalls = Array(runner.calls[callsBefore...])
        XCTAssertEqual(newCalls.map { $0.first }, ["status", "disks"],
                       "the answer to any mount event is the fixed status+disks round")
        for call in newCalls {
            for argument in call {
                XCTAssertFalse(argument.contains("Q03-Unowned"),
                               "no notification payload may reach a child argv: \(call)")
            }
        }
    }

    // MARK: - Helpers

    private static func readyResponses() -> [String: Result<Data, Error>] {
        [
            "version": .success(Fixtures.data("version_v1")),
            "status": .success(Fixtures.data("status_five_states")),
            "disks": .success(Fixtures.data("disks_v1")),
        ]
    }

    private static func readyRunner() -> FakeCLIRunner {
        FakeCLIRunner(responses: readyResponses())
    }

    private static func waitForCount(_ app: AppState, expected: Int,
                                     _ message: String, timeout: TimeInterval = 2) async throws {
        let deadline = Date().addingTimeInterval(timeout)
        while app.refreshCount != expected {
            if Date() > deadline {
                XCTFail("\(message) (timed out at count \(app.refreshCount), wanted \(expected))")
                return
            }
            try await Task.sleep(nanoseconds: 10_000_000)
        }
    }

    private static func assertCountStays(_ app: AppState, at expected: Int,
                                         for duration: TimeInterval, _ message: String) async throws {
        let deadline = Date().addingTimeInterval(duration)
        while Date() < deadline {
            XCTAssertEqual(app.refreshCount, expected, message)
            if app.refreshCount != expected { return }
            try await Task.sleep(nanoseconds: 25_000_000)
        }
    }

    private static func waitFor(_ condition: @MainActor () -> Bool,
                                timeout: TimeInterval = 2) async -> Bool {
        let deadline = Date().addingTimeInterval(timeout)
        while !condition() {
            if Date() > deadline { return false }
            try? await Task.sleep(nanoseconds: 10_000_000)
        }
        return true
    }
}

/// Owned runner for the slow-child interleaving: canned responses, a call
/// log, and a one-shot hook that runs inside the "status" child — the
/// deterministic stand-in for a slow real child. DELIBERATE UPDATE: the
/// default runBounded detaches, so the hook now runs on a worker thread
/// while the main actor stays responsive; the call log is locked because
/// appends happen off the main actor.
final class Q03SlowStatusRunner: CLIRunning, @unchecked Sendable {
    let responses: [String: Result<Data, Error>]
    private let lock = NSLock()
    private var recordedCalls: [[String]] = []
    var onStatus: (() -> Void)?

    var calls: [[String]] {
        lock.lock(); defer { lock.unlock() }
        return recordedCalls
    }

    init(responses: [String: Result<Data, Error>]) {
        self.responses = responses
    }

    func run(_ args: [String]) throws -> Data {
        lock.lock()
        recordedCalls.append(args)
        lock.unlock()
        if args.first == "status", let hook = onStatus {
            onStatus = nil
            hook()
        }
        guard let key = args.first, let result = responses[key] else {
            throw ContractError.cliFailed(exitCode: 2, stderr: "no fake response for \(args.first ?? "?")")
        }
        return try result.get()
    }
}
