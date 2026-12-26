import XCTest
@testable import Extmover

/// Refresh-path responsiveness and deadline tests over an owned stub CLI:
/// the read-only children (version/status/disks) now run off the main
/// actor under a finite deadline, so a spinning volume must not block the
/// main actor and a wedged child must hit the deadline and surface an
/// error instead of blocking forever. Mirrors
/// DiagnosticRunnerTests.testMainActorStaysResponsiveWhileDiagnosticRuns
/// against the refresh path. The stub lives in this suite's own temp
/// directory; it answers canned v1 envelopes, reads no registry, and
/// touches no real volume.
@MainActor
final class RefreshResponsivenessTests: XCTestCase {
    private var tempDir: URL!
    private var stubURL: URL!
    private var markerURL: URL!
    private var sleepFileURL: URL!
    private var wedgeFileURL: URL!

    override func setUpWithError() throws {
        try super.setUpWithError()
        tempDir = FileManager.default.temporaryDirectory
            .appendingPathComponent("extmover-refresh-resp-\(UUID().uuidString)", isDirectory: true)
        try FileManager.default.createDirectory(at: tempDir, withIntermediateDirectories: true)
        stubURL = tempDir.appendingPathComponent("cli-stub.sh")
        markerURL = tempDir.appendingPathComponent("marker.log")
        sleepFileURL = tempDir.appendingPathComponent("sleep-once.flag")
        wedgeFileURL = tempDir.appendingPathComponent("wedge.flag")
        try Self.stubScript.write(to: stubURL, atomically: true, encoding: .utf8)
        try FileManager.default.setAttributes([.posixPermissions: 0o755], ofItemAtPath: stubURL.path)
        addTeardownBlock { [tempDir] in
            try? FileManager.default.removeItem(at: tempDir)
        }
    }

    /// The stub answers canned v1 envelopes per command. Two opt-in modes,
    /// armed by creating a flag file AFTER the handshake:
    ///   sleep-once: the next `status` child removes the flag, sleeps
    ///     $EXTMOVER_STUB_SLEEP seconds, then answers normally.
    ///   wedge: every child records its start, traps TERM into the marker,
    ///     and loops forever without answering.
    private static let stubScript = """
    #!/bin/sh
    cmd=$1
    if [ -n "$EXTMOVER_STUB_WEDGE_FILE" ] && [ -f "$EXTMOVER_STUB_WEDGE_FILE" ]; then
        printf 'start\\n' >> "$EXTMOVER_STUB_MARKER"
        trap 'printf "TERM\\n" >> "$EXTMOVER_STUB_MARKER"; exit 0' TERM
        while :; do
            /bin/sleep 60 &
            wait $!
        done
    fi
    if [ -n "$EXTMOVER_STUB_SLEEP_FILE" ] && [ -f "$EXTMOVER_STUB_SLEEP_FILE" ] && [ "$cmd" = "status" ]; then
        rm -f "$EXTMOVER_STUB_SLEEP_FILE"
        /bin/sleep "${EXTMOVER_STUB_SLEEP:-5}"
    fi
    case $cmd in
      version) printf '%s\\n' '{"v":1,"cmd":"version","generated_at":"2026-09-15T12:00:00Z","cli_version":"0.0-stub","go_version":"go1.0","arch":"arm64","build_commit":"stub"}' ;;
      status)  printf '%s\\n' '{"v":1,"cmd":"status","generated_at":"2026-09-15T12:00:00Z","entries":[],"summary":{"total":0,"ok":0,"offline":0,"broken_symlink":0,"broken_external":0,"broken_both":0}}' ;;
      disks)   printf '%s\\n' '{"v":1,"cmd":"disks","generated_at":"2026-09-15T12:00:00Z","disks":[]}' ;;
      *)       printf 'unknown command\\n' >&2; exit 2 ;;
    esac
    """

    private func makeRunner(readTimeout: TimeInterval) -> ProcessCLIRunner {
        var runner = ProcessCLIRunner(
            executableURL: stubURL,
            // Pinned environment: the hosted test app inherits no shell
            // environment, so PATH is explicit for the stub's /bin/sleep.
            environment: ["PATH": "/usr/bin:/bin",
                          "EXTMOVER_STUB_MARKER": markerURL.path,
                          "EXTMOVER_STUB_SLEEP_FILE": sleepFileURL.path,
                          "EXTMOVER_STUB_WEDGE_FILE": wedgeFileURL.path,
                          "EXTMOVER_STUB_SLEEP": "5"])
        runner.readTimeout = readTimeout
        return runner
    }

    private func makeApp(runner: ProcessCLIRunner) async -> AppState {
        let app = AppState(runner: runner, debounceInterval: 0.05)
        await app.startIfNeeded()
        return app
    }

    private func markerContents() -> String {
        (try? String(contentsOf: markerURL, encoding: .utf8)) ?? ""
    }

    // MARK: - Main-actor responsiveness (mirrors the DiagnosticRunner test)

    /// A status child that sleeps ~5s must not block the main actor: a
    /// ping loop on the main actor keeps being scheduled while the refresh
    /// is in flight, and the refresh still completes afterwards. If the
    /// read path blocked the main actor, the ping loop would get ~one hop
    /// inside the window (it would only run after the block ended).
    func testMainActorStaysResponsiveDuringSlowRefresh() async throws {
        let runner = makeRunner(readTimeout: 30)
        let app = await makeApp(runner: runner)
        XCTAssertEqual(app.phase, .ready)
        let before = app.refreshCount

        // Arm one-shot slow mode: the next status child sleeps 5s.
        try Data().write(to: sleepFileURL)

        let refreshTask = Task { await app.refresh() }
        let start = Date()
        var hops = 0
        while Date().timeIntervalSince(start) < 1.0 {
            await Task.yield()
            hops += 1
        }
        XCTAssertGreaterThanOrEqual(hops, 10,
                                    "the main actor stayed schedulable while the status child slept")

        await refreshTask.value
        XCTAssertEqual(app.refreshCount, before + 1, "the slow refresh eventually completed")
        XCTAssertEqual(app.phase, .ready)
        XCTAssertGreaterThanOrEqual(Date().timeIntervalSince(start), 5.0,
                                    "the child really slept through the window")
    }

    // MARK: - Deadline

    /// A child that never answers must hit the runner's deadline, be
    /// terminated (TERM recorded by the stub's trap), and surface an error
    /// in the app's phase — never block the refresh forever.
    func testWedgedChildHitsDeadlineAndSurfacesError() async throws {
        let runner = makeRunner(readTimeout: 0.5)
        let app = await makeApp(runner: runner)
        XCTAssertEqual(app.phase, .ready)
        let before = app.refreshCount

        try Data().write(to: wedgeFileURL)

        let start = Date()
        await app.refresh()
        let elapsed = Date().timeIntervalSince(start)

        XCTAssertLessThan(elapsed, 10, "the deadline bounded the wedged child")
        XCTAssertGreaterThanOrEqual(elapsed, 0.4, "the deadline was honored before terminating")
        XCTAssertEqual(app.refreshCount, before, "a timed-out refresh is not a completed refresh")
        guard case .failed(let message) = app.phase else {
            return XCTFail("expected the failed phase, got \(app.phase)")
        }
        XCTAssertTrue(message.contains("did not answer within"),
                      "the deadline error surfaces to the UI: \(message)")
        XCTAssertTrue(markerContents().contains("TERM"),
                      "the wedged child received TERM from the owned-child termination")
    }

    // MARK: - runBounded unit cases

    func testRunBoundedCapturesStdoutOnExitZero() async {
        let runner = makeRunner(readTimeout: 5)
        let result = await runner.runBounded(["status", "--json"])
        guard case .success(let data) = result else {
            return XCTFail("expected success, got \(result)")
        }
        XCTAssertNoThrow(try Contract.decodeStatus(data))
    }

    /// A nonzero exit keeps the CLI's stderr verbatim, exactly like the
    /// synchronous path.
    func testRunBoundedNonzeroExitSurfacesCliFailed() async {
        let runner = makeRunner(readTimeout: 5)
        let result = await runner.runBounded(["bogus"])
        guard case .failure(let error) = result,
              case .cliFailed(let code, let stderr) = error as? ContractError else {
            return XCTFail("expected cliFailed, got \(result)")
        }
        XCTAssertEqual(code, 2)
        XCTAssertTrue(stderr.contains("unknown command"))
    }

    func testRunBoundedMissingBinaryIsBinaryNotFound() async {
        let missing = tempDir.appendingPathComponent("missing-cli")
        let runner = ProcessCLIRunner(executableURL: missing, environment: ["PATH": "/usr/bin:/bin"])
        let result = await runner.runBounded(["status", "--json"])
        guard case .failure(let error) = result else {
            return XCTFail("expected failure, got \(result)")
        }
        XCTAssertEqual(error as? ContractError, .binaryNotFound(path: missing.path))
    }

    func testRunBoundedDeadlineReturnsCliTimedOut() async throws {
        let runner = makeRunner(readTimeout: 0.5)
        try Data().write(to: wedgeFileURL)
        let start = Date()
        let result = await runner.runBounded(["status", "--json"])
        XCTAssertLessThan(Date().timeIntervalSince(start), 10,
                          "the deadline bounded the wedged child")
        guard case .failure(let error) = result,
              case .cliTimedOut(let path, let after) = error as? ContractError else {
            return XCTFail("expected cliTimedOut, got \(result)")
        }
        XCTAssertEqual(path, stubURL.path)
        XCTAssertEqual(after, 0.5)
        XCTAssertTrue(markerContents().contains("TERM"),
                      "the wedged child received TERM before the deadline result")
    }
}
