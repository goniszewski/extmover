import XCTest
@testable import Extmover

/// DiagnosticRunner seam tests over the owned `diagnostic-child.sh`
/// fixture: argument-array shape with inert metacharacters, capture of
/// success / verify-exit-1 / ordinary error, launch failure, verbatim
/// malformed bytes, concurrent chatty pipes, explicit overflow, deadline
/// and cancellation with TERM-then-KILL escalation of only the owned
/// child, and a main-actor responsiveness proof. Nothing here touches a
/// real registry, Keychain, installed app or external volume: the child
/// reads no registry and writes nothing but its own pipes and a marker
/// file inside this suite's owned temp directory.
@MainActor
final class DiagnosticRunnerTests: XCTestCase {
    private var tempDir: URL!
    private var markerURL: URL!
    private var fixtureURL: URL!

    override func setUpWithError() throws {
        try super.setUpWithError()
        tempDir = FileManager.default.temporaryDirectory
            .appendingPathComponent("extmover-diag-runner-\(UUID().uuidString)", isDirectory: true)
        try FileManager.default.createDirectory(at: tempDir, withIntermediateDirectories: true)
        markerURL = tempDir.appendingPathComponent("marker.log")
        fixtureURL = tempDir.appendingPathComponent("diagnostic-child.sh")
        // The fixture rides in the test bundle's resources; copy it to an
        // owned temp path and force the executable bit, which bundle
        // copies do not guarantee.
        guard let bundled = Bundle(for: DiagnosticRunnerTests.self)
            .url(forResource: "diagnostic-child", withExtension: "sh") else {
            XCTFail("diagnostic-child.sh must ship in the test bundle resources")
            throw CocoaError(.fileNoSuchFile)
        }
        try FileManager.default.copyItem(at: bundled, to: fixtureURL)
        try FileManager.default.setAttributes([.posixPermissions: 0o755], ofItemAtPath: fixtureURL.path)
        addTeardownBlock { [tempDir] in
            try? FileManager.default.removeItem(at: tempDir)
        }
    }

    private func runner(mode: String,
                        timeout: TimeInterval = 5,
                        outputLimit: Int = 1 << 20) -> DiagnosticRunner {
        DiagnosticRunner(
            executableURL: fixtureURL,
            // The fixture needs nothing from the inherited environment:
            // builtin-only plus an absolute /bin/sleep.
            environment: ["EXTMOVER_DIAGNOSTIC_CHILD_MODE": mode,
                          "EXTMOVER_DIAGNOSTIC_MARKER": markerURL.path],
            outputLimitBytes: outputLimit,
            timeout: timeout)
    }

    private func markerContents() -> String {
        (try? String(contentsOf: markerURL, encoding: .utf8)) ?? ""
    }

    /// Waits until the fixture wrote its start marker. The write sits
    /// immediately before the fixture registers its TERM trap, so once
    /// the marker exists the child is a full participant in the signal
    /// contract — this removes the hosted app's process-startup latency
    /// (which can exceed hundreds of milliseconds) from signal tests.
    private func waitForFixtureStart(seconds: TimeInterval = 5) async -> Bool {
        let deadline = Date().addingTimeInterval(seconds)
        while Date() < deadline {
            if markerContents().contains("start") { return true }
            try? await Task.sleep(nanoseconds: 20_000_000)
        }
        return false
    }

    // MARK: The structural allowlist

    /// The argv is assembled inside the seam and nowhere else: verb, the
    /// source as one argument, `--json`. There is no API through which
    /// another verb or flag could be appended.
    func testCommandArgvIsVerbSourceJSONExactly() {
        XCTAssertEqual(DiagnosticCommand.verify(source: "/tmp/extmover-src").arguments,
                       ["verify", "/tmp/extmover-src", "--json"])
        XCTAssertEqual(DiagnosticCommand.history(source: "/tmp/extmover-src").arguments,
                       ["history", "/tmp/extmover-src", "--json"])
    }

    /// A source carrying shell metacharacters travels as exactly one
    /// literal argument and no interpreter ever evaluates it: the marker
    /// file is the tripwire (the fixture appends `start`; only a shell
    /// evaluating the source could append `TOUCHED`).
    func testSourceWithShellMetacharactersStaysOneInertArgument() async {
        let evil = "p'; printf 'TOUCHED\\n' >> \"$EXTMOVER_DIAGNOSTIC_MARKER\"; echo '"
        let result = await runner(mode: "argv-echo").run(.verify(source: evil))
        guard case let .captured(capture) = result else {
            return XCTFail("expected captured, got \(result)")
        }
        XCTAssertEqual(capture.exitStatus, 0)
        let lines = String(decoding: capture.stdout, as: UTF8.self)
            .split(separator: "\n", omittingEmptySubsequences: true)
            .map(String.init)
        XCTAssertEqual(lines, ["verify", evil, "--json"],
                       "the source travels as exactly one literal argument")
        XCTAssertEqual(markerContents(), "start\n",
                       "no interpreter may evaluate the source")
    }

    /// The CLI extracts flags from any argument position, so a source
    /// spelled like an option (`--baseline` would record a manifest — a
    /// write!) is refused before any child is spawned.
    func testFlagShapedSourcesAreRefusedBeforeSpawn() async {
        for source in ["--baseline", "-baseline", "--json=1"] {
            let result = await runner(mode: "argv-echo").run(.verify(source: source))
            XCTAssertEqual(result, .unavailable(.refusedSource(source: source)))
        }
        let historyResult = await runner(mode: "argv-echo").run(.history(source: "--baseline"))
        XCTAssertEqual(historyResult, .unavailable(.refusedSource(source: "--baseline")))
        XCTAssertFalse(FileManager.default.fileExists(atPath: markerURL.path),
                       "refusal happens before any child is spawned")
    }

    // MARK: Capture semantics

    func testSuccessCapturesStdoutAndExitZero() async throws {
        let result = await runner(mode: "envelope-ok").run(.verify(source: "/tmp/extmover-src"))
        guard case let .captured(capture) = result else {
            return XCTFail("expected captured, got \(result)")
        }
        XCTAssertEqual(capture.exitStatus, 0)
        XCTAssertTrue(capture.stderr.isEmpty)
        let report = try Contract.decodeVerify(capture.stdout)
        XCTAssertEqual(report.outcome, .match)
        XCTAssertEqual(report.filesMatched, 3)
    }

    /// `verify` exits 1 for drift with perfectly valid JSON on stdout:
    /// the seam carries stdout plus the exit status instead of treating
    /// the answer as a runner failure.
    func testVerifyExitOneStillReturnsCapturedStdout() async throws {
        let result = await runner(mode: "envelope-drift").run(.verify(source: "/tmp/extmover-src"))
        guard case let .captured(capture) = result else {
            return XCTFail("expected captured, got \(result)")
        }
        XCTAssertEqual(capture.exitStatus, 1, "the drift exit status is carried, not discarded")
        let report = try Contract.decodeVerify(capture.stdout)
        XCTAssertEqual(report.outcome, .differences)
        XCTAssertEqual(report.changed.first?.path, "lake.txt")
    }

    func testOrdinaryErrorKeepsExitStatusAndStderr() async {
        let result = await runner(mode: "usage-error").run(.history(source: "/tmp/extmover-src"))
        guard case let .captured(capture) = result else {
            return XCTFail("expected captured, got \(result)")
        }
        XCTAssertEqual(capture.exitStatus, 2)
        XCTAssertTrue(String(decoding: capture.stderr, as: UTF8.self).contains("unknown diagnostic shape"))
        XCTAssertTrue(capture.stdout.isEmpty)
    }

    func testLaunchFailureIsExplicitlyUnavailable() async {
        let broken = DiagnosticRunner(
            executableURL: tempDir.appendingPathComponent("missing-binary"),
            environment: nil)
        let result = await broken.run(.verify(source: "/tmp/extmover-src"))
        guard case let .unavailable(failure) = result,
              case let .launchFailed(path, _) = failure else {
            return XCTFail("expected launchFailed, got \(result)")
        }
        XCTAssertTrue(path.hasSuffix("missing-binary"))
    }

    /// The seam never interprets: malformed bytes come back verbatim for
    /// the decoder layer (tested elsewhere) to reject.
    func testMalformedOutputIsReturnedVerbatimWithoutInterpretation() async {
        let result = await runner(mode: "garbage").run(.verify(source: "/tmp/extmover-src"))
        guard case let .captured(capture) = result else {
            return XCTFail("expected captured, got \(result)")
        }
        XCTAssertEqual(capture.exitStatus, 0)
        XCTAssertEqual(capture.stdout, Data("this is not json".utf8))
    }

    // MARK: Concurrent pipes

    /// 100 KiB on each stream: a sequential drain would block reading
    /// stdout while stderr fills its 64 KiB pipe buffer and never reach
    /// EOF — this finishing at all is the concurrency proof.
    func testConcurrentChattyPipesDrainWithoutDeadlock() async {
        let start = Date()
        let result = await runner(mode: "chatty").run(.history(source: "/tmp/extmover-src"))
        XCTAssertLessThan(Date().timeIntervalSince(start), 10)
        guard case let .captured(capture) = result else {
            return XCTFail("expected captured, got \(result)")
        }
        XCTAssertEqual(capture.exitStatus, 0)
        XCTAssertGreaterThanOrEqual(capture.stdout.count, 100 * 1024)
        XCTAssertGreaterThanOrEqual(capture.stderr.count, 100 * 1024)
    }

    func testFastExitNeverReturnsTruncatedSuccess() async {
        for mode in ["fast-overflow", "fast-stderr-overflow"] {
            for _ in 0..<30 {
                let result = await runner(mode: mode, outputLimit: 1)
                    .run(.verify(source: "/tmp/owned-fixture"))
                XCTAssertEqual(result, .unavailable(.outputOverflow(limitBytes: 1)))
            }
        }
    }

    // MARK: Bounded output

    /// Past the per-stream cap the run is an explicit unavailable result,
    /// never a truncated capture posing as success.
    func testOversizedOutputIsUnavailableNeverTruncatedSuccess() async {
        let result = await runner(mode: "oversized", outputLimit: 4096)
            .run(.verify(source: "/tmp/extmover-src"))
        XCTAssertEqual(result, .unavailable(.outputOverflow(limitBytes: 4096)))
    }

    // MARK: Deadline, cancellation, ownership

    func testDeadlineTerminatesSlowChildWithinBoundedWall() async {
        let start = Date()
        let result = await runner(mode: "slow", timeout: 0.4).run(.verify(source: "/tmp/extmover-src"))
        let elapsed = Date().timeIntervalSince(start)
        XCTAssertEqual(result, .unavailable(.timedOut))
        XCTAssertGreaterThanOrEqual(elapsed, 0.3, "the deadline is honored before terminating")
        XCTAssertLessThanOrEqual(elapsed, 5,
                                 "deadline plus reap finishes far below the child's 30 s sleep")
    }

    /// The stubborn child ignores SIGTERM: the marker proves TERM was
    /// delivered to the owned process first, the elapsed bound proves the
    /// grace window is finite and KILL escalation actually happened (the
    /// child would otherwise outlive this test by a minute).
    func testStubbornChildGetsTermThenKillAndFinishesBounded() async {
        let start = Date()
        let runTask = Task { await runner(mode: "stubborn", timeout: 3).run(.verify(source: "/tmp/extmover-src")) }
        let started = await waitForFixtureStart()
        XCTAssertTrue(started, "the fixture never started")
        try? await Task.sleep(nanoseconds: 50_000_000)
        let result = await runTask.value
        let elapsed = Date().timeIntervalSince(start)
        XCTAssertEqual(result, .unavailable(.timedOut))
        let marker = markerContents()
        XCTAssertTrue(marker.contains("start"), "the fixture ran")
        XCTAssertTrue(marker.contains("TERM"), "SIGTERM was delivered to the owned child before escalation")
        XCTAssertGreaterThanOrEqual(elapsed, 3.5, "the full one-second grace window is honored before KILL")
        XCTAssertLessThanOrEqual(elapsed, 12, "escalation to KILL bounds the whole operation and pipe drain")
    }

    /// Cancelling the awaiting task terminates only the exact child this
    /// operation created — the marker records the fixture receiving TERM
    /// — and the operation finishes without an unbounded wait.
    func testCancellationTerminatesTheOwnedChild() async {
        let runTask = Task { await runner(mode: "stubborn", timeout: 5).run(.verify(source: "/tmp/extmover-src")) }
        let started = await waitForFixtureStart()
        XCTAssertTrue(started, "the fixture never started")
        try? await Task.sleep(nanoseconds: 50_000_000)
        runTask.cancel()
        let start = Date()
        let result = await runTask.value
        let elapsed = Date().timeIntervalSince(start)
        XCTAssertEqual(result, .unavailable(.cancelled))
        XCTAssertLessThanOrEqual(elapsed, 8, "cancellation TERMs, escalates and reaps within a bounded wall")
        XCTAssertTrue(markerContents().contains("TERM"), "the owned fixture received the TERM")
    }

    /// The UI actor is never blocked: while a slow diagnostic is in
    /// flight from a MainActor task (the production call shape), the main
    /// actor keeps servicing yields. A run that blocked or occupied the
    /// main actor would leave zero hops inside the window, because the
    /// blocked run task was enqueued first.
    func testMainActorStaysResponsiveWhileDiagnosticRuns() async {
        let runner = self.runner(mode: "slow", timeout: 0.5)
        let runTask = Task { await runner.run(.verify(source: "/tmp/extmover-src")) }
        let start = Date()
        var hops = 0
        // The child lives past 0.5 s (it is TERMed at the deadline), so
        // every hop inside this 0.35 s window happens while the
        // diagnostic is in flight.
        while Date().timeIntervalSince(start) < 0.35 {
            await Task.yield()
            hops += 1
        }
        XCTAssertGreaterThanOrEqual(hops, 10, "the main actor stayed schedulable during the run")
        let result = await runTask.value
        XCTAssertEqual(result, .unavailable(.timedOut), "the slow child was bounded by the deadline")
    }
}
