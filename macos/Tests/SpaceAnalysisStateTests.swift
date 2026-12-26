import Foundation
import XCTest
@testable import Extmover

/// AppState space-analysis and dashboard flow tests: surveys load through
/// the bounded seam, superseded answers are dropped by request identity,
/// and the dashboard's suggestions derive only from measured data.
/// Nothing here spawns a child.
@MainActor
final class SpaceAnalysisStateTests: XCTestCase {
    private let pinnedNow = Date(timeIntervalSince1970: 10_000)

    private func appWith(diagnostics: FakeDiagnosticRunner) async -> AppState {
        let app = AppState(
            runner: FakeCLIRunner(responses: [
                "version": .success(Fixtures.data("version_v1")),
                "status": .success(Fixtures.data("status_five_states")),
                "disks": .success(Fixtures.data("disks_v1")),
            ]),
            now: { [pinnedNow] in pinnedNow },
            diagnosticRunner: diagnostics)
        await app.startIfNeeded()
        return app
    }

    /// Pumps until the condition holds or the deadline passes. DELIBERATE
    /// UPDATE: yields to the main actor instead of spinning RunLoop.main.
    /// These test methods are async now (the handshake is awaited), so the
    /// test method itself occupies the main actor — a RunLoop spin would
    /// starve the very MainActor tasks the condition waits for. Awaiting
    /// releases the actor between checks.
    private func pump(until condition: () -> Bool, seconds: TimeInterval = 5) async -> Bool {
        let deadline = Date().addingTimeInterval(seconds)
        while Date() < deadline {
            if condition() { return true }
            await Task.yield()
            try? await Task.sleep(nanoseconds: 2_000_000)
        }
        return condition()
    }

    /// Asserts the pumped condition, hoisting the await out of XCTAssert's
    /// autoclosure (which cannot be async).
    @discardableResult
    private func expectPump(_ condition: () -> Bool, _ message: String = "",
                            seconds: TimeInterval = 5) async -> Bool {
        let settled = await pump(until: condition, seconds: seconds)
        XCTAssertTrue(settled, message)
        return settled
    }

    private static func analyzeJSON(root: String, bytes: Int64) -> String {
        """
        {"v":1,"cmd":"analyze","generated_at":"2026-12-20T21:00:00Z",
         "path":"\(root)","logical_bytes":\(bytes),"file_count":1,"dir_count":1,"symlink_count":0,
         "tree":{"name":"root","path":"\(root)","kind":"directory","size_bytes":\(bytes),
                 "children":[{"name":"a.bin","path":"\(root)/a.bin","kind":"file","size_bytes":\(bytes)}]}}
        """
    }

    private static let presetsJSON = """
    {"v":1,"cmd":"presets","generated_at":"2026-12-20T21:00:00Z","detected":[
      {"id":"xcode-derived-data","name":"Xcode DerivedData","description":"d","category":"build-cache",
       "method":"native-config","paths":["Library/Developer/Xcode/DerivedData"],
       "found_path":"/Users/test/Library/Developer/Xcode/DerivedData","regenerable":true,
       "size_bytes":12000000000},
      {"id":"npm-cache","name":"npm Cache","description":"d","category":"package-manager",
       "method":"native-config","paths":[".npm"],"found_path":"/Users/test/.npm",
       "regenerable":true,"size_bytes":500000000},
      {"id":"xcode-archives","name":"Xcode Archives","description":"d","category":"build-output",
       "method":"symlink","paths":["Library/Developer/Xcode/Archives"],
       "found_path":"/Users/test/Library/Developer/Xcode/Archives","regenerable":false,
       "warning":"Archives are needed for App Store submission and crash symbolication.",
       "size_bytes":2000000000}
    ]}
    """

    private static let historyAllJSON = """
    {"v":1,"cmd":"history","generated_at":"2026-12-20T21:00:00Z","events":[
      {"at":"2026-12-20T20:00:00Z","event":"move","entry_id":"E1","source":"/Users/test/A","external_path":"/Volumes/D/extmover/A"},
      {"at":"2026-12-20T20:05:00Z","event":"undo","entry_id":"E1","source":"/Users/test/A","external_path":"/Volumes/D/extmover/A"}
    ]}
    """

    // MARK: - Survey lifecycle

    func testAnalyzeLoadsReportThroughBoundedSeam() async {
        let fake = FakeDiagnosticRunner(analyze: .captured(.json(Self.analyzeJSON(root: "/Users/test/Library", bytes: 4096))))
        let app = await appWith(diagnostics: fake)

        app.runAnalyze(path: "/Users/test/Library")
        guard case .running = app.analysis else {
            return XCTFail("analysis should be running, got \(app.analysis)")
        }
        await expectPump( { if case .loaded = app.analysis { return true }; return false })
        guard case let .loaded(report) = app.analysis else {
            return XCTFail("analysis should be loaded, got \(app.analysis)")
        }
        XCTAssertEqual(report.path, "/Users/test/Library")
        XCTAssertEqual(report.logicalBytes, 4096)
        // The command traveled through the allowlist, assembled in one place.
        XCTAssertEqual(fake.recordedCalls.first,
                       .analyze(path: "/Users/test/Library", depth: 3, maxNodes: 20_000))
    }

    func testSupersededSurveyAnswerIsDropped() async {
        let fake = FakeDiagnosticRunner()
        fake.hold("analyze")
        let app = await appWith(diagnostics: fake)

        // Start the first survey and wait until its (held) call is
        // recorded before starting the second: task scheduling order is
        // not guaranteed, and releaseFirst below releases held calls in
        // recording order, so the two starts must be serialized.
        app.runAnalyze(path: "/first")
        await expectPump( { fake.recordedCalls.count == 1 })
        app.runAnalyze(path: "/second")
        await expectPump( { fake.recordedCalls.count == 2 })

        // The first (superseded) answer arrives late and must be dropped.
        XCTAssertTrue(fake.releaseFirst("analyze", with: .captured(.json(Self.analyzeJSON(root: "/first", bytes: 1)))))
        // Give the superseded task time to deliver its answer.
        _ = await pump(until: { false }, seconds: 0.3)
        if case let .loaded(report) = app.analysis {
            return XCTFail("superseded answer must be dropped, got loaded \(report.path)")
        }
        guard case .running = app.analysis else {
            return XCTFail("superseded answer changed the phase, got \(app.analysis)")
        }

        // The current request's answer lands.
        XCTAssertTrue(fake.releaseFirst("analyze", with: .captured(.json(Self.analyzeJSON(root: "/second", bytes: 2)))))
        await expectPump( { if case .loaded = app.analysis { return true }; return false })
        guard case let .loaded(report) = app.analysis else {
            return XCTFail("expected loaded, got \(app.analysis)")
        }
        XCTAssertEqual(report.path, "/second")
    }

    func testFailedSurveySurfacesMessage() async {
        let fake = FakeDiagnosticRunner(analyze: .unavailable(.timedOut))
        let app = await appWith(diagnostics: fake)
        app.runAnalyze(path: "/slow")
        await expectPump( {
            if case .failed = app.analysis { return true }; return false
        })
        guard case let .failed(message, path) = app.analysis else {
            return XCTFail("expected failed, got \(app.analysis)")
        }
        XCTAssertEqual(path, "/slow")
        XCTAssertFalse(message.isEmpty)
    }

    func testCancelAnalysisReturnsToIdle() async {
        let fake = FakeDiagnosticRunner()
        fake.hold("analyze")
        let app = await appWith(diagnostics: fake)
        app.runAnalyze(path: "/Users/test")
        await expectPump( { fake.recordedCalls.count == 1 })
        app.cancelAnalysis()
        guard case .idle = app.analysis else {
            return XCTFail("cancel must return to idle, got \(app.analysis)")
        }
        // A late answer after cancellation is dropped.
        fake.releaseAll(with: .captured(.json(Self.analyzeJSON(root: "/Users/test", bytes: 1))))
        _ = await pump(until: { false }, seconds: 0.3)
        guard case .idle = app.analysis else {
            return XCTFail("late answer after cancel must be dropped, got \(app.analysis)")
        }
    }

    // MARK: - Dashboard derivation

    func testSuggestionsRankByMeasuredSize() async {
        let fake = FakeDiagnosticRunner(presets: .captured(.json(Self.presetsJSON)))
        let app = await appWith(diagnostics: fake)
        app.loadPresetSizes()
        await expectPump( { app.presetSizes != nil })

        let suggestions = app.suggestions
        XCTAssertEqual(suggestions.count, 3)
        // Largest first; decoding never re-sorts, the derivation does.
        XCTAssertEqual(suggestions.map(\.name),
                       ["Xcode DerivedData", "Xcode Archives", "npm Cache"])
        XCTAssertEqual(app.potentialFreeBytes, 14_500_000_000)
        XCTAssertTrue(suggestions[0].regenerable)
        XCTAssertFalse(suggestions[1].regenerable)
    }

    func testPotentialFreeBytesIsNilBeforeMeasurement() async {
        let app = await appWith(diagnostics: FakeDiagnosticRunner())
        XCTAssertNil(app.potentialFreeBytes)
        XCTAssertTrue(app.suggestions.isEmpty)
    }

    // MARK: - Suggestion icon tooltips

    func testSuggestionIconHelpTextExplainsRegenerability() {
        let regenerable = AppState.SpaceSuggestion(id: "a", name: "A", path: "/a", sizeBytes: 1,
                                                   category: "c", regenerable: true, method: "m",
                                                   warning: nil)
        XCTAssertTrue(regenerable.iconHelpText.contains("recreates it on its own"))
        XCTAssertFalse(regenerable.iconHelpText.contains("Warning:"),
                       "no warning means no warning suffix")

        let plain = AppState.SpaceSuggestion(id: "b", name: "B", path: "/b", sizeBytes: 1,
                                             category: "c", regenerable: false, method: "m",
                                             warning: nil)
        XCTAssertTrue(plain.iconHelpText.contains("will not bring it back automatically"))
        XCTAssertFalse(plain.iconHelpText.contains("Warning:"))
    }

    func testSuggestionHelpTextAppendsPresetWarning() async {
        let fake = FakeDiagnosticRunner(presets: .captured(.json(Self.presetsJSON)))
        let app = await appWith(diagnostics: fake)
        app.loadPresetSizes()
        await expectPump( { app.presetSizes != nil })

        guard let archives = app.suggestions.first(where: { $0.name == "Xcode Archives" }) else {
            return XCTFail("expected the Xcode Archives suggestion")
        }
        XCTAssertEqual(archives.warning,
                       "Archives are needed for App Store submission and crash symbolication.")
        XCTAssertTrue(archives.iconHelpText.contains(
            "Warning: Archives are needed for App Store submission"))

        guard let npm = app.suggestions.first(where: { $0.name == "npm Cache" }) else {
            return XCTFail("expected the npm Cache suggestion")
        }
        XCTAssertNil(npm.warning)
        XCTAssertFalse(npm.iconHelpText.contains("Warning:"))
    }

    func testActivityFeedLoadsNewestLastAsEmitted() async {
        let fake = FakeDiagnosticRunner(historyAll: .captured(.json(Self.historyAllJSON)))
        let app = await appWith(diagnostics: fake)
        app.loadActivityFeed()
        await expectPump( { app.activityFeed != nil })
        XCTAssertEqual(app.activityFeed?.count, 2)
        // The CLI's own order is kept (oldest first); the view reverses.
        XCTAssertEqual(app.activityFeed?.first?.event, "move")
        XCTAssertEqual(app.activityFeed?.last?.event, "undo")
    }

    func testAnalysisRequiresReadyPhaseAndRunner() async {
        // No diagnostic runner at all: every control stays truthfully inert.
        let app = AppState(runner: FakeCLIRunner(responses: [
            "version": .success(Fixtures.data("version_v1")),
            "status": .success(Fixtures.data("status_five_states")),
            "disks": .success(Fixtures.data("disks_v1")),
        ]), now: { [pinnedNow] in pinnedNow })
        await app.startIfNeeded()
        XCTAssertFalse(app.canRunAnalysis)
        app.runAnalyze(path: "/Users/test")
        guard case .idle = app.analysis else {
            return XCTFail("without a runner nothing may start, got \(app.analysis)")
        }
    }

    // MARK: - Dashboard measurement lifecycle

    private static func progressEvent(done: Int64, total: Int64, name: String? = nil) -> ProgressEvent {
        ProgressEvent(phase: "measuring", bytesDone: 0, bytesTotal: 0,
                      filesDone: done, filesTotal: total,
                      currentFile: nil, message: name)
    }

    func testMeasurementPublishesProgressThenLoaded() async {
        let fake = FakeDiagnosticRunner(presets: .captured(.json(Self.presetsJSON)))
        fake.hold("presets")
        let app = await appWith(diagnostics: fake)

        app.loadPresetSizes()
        guard case let .measuring(measured, total, _) = app.presetSizesPhase,
              measured == 0, total == 0 else {
            return XCTFail("measurement should start measuring, got \(app.presetSizesPhase)")
        }
        await expectPump( { fake.recordedCalls.count == 1 })

        // Streamed per-candidate progress updates the published phase.
        fake.emitProgress(at: 0, Self.progressEvent(done: 1, total: 3, name: "Xcode DerivedData"))
        await expectPump( {
            if case let .measuring(m, t, n) = app.presetSizesPhase {
                return m == 1 && t == 3 && n == "Xcode DerivedData"
            }
            return false
        })

        // The final answer lands: loaded, with the measured data.
        XCTAssertTrue(fake.releaseFirst("presets", with: .captured(.json(Self.presetsJSON))))
        await expectPump( { app.presetSizesPhase == .loaded })
        XCTAssertEqual(app.presetSizes?.count, 3)
    }

    func testMeasurementFailureSurfacesReason() async {
        let fake = FakeDiagnosticRunner(presets: .unavailable(.timedOut))
        let app = await appWith(diagnostics: fake)

        app.loadPresetSizes()
        await expectPump( {
            if case .failed = app.presetSizesPhase { return true }; return false
        })
        guard case let .failed(message) = app.presetSizesPhase else {
            return XCTFail("expected failed, got \(app.presetSizesPhase)")
        }
        XCTAssertFalse(message.isEmpty)
        XCTAssertNil(app.presetSizes)
    }

    func testMeasurementWithoutRunnerFailsTruthfully() async {
        // A click that cannot run must surface a reason, never no-op.
        let app = AppState(runner: FakeCLIRunner(responses: [
            "version": .success(Fixtures.data("version_v1")),
            "status": .success(Fixtures.data("status_five_states")),
            "disks": .success(Fixtures.data("disks_v1")),
        ]), now: { [pinnedNow] in pinnedNow })
        await app.startIfNeeded()
        XCTAssertFalse(app.canRunAnalysis)

        app.loadPresetSizes()
        guard case let .failed(message) = app.presetSizesPhase else {
            return XCTFail("expected an immediate truthful failure, got \(app.presetSizesPhase)")
        }
        XCTAssertFalse(message.isEmpty)
    }

    func testSupersededMeasurementAnswerIsDropped() async {
        let fake = FakeDiagnosticRunner()
        fake.hold("presets")
        let app = await appWith(diagnostics: fake)

        app.loadPresetSizes()
        await expectPump( { fake.recordedCalls.count == 1 })
        app.loadPresetSizes()
        await expectPump( { fake.recordedCalls.count == 2 })

        // The superseded run's late answer must not land.
        XCTAssertTrue(fake.releaseFirst("presets", with: .captured(.json(Self.presetsJSON))))
        _ = await pump(until: { false }, seconds: 0.3)
        XCTAssertNil(app.presetSizes)
        guard case .measuring = app.presetSizesPhase else {
            return XCTFail("superseded answer changed the phase, got \(app.presetSizesPhase)")
        }

        // The current run's answer lands.
        XCTAssertTrue(fake.releaseFirst("presets", with: .captured(.json(Self.presetsJSON))))
        await expectPump( { app.presetSizesPhase == .loaded })
        XCTAssertEqual(app.presetSizes?.count, 3)
    }

    func testStaleProgressEventIsDropped() async {
        let fake = FakeDiagnosticRunner()
        fake.hold("presets")
        let app = await appWith(diagnostics: fake)

        app.loadPresetSizes()
        await expectPump( { fake.recordedCalls.count == 1 })
        app.loadPresetSizes()
        await expectPump( { fake.recordedCalls.count == 2 })

        // Progress from the superseded request (handler 0) is dropped.
        fake.emitProgress(at: 0, Self.progressEvent(done: 2, total: 3, name: "Stale"))
        _ = await pump(until: { false }, seconds: 0.3)
        guard case let .measuring(measured, total, name) = app.presetSizesPhase else {
            return XCTFail("expected measuring, got \(app.presetSizesPhase)")
        }
        XCTAssertEqual(measured, 0)
        XCTAssertEqual(total, 0)
        XCTAssertEqual(name, "")

        // Progress from the current request (handler 1) applies.
        fake.emitProgress(at: 1, Self.progressEvent(done: 1, total: 3, name: "Fresh"))
        await expectPump( {
            if case let .measuring(m, t, n) = app.presetSizesPhase {
                return m == 1 && t == 3 && n == "Fresh"
            }
            return false
        })
    }
}
