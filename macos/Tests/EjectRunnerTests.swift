import XCTest
@testable import Extmover

/// Eject-seam tests over an owned stub `diskutil`: the eject runs through
/// the same bounded machinery as the write operations (concurrent capped
/// pipe drains, a finite deadline, TERM-then-KILL of the owned child on
/// cancellation). The stub is written inline into this suite's own temp
/// directory; it reads no registry, touches no real volume, and writes
/// nothing but its own pipes and the marker file the test names via its
/// environment. This replaces the old raw `Process` spawn in AppState,
/// which drained stderr only after waitUntilExit on the failure path
/// (deadlock past the 64 KiB pipe buffer, fd leak on success) and never
/// terminated the child on cancel — the UI said "cancelled" while the
/// eject proceeded.
@MainActor
final class EjectRunnerTests: XCTestCase {
    private var tempDir: URL!
    private var stubURL: URL!
    private var markerURL: URL!

    override func setUpWithError() throws {
        try super.setUpWithError()
        tempDir = FileManager.default.temporaryDirectory
            .appendingPathComponent("extmover-eject-runner-\(UUID().uuidString)", isDirectory: true)
        try FileManager.default.createDirectory(at: tempDir, withIntermediateDirectories: true)
        stubURL = tempDir.appendingPathComponent("diskutil-stub.sh")
        markerURL = tempDir.appendingPathComponent("marker.log")
        addTeardownBlock { [tempDir] in
            try? FileManager.default.removeItem(at: tempDir)
        }
    }

    private func writeStub(_ body: String) throws {
        try ("#!/bin/sh\n" + body + "\n")
            .write(to: stubURL, atomically: true, encoding: .utf8)
        try FileManager.default.setAttributes([.posixPermissions: 0o755],
                                              ofItemAtPath: stubURL.path)
    }

    /// The eject seam on a runner whose diskutil is the stub. The CLI
    /// executable itself is never spawned by `eject`.
    private func runner() -> DiagnosticRunner {
        var runner = DiagnosticRunner(
            executableURL: tempDir.appendingPathComponent("unused-cli"),
            // Pinned environment: the hosted test app inherits no shell
            // environment, so PATH is explicit for the stub's /bin/sleep.
            environment: ["PATH": "/usr/bin:/bin",
                          "EXTMOVER_EJECT_MARKER": markerURL.path])
        runner.diskutilExecutableURL = stubURL
        runner.timeout = 10
        return runner
    }

    private func markerContents() -> String {
        (try? String(contentsOf: markerURL, encoding: .utf8)) ?? ""
    }

    private func waitForMarker(_ text: String, seconds: TimeInterval = 5) async -> Bool {
        let deadline = Date().addingTimeInterval(seconds)
        while Date() < deadline {
            if markerContents().contains(text) { return true }
            try? await Task.sleep(nanoseconds: 20_000_000)
        }
        return false
    }

    private func openFDCount() -> Int {
        (try? FileManager.default.contentsOfDirectory(atPath: "/dev/fd").count) ?? -1
    }

    // MARK: - Pipe draining

    /// The stub floods stderr far past the 64 KiB pipe buffer, then exits
    /// 0. The old raw spawn drained stderr only AFTER waitUntilExit and
    /// only on the failure path — this deadlocked here and leaked the
    /// pipe's read fd on success. The bounded machinery drains both
    /// streams concurrently and closes both readers on every path.
    func testEjectFloodingStderrExitsZeroWithoutDeadlock() async throws {
        try writeStub("""
            printf 'start\\n' >> "$EXTMOVER_EJECT_MARKER"
            printf '%s\\n' "$@" >> "$EXTMOVER_EJECT_MARKER"
            i=0
            while [ "$i" -lt 200 ]; do
                printf '%01024d' "$i" >&2
                i=$((i + 1))
            done
            exit 0
            """)
        let fdsBefore = openFDCount()
        let start = Date()
        let result = await runner().eject(mountPoint: "/Volumes/Fixture")
        XCTAssertLessThan(Date().timeIntervalSince(start), 20,
                          "a stderr flood past the pipe buffer must not deadlock the drain")
        guard case let .captured(capture) = result else {
            return XCTFail("expected captured, got \(result)")
        }
        XCTAssertEqual(capture.exitStatus, 0)
        XCTAssertGreaterThanOrEqual(capture.stderr.count, 200 * 1024,
                                    "the flood was drained concurrently, not after exit")
        let marker = markerContents()
        XCTAssertTrue(marker.contains("start"), "the stub ran")
        XCTAssertTrue(marker.contains("eject"), "the verb travels as argv[0]")
        XCTAssertTrue(marker.contains("/Volumes/Fixture"),
                      "the mount point travels as exactly one argument")
        // Both pipe readers are closed on the success path too: the
        // process's open-fd count returns to its baseline (small
        // tolerance for the test host's own transient fds).
        try? await Task.sleep(nanoseconds: 300_000_000)
        let fdsAfter = openFDCount()
        XCTAssertGreaterThanOrEqual(fdsBefore, 0, "/dev/fd is readable on this host")
        XCTAssertLessThanOrEqual(fdsAfter, fdsBefore + 4,
                                 "no pipe fds leak on the success path (before \(fdsBefore), after \(fdsAfter))")
    }

    /// A nonzero exit still captures the exit status and the stderr text
    /// verbatim, so AppState can surface diskutil's own message.
    func testEjectFailureCapturesExitStatusAndStderr() async throws {
        try writeStub("""
            printf 'start\\n' >> "$EXTMOVER_EJECT_MARKER"
            printf 'Volume is busy\\n' >&2
            exit 1
            """)
        let result = await runner().eject(mountPoint: "/Volumes/Fixture")
        guard case let .captured(capture) = result else {
            return XCTFail("expected captured, got \(result)")
        }
        XCTAssertEqual(capture.exitStatus, 1)
        XCTAssertTrue(String(decoding: capture.stderr, as: UTF8.self).contains("Volume is busy"))
    }

    // MARK: - Cancellation really terminates the child

    /// A diskutil that blocks forever and records TERM: cancelling the
    /// awaiting task must really terminate the owned child (TERM, then
    /// KILL after the grace window) — the old raw spawn never signalled
    /// it at all.
    func testEjectCancelTerminatesOwnedChild() async throws {
        try writeStub("""
            printf 'start\\n' >> "$EXTMOVER_EJECT_MARKER"
            note_term() { printf 'TERM\\n' >> "$EXTMOVER_EJECT_MARKER"; }
            trap note_term TERM
            while :; do
                /bin/sleep 60 &
                wait $!
            done
            """)
        let runTask = Task { await runner().eject(mountPoint: "/Volumes/Fixture") }
        let started = await waitForMarker("start")
        XCTAssertTrue(started, "the stub never started")
        runTask.cancel()
        let start = Date()
        let result = await runTask.value
        XCTAssertEqual(result, .unavailable(.cancelled))
        XCTAssertLessThan(Date().timeIntervalSince(start), 10,
                          "cancellation TERMs, escalates and reaps within a bounded wall")
        XCTAssertTrue(markerContents().contains("TERM"),
                      "the owned diskutil child received the TERM")
    }

    // MARK: - Argument safety

    /// A mount point shaped like an option would be parsed as one by
    /// diskutil; it is refused before any child is spawned.
    func testFlagShapedMountPointIsRefusedBeforeSpawn() async throws {
        try writeStub("""
            printf 'start\\n' >> "$EXTMOVER_EJECT_MARKER"
            exit 0
            """)
        let result = await runner().eject(mountPoint: "--force")
        XCTAssertEqual(result, .unavailable(.refusedSource(source: "--force")))
        XCTAssertFalse(FileManager.default.fileExists(atPath: markerURL.path),
                       "refusal happens before any child is spawned")
    }
}

/// Pins the write-termination policy over an owned stub CLI: writes run
/// with NO deadline (a legitimate large move takes minutes; the old 30 s
/// default SIGTERM-killed nearly every real write mid-copy, and the CLI
/// did not handle SIGTERM at all), and cancellation delivers SIGINT
/// first — the signal the CLI routes into its graceful safe-boundary
/// stop — with a longer grace before SIGKILL. Same inline-stub pattern
/// as the eject tests above; the stub touches nothing but its own pipes
/// and the marker file named via its environment.
@MainActor
final class WriteTerminationTests: XCTestCase {
    private var tempDir: URL!
    private var stubURL: URL!
    private var markerURL: URL!

    override func setUpWithError() throws {
        try super.setUpWithError()
        tempDir = FileManager.default.temporaryDirectory
            .appendingPathComponent("extmover-write-termination-\(UUID().uuidString)", isDirectory: true)
        try FileManager.default.createDirectory(at: tempDir, withIntermediateDirectories: true)
        stubURL = tempDir.appendingPathComponent("cli-stub.sh")
        markerURL = tempDir.appendingPathComponent("marker.log")
        addTeardownBlock { [tempDir] in
            try? FileManager.default.removeItem(at: tempDir)
        }
    }

    private func writeStub(_ body: String) throws {
        try ("#!/bin/sh\n" + body + "\n")
            .write(to: stubURL, atomically: true, encoding: .utf8)
        try FileManager.default.setAttributes([.posixPermissions: 0o755],
                                              ofItemAtPath: stubURL.path)
    }

    private func runner() -> DiagnosticRunner {
        DiagnosticRunner(
            executableURL: stubURL,
            environment: ["PATH": "/usr/bin:/bin",
                          "EXTMOVER_TEST_MARKER": markerURL.path])
    }

    private func markerContents() -> String {
        (try? String(contentsOf: markerURL, encoding: .utf8)) ?? ""
    }

    private func waitForMarker(_ text: String, seconds: TimeInterval = 5) async -> Bool {
        let deadline = Date().addingTimeInterval(seconds)
        while Date() < deadline {
            if markerContents().contains(text) { return true }
            try? await Task.sleep(nanoseconds: 20_000_000)
        }
        return false
    }

    /// A write must not inherit the runner's read timeout: with the
    /// default at 0.3 s, a stub that sleeps 1 s then exits 0 completes
    /// successfully — under the old behavior it was TERMed at 0.3 s.
    func testWriteIgnoresRunnerReadTimeout() async throws {
        try writeStub("""
            echo started >> "$EXTMOVER_TEST_MARKER"
            sleep 1
            echo done >> "$EXTMOVER_TEST_MARKER"
            exit 0
            """)
        var runner = runner()
        runner.timeout = 0.3

        let result = await runner.run(WriteCommand.undo)
        guard case let .captured(capture) = result else {
            return XCTFail("write result = \(result), want .captured")
        }
        XCTAssertEqual(capture.exitStatus, 0)
        XCTAssertTrue(markerContents().contains("done"),
                      "stub was killed before finishing — the write inherited the read timeout")
    }

    /// Cancelling a write delivers SIGINT first (the signal the CLI
    /// routes into its graceful safe-boundary stop), not SIGTERM.
    func testWriteCancellationDeliversSIGINTFirst() async throws {
        try writeStub("""
            trap 'echo INT >> "$EXTMOVER_TEST_MARKER"; exit 130' INT
            trap 'echo TERM >> "$EXTMOVER_TEST_MARKER"; exit 143' TERM
            echo started >> "$EXTMOVER_TEST_MARKER"
            sleep 5
            echo slept >> "$EXTMOVER_TEST_MARKER"
            exit 0
            """)
        let runner = runner()

        let task = Task { await runner.run(WriteCommand.undo) }
        let started = await waitForMarker("started")
        XCTAssertTrue(started, "stub never started")
        task.cancel()
        let result = await task.value

        guard case .unavailable(.cancelled) = result else {
            return XCTFail("cancelled write result = \(result), want .unavailable(.cancelled)")
        }
        let gotINT = await waitForMarker("INT")
        XCTAssertTrue(gotINT, "stub never received SIGINT: \(markerContents())")
        XCTAssertFalse(markerContents().contains("TERM"),
                       "stub received SIGTERM before SIGINT: \(markerContents())")
        XCTAssertFalse(markerContents().contains("slept"), "stub ran to completion despite cancel")
    }
}
