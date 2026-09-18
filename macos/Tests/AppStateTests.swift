import XCTest
@testable import Extmover

/// AppState behavior over the fake runner: handshake gating, fail-closed
/// mismatch, refresh debouncing, and mount-event coalescing.
@MainActor
final class AppStateTests: XCTestCase {
    private func fakeRunner(version: Result<Data, Error> = .success(Fixtures.data("version_v1")),
                            status: Result<Data, Error> = .success(Fixtures.data("status_five_states")),
                            disks: Result<Data, Error> = .success(Fixtures.data("disks_v1"))) -> FakeCLIRunner {
        FakeCLIRunner(responses: ["version": version, "status": status, "disks": disks])
    }

    func testSuccessfulHandshakePopulatesReadyState() {
        let runner = fakeRunner()
        let app = AppState.started(runner: runner)
        XCTAssertEqual(app.phase, .ready)
        XCTAssertEqual(app.cliVersion?.cliVersion, "e69dd57-dirty-app06")
        XCTAssertEqual(app.status?.summary.total, 5)
        XCTAssertEqual(app.disks?.disks.first?.name, "extmover-fixture")
        XCTAssertNotNil(app.lastChecked)
        XCTAssertEqual(app.refreshCount, 1)
        // version, status, disks — exactly one spawn per command.
        XCTAssertEqual(runner.calls.map { $0.first }, ["version", "status", "disks"])
    }

    func testContractMismatchDisablesOperationSurfaces() {
        let runner = fakeRunner(version: .failure(ContractError.versionMismatch(expected: 1, received: 2)))
        // The real runner returns bytes; simulate a CLI answering v2.
        let runner2 = fakeRunner(version: .success(Fixtures.data("version_v2_mismatch")))
        _ = runner
        let app = AppState.started(runner: runner2)
        XCTAssertEqual(app.phase, .contractMismatch(expected: 1, received: 2))
        XCTAssertNil(app.status, "fail closed: no status surface on mismatch")
        XCTAssertNil(app.disks, "fail closed: no disk surface on mismatch")
        XCTAssertFalse(app.needsAttention)

        // Refresh requests are ignored while the gate is closed.
        app.refresh()
        app.requestRefresh()
        XCTAssertEqual(app.phase, .contractMismatch(expected: 1, received: 2))
        XCTAssertNil(app.status)
    }

    func testCLIFailureSurfacesGate() {
        let runner = fakeRunner(status: .failure(ContractError.cliFailed(exitCode: 1, stderr: "registry unreadable")))
        let app = AppState.started(runner: runner)
        // The handshake itself passed, but its first refresh failed, so the
        // gate is closed with the CLI's error surfaced verbatim.
        guard case let .failed(message) = app.phase else {
            return XCTFail("expected failed phase, got \(app.phase)")
        }
        XCTAssertTrue(message.contains("registry unreadable"))
        XCTAssertNil(app.status, "no fabricated snapshot when no refresh ever succeeded")

        // While the gate is closed, data commands are refused outright.
        app.refresh()
        app.requestRefresh()
        XCTAssertEqual(runner.calls.count, 2, "version+status only; gated refresh never spawns")

        // Recovery: retrying the handshake with a healthy CLI reopens.
        runner.responses["status"] = .success(Fixtures.data("status_five_states"))
        app.retryHandshake()
        XCTAssertEqual(app.phase, .ready)
        XCTAssertEqual(app.status?.summary.total, 5)
    }

    func testDebouncedRequestsCollapseIntoOneRefresh() async throws {
        let runner = fakeRunner()
        let app = AppState(runner: runner, debounceInterval: 0.3)
        app.startIfNeeded()
        XCTAssertEqual(app.refreshCount, 1) // the initial refresh
        let before = app.refreshCount

        // A mount-event storm: three requests inside the debounce window.
        app.requestRefresh()
        app.requestRefresh()
        app.requestRefresh()

        // Wait out the debounce window plus margin.
        try await Task.sleep(nanoseconds: 1_200_000_000)
        XCTAssertEqual(app.refreshCount, before + 1, "three mount events inside the window trigger exactly one refresh")
    }

    func testRetryHandshakeRecoversFromMismatch() {
        let runner = fakeRunner(version: .success(Fixtures.data("version_v2_mismatch")))
        let app = AppState.started(runner: runner)
        XCTAssertEqual(app.phase, .contractMismatch(expected: 1, received: 2))

        runner.responses["version"] = .success(Fixtures.data("version_v1"))
        app.retryHandshake()
        XCTAssertEqual(app.phase, .ready)
        XCTAssertEqual(app.status?.summary.total, 5)
    }

    func testMenuBarSymbolsAndLabels() {
        let app = AppState.started(runner: fakeRunner())
        XCTAssertTrue(app.needsAttention, "fixture has broken entries")
        XCTAssertEqual(app.menuBarSymbol, "externaldrive.badge.exclamationmark")
        XCTAssertEqual(app.menuBarAccessibilityLabel, "Extmover, 3 broken links")

        let healthy = FakeCLIRunner(responses: [
            "version": .success(Fixtures.data("version_v1")),
            "status": .success(Data("""
            {"v":1,"cmd":"status","generated_at":"2026-09-15T12:00:00Z",
             "entries":[{"id":"1","status":"ok","source":"/h/src/Photos","source_kind":"symlink",
                         "external_path":"/Volumes/d/Photos","read_target":"/Volumes/d/Photos",
                         "disk_uuid":"u","disk_name":"d","disk_mounted":true,
                         "recorded_size_bytes":1,"moved_at":"2026-09-01T12:00:00Z","imported":false,
                         "checked_at":"2026-09-15T12:00:00Z","repair_safe":false,"restore_safe":false}],
             "summary":{"total":1,"ok":1,"offline":0,"broken_symlink":0,"broken_external":0,"broken_both":0}}
            """.utf8)),
            "disks": .success(Fixtures.data("disks_v1")),
        ])
        let quiet = AppState(runner: healthy, debounceInterval: 0.2)
        quiet.startIfNeeded()
        XCTAssertEqual(quiet.menuBarSymbol, "externaldrive")
        XCTAssertEqual(quiet.menuBarAccessibilityLabel, "Extmover, all 1 link healthy")
    }
}
