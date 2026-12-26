import XCTest
@testable import Extmover

/// Regression tests for the suggestions dashboard re-measurement after a
/// write operation. A successful move reclaims a preset path (it becomes a
/// symlink, which detection no longer offers) and a restore brings it
/// back; the dashboard must re-measure so it never shows stale sizes —
/// but only when sizes were already loaded, so a write never starts a
/// slow scan the user never asked for.
@MainActor
final class PresetRemeasureTests: XCTestCase {

    /// Diagnostic stub recording the commands it was asked to run and
    /// answering with a canned presets envelope.
    final class StubDiagnostics: DiagnosticRunning {
        private(set) var commands: [DiagnosticCommand] = []
        let result: DiagnosticResult

        init(result: DiagnosticResult) {
            self.result = result
        }

        func run(_ command: DiagnosticCommand) async -> DiagnosticResult {
            commands.append(command)
            return result
        }
    }

    private func makeApp(_ diagnostics: DiagnosticRunning) async -> AppState {
        let runner = FakeCLIRunner(responses: [
            "version": .success(Fixtures.data("version_v1")),
            "status": .success(Fixtures.data("status_five_states")),
            "disks": .success(Fixtures.data("disks_v1")),
        ])
        let app = AppState(runner: runner, diagnosticRunner: diagnostics)
        await app.startIfNeeded()
        return app
    }

    private func presetsResult() -> DiagnosticResult {
        .captured(DiagnosticCapture(stdout: Fixtures.data("presets_detected"),
                                    stderr: Data(), exitStatus: 0))
    }

    /// Spins the run loop until the measurement settles (or the bound is
    /// hit, which fails the test).
    private func waitForMeasurement(_ app: AppState) async {
        for _ in 0..<200 {
            switch app.presetSizesPhase {
            case .loaded, .failed:
                return
            default:
                await Task.yield()
            }
        }
        XCTFail("measurement did not settle: \(app.presetSizesPhase)")
    }

    func testRemeasureDoesNothingWhenSizesNeverLoaded() async {
        let stub = StubDiagnostics(result: presetsResult())
        let app = await makeApp(stub)
        XCTAssertEqual(app.phase, .ready)
        XCTAssertNil(app.presetSizes)

        app.remeasurePresetSizesIfLoaded()
        await Task.yield()

        XCTAssertTrue(stub.commands.isEmpty,
                      "a write must not start a slow scan nobody asked for")
        XCTAssertEqual(app.presetSizesPhase, .idle)
        XCTAssertNil(app.presetSizes)
    }

    func testRemeasureReloadsSizesAlreadyOnDisplay() async {
        let stub = StubDiagnostics(result: presetsResult())
        let app = await makeApp(stub)

        // The dashboard measured once, as its appear does.
        app.loadPresetSizes()
        await waitForMeasurement(app)
        guard case .loaded = app.presetSizesPhase else {
            return XCTFail("initial measurement did not load: \(app.presetSizesPhase)")
        }
        XCTAssertNotNil(app.presetSizes)
        let callsAfterFirst = stub.commands.count
        XCTAssertEqual(stub.commands.last, .presetsWithSizes)

        // A write completes: the dashboard re-measures with no new gesture.
        app.remeasurePresetSizesIfLoaded()
        await waitForMeasurement(app)

        XCTAssertEqual(stub.commands.count, callsAfterFirst + 1,
                       "exactly one new measurement after the write")
        XCTAssertEqual(stub.commands.last, .presetsWithSizes)
        guard case .loaded = app.presetSizesPhase else {
            return XCTFail("re-measurement did not load: \(app.presetSizesPhase)")
        }
        XCTAssertNotNil(app.presetSizes)
    }
}
