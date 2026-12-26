import XCTest
@testable import Extmover

/// Deterministic synthetic children flood stderr before stdout. The fixture
/// owns a cancellable watchdog and its sleep child, cancels and waits for both
/// before exit, and never leaves a delayed signal aimed at an expired PID.
/// No registry, installed app, external volume or user data is involved.
final class CLIRunnerDualPipeTests: XCTestCase {
    private static let drainTimeout: TimeInterval = 30
    /// One builtin write of this size; 1024 of them per stream = 2 MiB,
    /// an order of magnitude past any Darwin pipe buffer.
    private static let blockSize = 2048
    private static let blockCount = 1024

    private var tempDir: URL!
    private var fixtureURL: URL!

    override func setUpWithError() throws {
        try super.setUpWithError()
        tempDir = FileManager.default.temporaryDirectory
            .appendingPathComponent("extmover-cli-runner-\(UUID().uuidString)", isDirectory: true)
        try FileManager.default.createDirectory(at: tempDir, withIntermediateDirectories: true)
        addTeardownBlock { [tempDir] in
            try? FileManager.default.removeItem(at: tempDir)
        }
        fixtureURL = tempDir.appendingPathComponent("dual-pipe-child.sh")
    }

    /// Pinned environment: the hosted test app inherits no shell
    /// environment, so PATH is explicit for the fixture's /bin/sleep.
    private func runner(executable: URL? = nil) -> ProcessCLIRunner {
        ProcessCLIRunner(
            executableURL: executable ?? fixtureURL,
            environment: ["PATH": "/usr/bin:/bin"])
    }

    private func writeFixture(_ body: String) throws {
        try ("#!/bin/sh\n" + body + "\n")
            .write(to: fixtureURL, atomically: true, encoding: .utf8)
        try FileManager.default.setAttributes([.posixPermissions: 0o755],
                                              ofItemAtPath: fixtureURL.path)
    }

    /// The fixture deadline bounds the runner itself, so this call has joined
    /// its child and both readers before teardown removes anything. An outer
    /// expectation alone cannot cancel ProcessCLIRunner's private Process.
    private func boundedRun(_ runner: CLIRunning) -> Result<Data, Error>? {
        let started = Date()
        let outcome = Result { try runner.run([]) }
        XCTAssertLessThan(Date().timeIntervalSince(started), Self.drainTimeout)
        return outcome
    }

    /// The regression: the child floods stderr past pipe capacity while
    /// still holding its stdout open — a sequential drain can never reach
    /// stdout EOF — then floods stdout the same way before exiting zero.
    /// Concurrent draining finishes inside the bound with the stdout
    /// bytes exactly as the child wrote them.
    func testStderrFloodBeforeStdoutFloodDrainsWithoutDeadlock() throws {
        let block = String(repeating: "0", count: Self.blockSize)
        try writeFloodFixture(timeout: 15)
        let expectedStdout = Data(String(repeating: block, count: Self.blockCount).utf8)

        guard let outcome = boundedRun(runner()) else { return }
        guard case let .success(stdout) = outcome else {
            return XCTFail("expected success, got \(outcome)")
        }
        XCTAssertEqual(stdout, expectedStdout,
                       "stdout arrives unaltered despite both floods exceeding the pipe buffer")
        try assertWatchdogReaped()
    }

    /// The HEAD sequential read order stalls until the owned fixture's short
    /// watchdog interrupts it. Cleanup completes before the runner returns.
    func testSequentialDrainNegativeControlTimesOutAndReapsWatchdog() throws {
        try writeFloodFixture(timeout: 2)
        guard let outcome = boundedRun(SequentialDrainRunner(executableURL: fixtureURL)) else { return }
        guard case let .failure(error) = outcome,
              case let .cliFailed(code, _) = error as? ContractError else {
            return XCTFail("old sequential drain unexpectedly completed: \(outcome)")
        }
        XCTAssertEqual(code, 124, "the fixture deadline, not a successful flood, ended the old drain")
        try assertWatchdogReaped()
    }

    private func writeFloodFixture(timeout: Int) throws {
        try writeFixture("""
            shell_pid=$$
            (
                sleeper=""
                finish_watchdog() {
                    trap - EXIT TERM INT HUP
                    if [ -n "$sleeper" ]; then
                        kill -TERM "$sleeper" 2>/dev/null || true
                        wait "$sleeper" 2>/dev/null || true
                    fi
                    printf 'reaped\\n' > "\(tempDir.path)/watchdog-reaped"
                }
                trap finish_watchdog EXIT
                trap 'exit 0' TERM INT HUP
                sleep \(timeout) &
                sleeper=$!
                wait "$sleeper"
                sleeper=""
                kill -TERM "$shell_pid"
            ) >/dev/null 2>&1 &
            watchdog=$!
            finish_fixture() {
                trap - EXIT TERM INT HUP
                kill -TERM "$watchdog" 2>/dev/null || true
                wait "$watchdog" 2>/dev/null || true
            }
            trap finish_fixture EXIT
            trap 'exit 124' TERM INT HUP
            i=0
            while [ "$i" -lt \(Self.blockCount) ]; do
                printf '%0\(Self.blockSize)d' 0 1>&2
                i=$((i + 1))
            done
            i=0
            while [ "$i" -lt \(Self.blockCount) ]; do
                printf '%0\(Self.blockSize)d' 0
                i=$((i + 1))
            done
            """)
    }

    private func assertWatchdogReaped() throws {
        let marker = tempDir.appendingPathComponent("watchdog-reaped")
        XCTAssertEqual(try String(contentsOf: marker, encoding: .utf8), "reaped\n",
                       "fixture exit must wait for its watchdog and sleep cleanup")
    }

    /// A nonzero exit still surfaces as `ContractError.cliFailed` with the
    /// exit status and the stderr text unchanged.
    func testNonzeroExitSurfacesStderrThroughCliFailed() throws {
        try writeFixture("printf 'ignored stdout'; printf 'boom: usage error' >&2; exit 7")
        XCTAssertThrowsError(try runner().run([])) { error in
            XCTAssertEqual(error as? ContractError,
                           .cliFailed(exitCode: 7, stderr: "boom: usage error"))
        }
    }

    /// A child killed by a signal never wedges the drain: EOF arrives at
    /// death and the signal surfaces as a nonzero `cliFailed` status.
    func testSignalledChildSurfacesNonzeroExitThroughCliFailed() throws {
        try writeFixture("kill -9 \"$$\"")
        XCTAssertThrowsError(try runner().run([])) { error in
            guard case let .cliFailed(code, stderr) = error as? ContractError else {
                return XCTFail("expected cliFailed, got \(error)")
            }
            XCTAssertNotEqual(code, 0, "a signalled child is never a success")
            XCTAssertTrue(stderr.isEmpty, "a killed child leaves no stderr text")
        }
    }

    /// A missing binary still maps to `binaryNotFound` with the exact
    /// path; nothing was spawned, so no drain machinery started.
    func testMissingBinaryMapsToBinaryNotFound() {
        let missing = tempDir.appendingPathComponent("missing-binary")
        XCTAssertThrowsError(try runner(executable: missing).run([])) { error in
            XCTAssertEqual(error as? ContractError, .binaryNotFound(path: missing.path))
        }
    }

    /// A binary that EXISTS but cannot be exec'd (no permission bit) is
    /// reported honestly as `cliNotExecutable` — never mislabeled
    /// "not found", which would send the user chasing a missing file
    /// when the real problem is permissions. (Foundation reports this
    /// identically to a missing file on current macOS, so the mapping
    /// consults the filesystem itself.)
    func testPermissionDeniedMapsToCliNotExecutable() throws {
        let notExecutable = tempDir.appendingPathComponent("no-exec-bit")
        try Data("#!/bin/sh\nexit 0\n".utf8).write(to: notExecutable)
        try FileManager.default.setAttributes([.posixPermissions: 0o644],
                                              ofItemAtPath: notExecutable.path)
        XCTAssertThrowsError(try runner(executable: notExecutable).run([])) { error in
            guard case let .cliNotExecutable(path, reason) = error as? ContractError else {
                return XCTFail("expected cliNotExecutable, got \(error)")
            }
            XCTAssertEqual(path, notExecutable.path)
            XCTAssertTrue(reason.lowercased().contains("permission")
                            || reason.lowercased().contains("executable"),
                          "the reason names the actual failure: \(reason)")
        }
    }

    /// An executable file with an unresolvable format (no shebang, not a
    /// binary) fails with exec-format — reported as `cliNotExecutable`
    /// with the system's reason, never as "not found".
    func testExecFormatErrorMapsToCliNotExecutable() throws {
        let badFormat = tempDir.appendingPathComponent("bad-format")
        try Data("this is neither a script nor a binary".utf8).write(to: badFormat)
        try FileManager.default.setAttributes([.posixPermissions: 0o755],
                                              ofItemAtPath: badFormat.path)
        XCTAssertThrowsError(try runner(executable: badFormat).run([])) { error in
            guard case let .cliNotExecutable(path, reason) = error as? ContractError else {
                return XCTFail("expected cliNotExecutable, got \(error)")
            }
            XCTAssertEqual(path, badFormat.path)
            XCTAssertFalse(reason.isEmpty, "the system's reason travels verbatim")
        }
    }
}

/// The old production read order, retained only as the bounded negative control.
private struct SequentialDrainRunner: CLIRunning {
    let executableURL: URL

    func run(_ args: [String]) throws -> Data {
        let process = Process()
        process.executableURL = executableURL
        process.arguments = args
        process.environment = ["PATH": "/usr/bin:/bin"]
        let stdout = Pipe(), stderr = Pipe()
        process.standardOutput = stdout
        process.standardError = stderr
        try process.run()
        let out = stdout.fileHandleForReading.readDataToEndOfFile()
        let err = stderr.fileHandleForReading.readDataToEndOfFile()
        process.waitUntilExit()
        guard process.terminationStatus == 0 else {
            throw ContractError.cliFailed(exitCode: Int(process.terminationStatus),
                                          stderr: String(decoding: err, as: UTF8.self))
        }
        return out
    }
}
