import AppKit
import XCTest
@testable import Extmover

/// Q01 — MountWatcher debounce and shutdown ownership: mount bursts,
/// unmount/remount pairs, duplicate notifications, and the interleaving
/// between teardown and a delivery the center had already handed out.
///
/// The debouncing window itself lives in `AppState.requestRefresh()`, not in
/// the watcher; the watcher's own contract is per-notification fan-out with
/// an inert-after-teardown guarantee. Every watcher test here posts
/// synthetic notifications to a center — either the real NSWorkspace one
/// (synchronous on the main thread, as production delivers them) or, after
/// the injected-center seam exists, a test-owned instance. No real mounts,
/// no volume access; the two AppState integration tests drive
/// `requestRefresh` directly with bounded polling instead of fixed sleeps.
@MainActor
final class Q01MountDebounceLifecycleTests: XCTestCase {

    private static let syntheticVolume = URL(fileURLWithPath: "/tmp/q01-synthetic-mount")

    // MARK: - Fan-out contract (the debounce window lives in AppState)

    /// A mount burst delivers one callback per notification; coalescing is
    /// downstream's job. Pins the fan-out so a future debounce moved into
    /// the watcher is a deliberate contract change, not an accident.
    func testMountBurstDeliversOneCallbackPerNotification() {
        let log = Q01DeliveryLog()
        let watcher = MountWatcher(onEvent: log.receive)
        defer { withExtendedLifetime(watcher) {} }

        let center = NSWorkspace.shared.notificationCenter
        for _ in 0..<5 {
            center.post(name: NSWorkspace.didMountNotification, object: nil,
                        userInfo: [NSWorkspace.volumeURLUserInfoKey: Self.syntheticVolume])
        }
        XCTAssertEqual(log.count, 5, "a five-notification burst is five watcher callbacks; coalescing is AppState's")
    }

    /// Unmount/remount both flow through, in arrival order.
    func testUnmountRemountDeliversBothEvents() {
        let log = Q01DeliveryLog()
        let watcher = MountWatcher(onEvent: log.receive)
        defer { withExtendedLifetime(watcher) {} }

        let center = NSWorkspace.shared.notificationCenter
        center.post(name: NSWorkspace.didUnmountNotification, object: nil,
                    userInfo: [NSWorkspace.volumeURLUserInfoKey: Self.syntheticVolume])
        center.post(name: NSWorkspace.didMountNotification, object: nil,
                    userInfo: [NSWorkspace.volumeURLUserInfoKey: Self.syntheticVolume])
        XCTAssertEqual(log.count, 2, "both edges of an unmount/remount pair reach the callback")
    }

    /// Duplicate notifications of the same kind are each delivered; the
    /// deduplication decision belongs to the debounce window downstream.
    func testDuplicateNotificationsDeliverEachTime() {
        let log = Q01DeliveryLog()
        let watcher = MountWatcher(onEvent: log.receive)
        defer { withExtendedLifetime(watcher) {} }

        let center = NSWorkspace.shared.notificationCenter
        for _ in 0..<3 {
            center.post(name: NSWorkspace.didRenameVolumeNotification, object: nil,
                        userInfo: [NSWorkspace.volumeURLUserInfoKey: Self.syntheticVolume,
                                   NSWorkspace.localizedVolumeNameUserInfoKey: "Q01"])
        }
        XCTAssertEqual(log.count, 3, "duplicates are delivered per event, not silently dropped here")
    }

    // MARK: - Teardown ownership

    /// After the owner releases the watcher, a fresh notification reaches
    /// nothing: deinit removed the observers. This is the release path that
    /// was already correct before this packet.
    func testPostAfterReleaseIsInert() throws {
        let center = NSWorkspace.shared.notificationCenter
        let log = Q01DeliveryLog()
        weak var weakWatcher: MountWatcher?
        autoreleasepool {
            let watcher = MountWatcher(onEvent: log.receive)
            weakWatcher = watcher
            withExtendedLifetime(watcher) {}
        }
        XCTAssertNil(weakWatcher, "the released watcher must be deallocated before the post")

        center.post(name: NSWorkspace.didMountNotification, object: nil,
                    userInfo: [NSWorkspace.volumeURLUserInfoKey: Self.syntheticVolume])
        XCTAssertEqual(log.count, 0, "a post after release must not reach the old callback")
    }

    /// The release path drops the whole callback chain: after the watcher is
    /// gone, nothing it captured is retained by the center.
    func testReleaseDropsCallbackCaptures() {
        weak var weakSentinel: Q01Sentinel?
        autoreleasepool {
            let sentinel = Q01Sentinel()
            weakSentinel = sentinel
            let watcher = MountWatcher { sentinel.fired = true }
            withExtendedLifetime(watcher) {}
        }

        XCTAssertNil(weakSentinel, "the center must not retain the released watcher's callback captures")
    }

    // MARK: - Stop / restart ownership (injected-center seam)

    /// The named interleaving against an owned center: the center had
    /// already handed out the delivery when the owner released the watcher.
    /// The flush runs exactly those handed-out blocks after the release —
    /// the delivery must find no watcher and stay silent.
    func testDeliveryEnqueuedBeforeReleaseDoesNotFireAfterOwnerReleased() {
        let center = Q01HoldingCenter()
        let log = Q01DeliveryLog()
        let sentinel = Q01Sentinel()
        weak var weakWatcher: MountWatcher?

        let enqueued: [(Notification) -> Void] = autoreleasepool {
            let watcher = MountWatcher(center: center) { [sentinel] in
                log.count += 1
                sentinel.fired = true
            }
            weakWatcher = watcher
            let blocks = center.snapshotDeliveries(for: NSWorkspace.didMountNotification)
            withExtendedLifetime(watcher) {}
            return blocks
        }
        XCTAssertEqual(enqueued.count, 1, "the center handed out exactly one delivery block")
        XCTAssertNil(weakWatcher, "the released watcher must be deallocated before the flush")

        center.flush(enqueued)
        XCTAssertEqual(log.count, 0, "a delivery handed out before teardown must not fire afterward")
        XCTAssertFalse(sentinel.fired, "the teardown-time delivery must not reach captured state")
    }

    /// stop() unsubscribes, silences deliveries, and drops the stored
    /// callback including its captures — while the watcher itself is still
    /// alive, so the release of the captures is stop's doing, not deinit's.
    func testStopRemovesObserversAndDropsCallback() {
        let center = Q01HoldingCenter()
        let log = Q01DeliveryLog()
        weak var weakSentinel: Q01Sentinel?
        let watcher: MountWatcher = {
            let sentinel = Q01Sentinel()
            weakSentinel = sentinel
            let w = MountWatcher(center: center) { [sentinel] in log.receive() }

            center.post(NSWorkspace.didMountNotification)
            XCTAssertEqual(log.count, 1, "precondition: the live watcher delivers")

            w.stop()
            XCTAssertEqual(center.registrationCount, 0, "stop must remove every observer registration")
            center.post(NSWorkspace.didMountNotification)
            XCTAssertEqual(log.count, 1, "a stopped watcher delivers nothing further")

            w.stop()
            XCTAssertEqual(center.registrationCount, 0, "stop is idempotent")
            return w
        }()
        withExtendedLifetime(watcher) {}

        XCTAssertNil(weakSentinel,
                     "stop alone — with the watcher still alive — must drop the stored callback and its captures")
    }

    /// The explicit-stop form of the in-flight interleaving: blocks handed
    /// out before stop() run against a watcher that has nothing left.
    func testStopCancelsDeliveryAlreadyInFlight() {
        let center = Q01HoldingCenter()
        let log = Q01DeliveryLog()
        let watcher = MountWatcher(center: center, onEvent: log.receive)

        let enqueued = center.snapshotDeliveries(for: NSWorkspace.didMountNotification)
        XCTAssertEqual(enqueued.count, 1, "precondition: the center handed out the delivery")
        watcher.stop()
        center.flush(enqueued)
        XCTAssertEqual(log.count, 0, "a delivery handed out before stop must not fire the callback")
    }

    /// Restart after stop: a fresh watcher on the same center answers the
    /// notifications, exactly once — no accumulation with the stopped one.
    func testRestartAfterStopObservesWithoutAccumulation() {
        let center = Q01HoldingCenter()
        let log = Q01DeliveryLog()

        let first = MountWatcher(center: center, onEvent: log.receive)
        first.stop()

        let second = MountWatcher(center: center, onEvent: log.receive)
        defer { withExtendedLifetime(second) {} }
        center.post(NSWorkspace.didMountNotification)

        XCTAssertEqual(log.count, 1, "exactly the new watcher answers after a stop/restart cycle")
        XCTAssertEqual(center.registrationCount, 3,
                       "the new watcher registers exactly the three volume notifications")
    }

    /// Negative control for the teardown regressions: the pre-fix block
    /// shape (`{ [onEvent] _ in onEvent() }`) captured the callback
    /// strongly, so a handed-out delivery still fired after the observers
    /// were removed. This is the behavior the watcher now guarantees away.
    func testLegacyStrongCapturePatternFiresAfterTeardown_negativeControl() {
        let center = Q01HoldingCenter()
        let log = Q01DeliveryLog()
        let onEvent = log.receive
        let token = center.addObserver(forName: NSWorkspace.didMountNotification,
                                       object: nil, queue: .main) { [onEvent] _ in
            onEvent()
        }

        let enqueued = center.snapshotDeliveries(for: NSWorkspace.didMountNotification)
        center.removeObserver(token)  // the old deinit path: observers removed…
        center.flush(enqueued)        // …yet the handed-out delivery still fires

        XCTAssertEqual(log.count, 1,
                       "the old strong-capture block delivers after teardown — the defect now guarded against")
    }

    // MARK: - AppState integration: the debounce window (bounded polling)

    /// Burst of refresh requests collapses into exactly one refresh, and
    /// nothing else arrives during a quiet window afterwards.
    func testBurstOfRefreshRequestsCoalescesToOneRefresh() async throws {
        let app = await Self.readyApp()
        let before = app.refreshCount

        for _ in 0..<5 { app.requestRefresh() }
        try await Self.waitForCount(app, expected: before + 1,
                                    "the burst must produce exactly one refresh")
        try await Self.assertCountStays(app, at: before + 1, for: 0.3,
                                        "no further refresh may arrive after the burst settles")
    }

    /// Stop-pending-debounce at the AppState boundary: retryHandshake
    /// cancels the pending refresh (no stale refresh fires during the quiet
    /// window) and the handshake restarts cleanly, after which a new request
    /// refreshes again.
    func testHandshakeRetryCancelsPendingRefreshAndRecovers() async throws {
        let app = await Self.readyApp()
        let before = app.refreshCount

        app.requestRefresh()
        await app.retryHandshake()
        XCTAssertEqual(app.phase, .ready, "the retry handshake completes against the fake CLI")
        let afterRetry = app.refreshCount
        XCTAssertEqual(afterRetry, before + 1,
                       "the retry handshake's own awaited refresh is the only one that ran")
        try await Self.assertCountStays(app, at: afterRetry, for: 0.3,
                                        "the pending refresh cancelled by retryHandshake must never fire")

        app.requestRefresh()
        try await Self.waitForCount(app, expected: before + 1,
                                    "after the restart a fresh request must refresh again")
    }

    /// The production chain end to end with an injected center: a watcher
    /// burst of five synthetic mount notifications coalesces into exactly
    /// one AppState refresh, with no tail refreshes afterwards.
    func testWatcherBurstCoalescesIntoOneAppStateRefresh() async throws {
        let app = await Self.readyApp()
        let before = app.refreshCount
        let center = NotificationCenter()
        let watcher = MountWatcher(center: center) { app.requestRefresh() }
        defer { withExtendedLifetime(watcher) {} }

        for _ in 0..<5 {
            center.post(name: NSWorkspace.didMountNotification, object: nil, userInfo: nil)
        }
        try await Self.waitForCount(app, expected: before + 1,
                                    "the watcher's burst must coalesce into exactly one refresh")
        try await Self.assertCountStays(app, at: before + 1, for: 0.3,
                                        "the burst leaves no tail refreshes")
    }

    // MARK: - Helpers

    private static func readyApp() async -> AppState {
        let runner = FakeCLIRunner(responses: [
            "version": .success(Fixtures.data("version_v1")),
            "status": .success(Fixtures.data("status_five_states")),
            "disks": .success(Fixtures.data("disks_v1")),
        ])
        let app = AppState(runner: runner, debounceInterval: 0.05)
        await app.startIfNeeded()
        return app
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
}

/// Records the notifications a watcher delivered. The closure ignores the
/// payload because MountWatcher's contract does not read one.
final class Q01DeliveryLog {
    var count = 0
    func receive() {
        count += 1
    }
}

/// Captured by a watcher closure to prove the delivery chain lets go of
/// everything it captured when the watcher goes away.
final class Q01Sentinel {
    var fired = false
}

/// Owned notification seam for MountWatcher: records observer blocks instead
/// of running the real distribution machinery, so a test controls exactly
/// when a delivery runs — including the interleaving a synchronous post
/// cannot show: a delivery already handed out when the watcher tore down.
final class Q01HoldingCenter: NotificationCenter {
    private struct Registration {
        let token: NSObjectProtocol
        let name: Notification.Name
        let block: (Notification) -> Void
    }

    private var registrations: [Registration] = []
    var registrationCount: Int { registrations.count }

    override func addObserver(forName name: NSNotification.Name?, object obj: Any?,
                              queue: OperationQueue?,
                              using block: @escaping (Notification) -> Void) -> NSObjectProtocol {
        let token = NSObject()
        registrations.append(Registration(token: token,
                                          name: name ?? NSNotification.Name("q01.unnamed"),
                                          block: block))
        return token
    }

    override func removeObserver(_ observer: Any) {
        registrations.removeAll { $0.token as AnyObject === observer as AnyObject }
    }

    /// Delivers synchronously — what a real center does for a main-thread
    /// post into a queue-.main subscription.
    func post(_ name: Notification.Name) {
        let note = Notification(name: name, object: nil, userInfo: nil)
        for registration in registrations where registration.name == name {
            registration.block(note)
        }
    }

    /// The blocks handed out for `name` so far — the deterministic stand-in
    /// for "already enqueued".
    func snapshotDeliveries(for name: Notification.Name) -> [(Notification) -> Void] {
        registrations.filter { $0.name == name }.map(\.block)
    }

    /// Runs previously handed-out blocks against whatever remains subscribed.
    func flush(_ blocks: [(Notification) -> Void]) {
        let note = Notification(name: NSNotification.Name("q01.flush"), object: nil, userInfo: nil)
        for block in blocks {
            block(note)
        }
    }
}
