import XCTest
@testable import Extmover

/// Fake write runner with a hold point, so tests control exactly when the
/// in-flight write's answer arrives. Never spawns anything.
final class FakeWriteRunner: WriteRunning, @unchecked Sendable {
    private let lock = NSLock()
    private var calls: [WriteCommand] = []
    private var held: [CheckedContinuation<DiagnosticResult, Never>] = []
    private var result: DiagnosticResult
    private var shouldHold = false

    init(result: DiagnosticResult = .captured(.json("{}"))) {
        self.result = result
    }

    var recordedCalls: [WriteCommand] {
        lock.lock(); defer { lock.unlock() }
        return calls
    }

    /// Holds every run until released, so the test controls when the
    /// in-flight write's answer arrives.
    func hold() {
        lock.lock(); defer { lock.unlock() }
        shouldHold = true
    }

    func run(_ command: WriteCommand) async -> DiagnosticResult {
        let hold = lock.withLock {
            calls.append(command)
            return shouldHold
        }
        if hold {
            return await withCheckedContinuation { continuation in
                lock.withLock { held.append(continuation) }
            }
        }
        return lock.withLock { result }
    }

    @discardableResult
    func releaseFirst(with result: DiagnosticResult) -> Bool {
        lock.lock(); defer { lock.unlock() }
        guard !held.isEmpty else { return false }
        held.removeFirst().resume(returning: result)
        return true
    }
}

/// Fake eject runner with the same hold/release control. Never spawns
/// anything — the real child-termination proof lives in EjectRunnerTests
/// over a stub diskutil.
final class FakeEjectRunner: EjectRunning, @unchecked Sendable {
    private let lock = NSLock()
    private var calls: [String] = []
    private var held: [CheckedContinuation<DiagnosticResult, Never>] = []
    var result: DiagnosticResult = .captured(.json("", exitStatus: 0))
    private var shouldHold = false

    var recordedCalls: [String] {
        lock.lock(); defer { lock.unlock() }
        return calls
    }

    func hold() {
        lock.lock(); defer { lock.unlock() }
        shouldHold = true
    }

    func eject(mountPoint: String) async -> DiagnosticResult {
        let hold = lock.withLock {
            calls.append(mountPoint)
            return shouldHold
        }
        if hold {
            return await withCheckedContinuation { continuation in
                lock.withLock { held.append(continuation) }
            }
        }
        return lock.withLock { result }
    }

    func releaseAll(with result: DiagnosticResult) {
        lock.lock()
        let draining = held
        held.removeAll()
        lock.unlock()
        for continuation in draining {
            continuation.resume(returning: result)
        }
    }
}

/// Write-safety regression tests at the AppState seam: an eject can never
/// run concurrently with an in-flight write or steal its identity, an
/// eject runs through the bounded cancellable seam, and cancellation
/// records a state that matches reality (the late answer never lands).
/// All runners are fakes — no child is spawned, no registry or volume is
/// touched.
@MainActor
final class WriteSafetyTests: XCTestCase {
    private func makeApp(write: WriteRunning?, eject: EjectRunning?) async -> AppState {
        let cli = FakeCLIRunner(responses: [
            "version": .success(Fixtures.data("version_v1")),
            "status": .success(Fixtures.data("status_five_states")),
            "disks": .success(Fixtures.data("disks_v1")),
        ])
        let app = AppState(runner: cli, writeRunner: write, ejectRunner: eject)
        await app.startIfNeeded()
        return app
    }

    /// A successful `move` envelope: admissible, no error, not a dry run.
    private static let moveEnvelope = """
    {"v":1,"cmd":"move","generated_at":"2026-09-30T19:09:00Z","admissible":true,
     "source":"/tmp/owned/src","destination":"/Volumes/Fixture/extmover/src"}
    """

    // MARK: - Eject serialization (one mutating child at a time)

    /// An eject requested while a write is in flight is REFUSED with a
    /// clear message, and the in-flight write is left completely
    /// untouched: same phase, same request identity, no diskutil child,
    /// and its result still lands exactly once when it finishes. (The old
    /// code overwrote writeTask/writeRequestID mid-flight, so the write's
    /// result was silently dropped and two mutating children ran
    /// concurrently.)
    func testEjectRefusedWhileWriteInFlightLeavesWriteUntouched() async {
        let write = FakeWriteRunner()
        write.hold()
        let eject = FakeEjectRunner()
        let app = await makeApp(write: write, eject: eject)
        XCTAssertEqual(app.phase, .ready)

        app.runMove(source: "/tmp/owned/src", diskUUID: "DISK-UUID")
        let started = await DiagnosticTestPump.waitUntil { write.recordedCalls.count == 1 }
        XCTAssertTrue(started, "the move never reached the runner")
        XCTAssertEqual(app.writePhase, .running)
        let requestID = app.writeRequestID

        app.ejectDisk(mountPoint: "/Volumes/Fixture", name: "Fixture")

        XCTAssertNotNil(app.ejectRefusal, "the eject is refused with a clear message")
        XCTAssertTrue(app.ejectRefusal?.contains("Fixture") ?? false,
                      "the refusal names the disk: \(app.ejectRefusal ?? "")")
        XCTAssertEqual(app.writePhase, .running,
                       "the in-flight write's phase is untouched")
        XCTAssertEqual(app.writeRequestID, requestID,
                       "the in-flight write keeps its request identity")
        XCTAssertTrue(eject.recordedCalls.isEmpty,
                      "no eject child is spawned while a write runs")

        // The in-flight write still finishes, and its result lands exactly
        // once — the refusal neither dropped it nor let a second mutating
        // child run alongside it.
        XCTAssertTrue(write.releaseFirst(with: .captured(.json(Self.moveEnvelope))),
                      "the held move is released")
        let settled = await DiagnosticTestPump.waitUntil {
            if case .completed = app.writePhase { return true }
            return false
        }
        XCTAssertTrue(settled, "the in-flight write's result lands")
        guard case let .completed(result) = app.writePhase else {
            return XCTFail("expected completed, got \(app.writePhase)")
        }
        XCTAssertEqual(result.command, .move(source: "/tmp/owned/src", diskUUID: ""))
        XCTAssertNil(app.writeTask)
        XCTAssertNil(app.activeWriteCommand)
        await DiagnosticTestPump.settle()
        guard case .completed = app.writePhase else {
            return XCTFail("the write's result is not overwritten by a late eject answer")
        }
        XCTAssertNotNil(app.ejectRefusal,
                        "the refusal survives until the user dismisses it")
    }

    /// With no eject runner configured, eject is refused truthfully
    /// rather than pretending to run.
    func testEjectRefusedWhenNoRunnerConfigured() async {
        let app = await makeApp(write: FakeWriteRunner(), eject: nil)
        app.ejectDisk(mountPoint: "/Volumes/Fixture", name: "Fixture")
        XCTAssertNotNil(app.ejectRefusal)
        XCTAssertTrue(app.ejectRefusal?.contains("unavailable") ?? false)
        XCTAssertEqual(app.writePhase, .idle,
                       "no write phase is fabricated for an eject that never ran")
    }

    // MARK: - Eject through the bounded seam

    /// A successful eject returns the write phase to idle and refreshes
    /// the status snapshot.
    func testEjectSuccessReturnsToIdleAndRefreshes() async {
        let eject = FakeEjectRunner()
        eject.result = .captured(.json("", exitStatus: 0))
        let app = await makeApp(write: FakeWriteRunner(), eject: eject)
        let refreshesBefore = app.refreshCount

        app.ejectDisk(mountPoint: "/Volumes/Fixture", name: "Fixture")
        XCTAssertEqual(app.writePhase, .running)
        let started = await DiagnosticTestPump.waitUntil { eject.recordedCalls.count == 1 }
        XCTAssertTrue(started, "the eject never reached the runner")
        XCTAssertEqual(eject.recordedCalls, ["/Volumes/Fixture"])

        let settled = await DiagnosticTestPump.waitUntil {
            app.writePhase == .idle && app.refreshCount == refreshesBefore + 1
        }
        XCTAssertTrue(settled, "a successful eject returns to idle and refreshes")
        XCTAssertNil(app.writeTask)
        XCTAssertNil(app.ejectRefusal)
    }

    /// A failed eject surfaces diskutil's own stderr as a refused write
    /// failure, so the error banner can show it.
    func testEjectFailureSurfacesDiskutilStderr() async {
        let eject = FakeEjectRunner()
        eject.result = .captured(.json("", exitStatus: 1, stderr: "Volume is busy"))
        let app = await makeApp(write: FakeWriteRunner(), eject: eject)

        app.ejectDisk(mountPoint: "/Volumes/Fixture", name: "Fixture")
        let settled = await DiagnosticTestPump.waitUntil {
            if case .failed = app.writePhase { return true }
            return false
        }
        XCTAssertTrue(settled, "the eject failure never landed")
        guard case let .failed(.refused(reason)) = app.writePhase else {
            return XCTFail("expected refused, got \(app.writePhase)")
        }
        XCTAssertTrue(reason.contains("Failed to eject Fixture"), reason)
        XCTAssertTrue(reason.contains("Volume is busy"),
                      "diskutil's own message travels verbatim: \(reason)")
        XCTAssertNil(app.writeTask)
    }

    /// Cancelling an in-flight eject records the explicit cancelled state
    /// immediately, and the late answer never lands — the UI text matches
    /// reality. (The proof that cancellation really TERMINATES the
    /// diskutil child lives in EjectRunnerTests over a stub diskutil; the
    /// old raw spawn cancelled only the Swift task and let the eject
    /// proceed while the UI said "cancelled".)
    func testCancelDuringEjectRecordsCancelledAndDropsLateAnswer() async {
        let eject = FakeEjectRunner()
        eject.hold()
        let app = await makeApp(write: FakeWriteRunner(), eject: eject)

        app.ejectDisk(mountPoint: "/Volumes/Fixture", name: "Fixture")
        let started = await DiagnosticTestPump.waitUntil { eject.recordedCalls.count == 1 }
        XCTAssertTrue(started, "the eject never reached the runner")

        app.cancelWrite()
        XCTAssertEqual(app.writePhase, .failed(.unavailable(.cancelled)),
                       "cancel records the explicit cancelled state")

        // The child's late "success" must not overwrite the cancelled
        // state: the task was cancelled and the request identity retired.
        eject.releaseAll(with: .captured(.json("", exitStatus: 0)))
        await DiagnosticTestPump.settle()
        XCTAssertEqual(app.writePhase, .failed(.unavailable(.cancelled)),
                       "the cancelled eject's late answer never lands")
    }
}
