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

    private func appWith(diagnostics: FakeDiagnosticRunner) -> AppState {
        let app = AppState(
            runner: FakeCLIRunner(responses: [
                "version": .success(Fixtures.data("version_v1")),
                "status": .success(Fixtures.data("status_five_states")),
                "disks": .success(Fixtures.data("disks_v1")),
            ]),
            now: { [pinnedNow] in pinnedNow },
            diagnosticRunner: diagnostics)
        app.startIfNeeded()
        return app
    }

    /// Pumps the run loop until the condition holds or the deadline passes.
    private func pump(until condition: () -> Bool, seconds: TimeInterval = 5) -> Bool {
        let deadline = Date().addingTimeInterval(seconds)
        while Date() < deadline {
            if condition() { return true }
            RunLoop.main.run(until: Date().addingTimeInterval(0.02))
        }
        return condition()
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

    func testAnalyzeLoadsReportThroughBoundedSeam() {
        let fake = FakeDiagnosticRunner(analyze: .captured(.json(Self.analyzeJSON(root: "/Users/test/Library", bytes: 4096))))
        let app = appWith(diagnostics: fake)

        app.runAnalyze(path: "/Users/test/Library")
        guard case .running = app.analysis else {
            return XCTFail("analysis should be running, got \(app.analysis)")
        }
        XCTAssertTrue(pump { if case .loaded = app.analysis { return true }; return false })
        guard case let .loaded(report) = app.analysis else {
            return XCTFail("analysis should be loaded, got \(app.analysis)")
        }
        XCTAssertEqual(report.path, "/Users/test/Library")
        XCTAssertEqual(report.logicalBytes, 4096)
        // The command traveled through the allowlist, assembled in one place.
        XCTAssertEqual(fake.recordedCalls.first,
                       .analyze(path: "/Users/test/Library", depth: 3, maxNodes: 20_000))
    }

    func testSupersededSurveyAnswerIsDropped() {
        let fake = FakeDiagnosticRunner()
        fake.hold("analyze")
        let app = appWith(diagnostics: fake)

        // Start the first survey and wait until its (held) call is
        // recorded before starting the second: task scheduling order is
        // not guaranteed, and releaseFirst below releases held calls in
        // recording order, so the two starts must be serialized.
        app.runAnalyze(path: "/first")
        XCTAssertTrue(pump { fake.recordedCalls.count == 1 })
        app.runAnalyze(path: "/second")
        XCTAssertTrue(pump { fake.recordedCalls.count == 2 })

        // The first (superseded) answer arrives late and must be dropped.
        XCTAssertTrue(fake.releaseFirst("analyze", with: .captured(.json(Self.analyzeJSON(root: "/first", bytes: 1)))))
        // Give the superseded task time to deliver its answer.
        _ = pump(until: { false }, seconds: 0.3)
        if case let .loaded(report) = app.analysis {
            return XCTFail("superseded answer must be dropped, got loaded \(report.path)")
        }
        guard case .running = app.analysis else {
            return XCTFail("superseded answer changed the phase, got \(app.analysis)")
        }

        // The current request's answer lands.
        XCTAssertTrue(fake.releaseFirst("analyze", with: .captured(.json(Self.analyzeJSON(root: "/second", bytes: 2)))))
        XCTAssertTrue(pump { if case .loaded = app.analysis { return true }; return false })
        guard case let .loaded(report) = app.analysis else {
            return XCTFail("expected loaded, got \(app.analysis)")
        }
        XCTAssertEqual(report.path, "/second")
    }

    func testFailedSurveySurfacesMessage() {
        let fake = FakeDiagnosticRunner(analyze: .unavailable(.timedOut))
        let app = appWith(diagnostics: fake)
        app.runAnalyze(path: "/slow")
        XCTAssertTrue(pump {
            if case .failed = app.analysis { return true }; return false
        })
        guard case let .failed(message, path) = app.analysis else {
            return XCTFail("expected failed, got \(app.analysis)")
        }
        XCTAssertEqual(path, "/slow")
        XCTAssertFalse(message.isEmpty)
    }

    func testCancelAnalysisReturnsToIdle() {
        let fake = FakeDiagnosticRunner()
        fake.hold("analyze")
        let app = appWith(diagnostics: fake)
        app.runAnalyze(path: "/Users/test")
        XCTAssertTrue(pump { fake.recordedCalls.count == 1 })
        app.cancelAnalysis()
        guard case .idle = app.analysis else {
            return XCTFail("cancel must return to idle, got \(app.analysis)")
        }
        // A late answer after cancellation is dropped.
        fake.releaseAll(with: .captured(.json(Self.analyzeJSON(root: "/Users/test", bytes: 1))))
        _ = pump(until: { false }, seconds: 0.3)
        guard case .idle = app.analysis else {
            return XCTFail("late answer after cancel must be dropped, got \(app.analysis)")
        }
    }

    // MARK: - Dashboard derivation

    func testSuggestionsRankByMeasuredSize() {
        let fake = FakeDiagnosticRunner(presets: .captured(.json(Self.presetsJSON)))
        let app = appWith(diagnostics: fake)
        app.loadPresetSizes()
        XCTAssertTrue(pump { app.presetSizes != nil })

        let suggestions = app.suggestions
        XCTAssertEqual(suggestions.count, 3)
        // Largest first; decoding never re-sorts, the derivation does.
        XCTAssertEqual(suggestions.map(\.name),
                       ["Xcode DerivedData", "Xcode Archives", "npm Cache"])
        XCTAssertEqual(app.potentialFreeBytes, 14_500_000_000)
        XCTAssertTrue(suggestions[0].regenerable)
        XCTAssertFalse(suggestions[1].regenerable)
    }

    func testPotentialFreeBytesIsNilBeforeMeasurement() {
        let app = appWith(diagnostics: FakeDiagnosticRunner())
        XCTAssertNil(app.potentialFreeBytes)
        XCTAssertTrue(app.suggestions.isEmpty)
    }

    func testActivityFeedLoadsNewestLastAsEmitted() {
        let fake = FakeDiagnosticRunner(historyAll: .captured(.json(Self.historyAllJSON)))
        let app = appWith(diagnostics: fake)
        app.loadActivityFeed()
        XCTAssertTrue(pump { app.activityFeed != nil })
        XCTAssertEqual(app.activityFeed?.count, 2)
        // The CLI's own order is kept (oldest first); the view reverses.
        XCTAssertEqual(app.activityFeed?.first?.event, "move")
        XCTAssertEqual(app.activityFeed?.last?.event, "undo")
    }

    func testAnalysisRequiresReadyPhaseAndRunner() {
        // No diagnostic runner at all: every control stays truthfully inert.
        let app = AppState(runner: FakeCLIRunner(responses: [
            "version": .success(Fixtures.data("version_v1")),
            "status": .success(Fixtures.data("status_five_states")),
            "disks": .success(Fixtures.data("disks_v1")),
        ]), now: { [pinnedNow] in pinnedNow })
        app.startIfNeeded()
        XCTAssertFalse(app.canRunAnalysis)
        app.runAnalyze(path: "/Users/test")
        guard case .idle = app.analysis else {
            return XCTFail("without a runner nothing may start, got \(app.analysis)")
        }
    }
}
