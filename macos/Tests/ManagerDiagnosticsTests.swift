import Foundation
import SwiftUI
import XCTest
@testable import Extmover

extension DiagnosticCapture {
    /// A captured run from inline envelope bytes.
    static func json(_ text: String, exitStatus: Int32 = 0, stderr: String = "") -> DiagnosticCapture {
        DiagnosticCapture(stdout: Data(text.utf8), stderr: Data(stderr.utf8), exitStatus: exitStatus)
    }
}

/// Fake bounded-diagnostic runner for the diagnostics state tests: canned
/// results per command kind, a record of every command, and an optional
/// hold point that defers answers until the test releases them — making
/// the generation, cancellation and removal race guards deterministic.
/// Nothing here spawns anything.
final class FakeDiagnosticRunner: DiagnosticRunning, @unchecked Sendable {
    private struct HeldCall {
        let command: DiagnosticCommand
        let continuation: CheckedContinuation<DiagnosticResult, Never>
    }

    private let lock = NSLock()
    private var calls: [DiagnosticCommand] = []
    private var results: [String: DiagnosticResult] = [:]
    private var kindsToHold: Set<String> = []
    private var held: [HeldCall] = []

    var recordedCalls: [DiagnosticCommand] {
        lock.lock(); defer { lock.unlock() }
        return calls
    }

    init(verify: DiagnosticResult? = nil, history: DiagnosticResult? = nil) {
        if let verify { results["verify"] = verify }
        if let history { results["history"] = history }
    }

    /// Holds every run of the named kind ("verify" / "history") until
    /// released, so the test controls exactly when an answer arrives.
    func hold(_ kind: String) {
        lock.lock(); defer { lock.unlock() }
        kindsToHold.insert(kind)
    }

    func run(_ command: DiagnosticCommand) async -> DiagnosticResult {
        let kind = Self.kind(of: command)
        let shouldHold = lock.withLock {
            calls.append(command)
            return kindsToHold.contains(kind)
        }
        if shouldHold {
            return await withCheckedContinuation { continuation in
                lock.withLock {
                    held.append(HeldCall(command: command, continuation: continuation))
                }
            }
        }
        return lock.withLock {
            results[kind] ?? .captured(.json(Self.fallbackHistory))
        }
    }

    /// Resumes the oldest held run of `kind` with `result`.
    @discardableResult
    func releaseFirst(_ kind: String, with result: DiagnosticResult) -> Bool {
        lock.lock(); defer { lock.unlock() }
        guard let index = held.firstIndex(where: { Self.kind(of: $0.command) == kind }) else { return false }
        held.remove(at: index).continuation.resume(returning: result)
        return true
    }

    /// Resumes every held run (in hold order) with `result`.
    func releaseAll(with result: DiagnosticResult) {
        lock.lock()
        let draining = held
        held.removeAll()
        lock.unlock()
        for call in draining {
            call.continuation.resume(returning: result)
        }
    }

    /// A decodable empty-history envelope: incidental history loads in
    /// tests that only exercise verify land as a real, empty answer.
    private static let fallbackHistory =
        "{\"v\":1,\"cmd\":\"history\",\"generated_at\":\"2026-09-30T19:08:57Z\",\"events\":[]}"

    private static func kind(of command: DiagnosticCommand) -> String {
        switch command {
        case .verify: return "verify"
        case .history: return "history"
        }
    }
}

/// Inline envelope bytes matching the status fixture's entries, so state
/// tests can bind results to those exact identities.
enum TestEnvelopes {
    static let photosID = "01K5ZQ00000000000000000001"
    static let photosSource = "/tmp/extmover-app06-fixtures/home/src/Photos"
    static let archiveID = "01K5ZQ00000000000000000002"
    static let archiveSource = "/tmp/extmover-app06-fixtures/home/src/Archive"

    static let noManifestHint =
        "no stored manifest for this entry: moved before manifests were kept; write one with: extmover verify <source> --baseline"

    static func verifyJSON(ok: Bool,
                           verifiable: Bool,
                           filesMatched: Int = 0,
                           error: String? = nil,
                           source: String = photosSource) -> String {
        let errorPart = error.map { ",\"error\":\"\($0)\"" } ?? ""
        return """
        {"v":1,"cmd":"verify","generated_at":"2026-09-30T19:07:57Z","ok":\(ok),"verifiable":\(verifiable),
         "source":"\(source)","external_path":"/Volumes/extmover-fixture/extmover/Photos",
         "manifest_path":"/tmp/owned/manifests/E1.json","manifest_written_at":"2026-09-30T19:07:57Z",
         "files_matched":\(filesMatched)\(errorPart)}
        """
    }

    static func historyJSON(records: [(at: String, event: String)]) -> String {
        let rows = records.map { record in
            """
            {"at":"\(record.at)","event":"\(record.event)","entry_id":"\(photosID)","source":"\(photosSource)","external_path":"/Volumes/extmover-fixture/extmover/Photos"}
            """
        }
        return """
        {"v":1,"cmd":"history","generated_at":"2026-09-30T19:08:57Z","events":[\(rows.joined(separator: ","))]}
        """
    }

    static let emptyHistory =
        "{\"v\":1,\"cmd\":\"history\",\"generated_at\":\"2026-09-30T19:08:57Z\",\"events\":[]}"
}

/// Deterministic MainActor test plumbing: bounded waits that yield the
/// main actor until the app's diagnostic tasks reach the fake runner.
@MainActor
enum DiagnosticTestPump {
    @discardableResult
    static func waitUntil(timeout: TimeInterval = 2,
                          _ condition: () -> Bool) async -> Bool {
        let deadline = Date().addingTimeInterval(timeout)
        while Date() < deadline {
            if condition() { return true }
            await Task.yield()
            try? await Task.sleep(nanoseconds: 2_000_000)
        }
        return false
    }

    static func settle(steps: Int = 4) async {
        for _ in 0..<steps { await Task.yield() }
    }
}

/// Presentation facts for the Manager diagnostics detail, pinned against
/// the golden verify fixtures and inline envelopes: truthful labels for
/// every outcome, CLI-only guidance for missing manifests, bounded detail
/// and history, and the strict read-only shape of everything the app can
/// ask the CLI to do. Actual production usability remains an attended
/// acceptance check.
@MainActor
final class ManagerDiagnosticsTests: XCTestCase {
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

    private func photosEntry(in app: AppState) -> StatusEntry {
        app.status!.entries.first { $0.id == TestEnvelopes.photosID }!
    }

    private func offlineEntry(in app: AppState) -> StatusEntry {
        app.status!.entries.first { $0.id == TestEnvelopes.archiveID }!
    }

    // MARK: Truthful labels over the golden fixtures

    func testGoldenFixtureOutcomesRenderTruthfulFacts() throws {
        let match = try Contract.decodeVerify(Fixtures.data("verify-match"))
        let matchFacts = VerifyFacts(entry: photosEntry(in: appWith(diagnostics: FakeDiagnosticRunner())),
                                     diagnosis: VerifyDiagnosis(entryID: TestEnvelopes.photosID,
                                                                source: TestEnvelopes.photosSource,
                                                                report: match, checkedAt: pinnedNow))
        XCTAssertEqual(matchFacts.headline, "Matches stored manifest")
        XCTAssertEqual(matchFacts.tint, Color.green)
        // Before the Q03 hierarchy split this asserted `lines.contains(…)`
        // over the mixed detail+metadata array; the match count is now the
        // exact primary detail, the manifest timestamp secondary metadata.
        XCTAssertEqual(matchFacts.primaryLines, ["3 files matched."])
        XCTAssertEqual(matchFacts.secondaryLines.count, 1)
        XCTAssertTrue(matchFacts.secondaryLines[0].hasPrefix("Compared against the manifest written "))
        XCTAssertNil(matchFacts.guidance)

        let drift = try Contract.decodeVerify(Fixtures.data("verify-differences"))
        let driftFacts = VerifyFacts(entry: photosEntry(in: appWith(diagnostics: FakeDiagnosticRunner())),
                                     diagnosis: VerifyDiagnosis(entryID: TestEnvelopes.photosID,
                                                                source: TestEnvelopes.photosSource,
                                                                report: drift, checkedAt: pinnedNow))
        XCTAssertEqual(driftFacts.headline, "Drift detected (verify exit 1)",
                       "the CLI's nonzero drift exit stays visible in the label")
        XCTAssertTrue(driftFacts.primaryLines.contains { $0.contains("lake.txt") })
        XCTAssertTrue(driftFacts.primaryLines.contains { $0.contains("beach.txt") })
        XCTAssertTrue(driftFacts.primaryLines.contains { $0.contains("stray.dat") })
        XCTAssertNil(driftFacts.guidance)

        let unverifiable = try Contract.decodeVerify(Fixtures.data("verify-unverifiable"))
        let unverifiableFacts = VerifyFacts(entry: photosEntry(in: appWith(diagnostics: FakeDiagnosticRunner())),
                                            diagnosis: VerifyDiagnosis(entryID: TestEnvelopes.photosID,
                                                                       source: TestEnvelopes.photosSource,
                                                                       report: unverifiable, checkedAt: pinnedNow))
        XCTAssertEqual(unverifiableFacts.headline, "Unverifiable")
        XCTAssertEqual(unverifiableFacts.guidance, unverifiable.error,
                       "the guidance is the CLI's error verbatim")
        XCTAssertTrue(unverifiableFacts.guidance?.contains("extmover verify <source> --baseline") ?? false,
                      "the only baseline guidance is the CLI command, not an in-app control")
    }

    func testRunnerFailuresRenderExplicitHeadlines() {
        let app = appWith(diagnostics: FakeDiagnosticRunner())
        for (failure, expected) in [
            (DiagnosticFailure.unavailable(.timedOut), "Verification timed out"),
            (DiagnosticFailure.unavailable(.cancelled), "Cancelled"),
            (DiagnosticFailure.noEnvelope(exitCode: 1, stderr: "error: registry unreadable"),
             "Verification failed (exit 1)"),
        ] {
            let facts = VerifyFacts(entry: photosEntry(in: app), failure: failure, checkedAt: pinnedNow)
            XCTAssertEqual(facts.headline, expected)
            XCTAssertFalse(facts.accessibilitySummary.isEmpty)
        }
        let journalFailure = HistoryFacts.failed(.noEnvelope(exitCode: 1, stderr: "error: journal corrupt"),
                                                 checkedAt: pinnedNow)
        XCTAssertTrue(journalFailure.failureText?.contains("journal corrupt") ?? false)
        let empty = HistoryFacts.empty(checkedAt: pinnedNow)
        XCTAssertEqual(empty.emptyText, "No lifecycle records for this source.",
                       "no records is its own state, distinct from unreadable")
        XCTAssertNotEqual(empty.emptyText, HistoryFacts.idle().emptyText)
    }

    // MARK: Bounded presentation

    func testDifferenceLinesAreBoundedWithTruthfulCount() throws {
        var report = try Contract.decodeVerify(Fixtures.data("verify-differences"))
        report.changed = (0..<12).map { VerifyDifference(path: "node-\($0).txt", details: ["content changed"]) }
        let all = VerifyFacts.differenceLines(report)
        let lines = VerifyFacts.bounded(all)
        XCTAssertEqual(lines.count, VerifyFacts.lineLimit + 1)
        XCTAssertTrue(lines.last?.contains("… and \(all.count - VerifyFacts.lineLimit) more detail lines not shown") ?? false,
                      "the omitted drift is counted truthfully, never silently dropped")
        XCTAssertFalse(lines.last?.contains("node-\(report.changed.count - 1).txt") ?? false)
    }

    func testHistoryFactsKeepJournalOrderAndBoundTheWindow() throws {
        let report = try Contract.decodeHistory(Fixtures.data("history"))
        XCTAssertEqual(report.events.count, 4)
        let facts = HistoryFacts.loaded(HistoryDiagnosis(entryID: TestEnvelopes.photosID,
                                                         source: TestEnvelopes.photosSource,
                                                         records: report.events, checkedAt: pinnedNow))
        XCTAssertEqual(facts.rows.map(\.event), ["move", "import", "repair", "undo"],
                       "the journal's own order, never re-sorted")
        XCTAssertEqual(facts.olderNotShown, 0)

        let twelve = (0..<12).map { index -> JournalRecord in
            let at = try! Date("2026-09-30T19:0\(index % 10):\(index % 60)Z", strategy: .iso8601)
            return JournalRecord(at: at, event: "move", entryID: TestEnvelopes.photosID,
                                 source: TestEnvelopes.photosSource,
                                 externalPath: "/Volumes/extmover-fixture/extmover/Photos")
        }
        let bounded = HistoryFacts.loaded(HistoryDiagnosis(entryID: TestEnvelopes.photosID,
                                                           source: TestEnvelopes.photosSource,
                                                           records: twelve, checkedAt: pinnedNow))
        XCTAssertEqual(bounded.rows.count, HistoryFacts.rowLimit)
        XCTAssertEqual(bounded.olderNotShown, 4)
        XCTAssertEqual(bounded.rows.map(\.event), Array(repeating: "move", count: HistoryFacts.rowLimit))
        XCTAssertEqual(bounded.rows.last?.at, twelve.last?.at, "the window keeps the most recent records")
    }

    // MARK: Snapshot-sourced context

    func testOfflineEntryContextComesFromSnapshotOnly() {
        let app = appWith(diagnostics: FakeDiagnosticRunner())
        let offline = offlineEntry(in: app)
        XCTAssertFalse(offline.diskMounted)
        let facts = VerifyFacts(entry: offline)
        // Before the Q03 hierarchy split this was the single `lines` array;
        // the snapshot context is now secondary metadata, and there is no
        // primary detail at all in the idle state.
        XCTAssertEqual(facts.secondaryLines,
                       ["Disk “Gone-Disk” is not mounted; the CLI will report what it can see."],
                       "the hint names the snapshot's disk, nothing else is invented")
        XCTAssertTrue(facts.primaryLines.isEmpty)
    }

    // MARK: The whole surface stays write-free

    /// Driving every diagnostics entry point the UI exposes — selection,
    /// reload, verify, both cancels — against a state machine that records
    /// each command: every argv is exactly `[verb, source, "--json"]` for
    /// the allowlisted verbs, with no flag and no writable verb ever
    /// expressible through the app.
    func testEveryDiagnosticActionIsReadOnlyByShape() async {
        let diagnostics = FakeDiagnosticRunner(
            verify: .captured(.json(TestEnvelopes.verifyJSON(ok: true, verifiable: true, filesMatched: 3))),
            history: .captured(.json(TestEnvelopes.historyJSON(records: []))))
        let app = appWith(diagnostics: diagnostics)
        let entry = photosEntry(in: app)

        app.selectEntry(entry)
        await DiagnosticTestPump.waitUntil { diagnostics.recordedCalls.count == 1 }
        await DiagnosticTestPump.settle()

        app.reloadHistory(for: entry)
        await DiagnosticTestPump.waitUntil { diagnostics.recordedCalls.count == 2 }
        await DiagnosticTestPump.settle()

        app.runVerify(for: entry)
        await DiagnosticTestPump.waitUntil { diagnostics.recordedCalls.count == 3 }
        await DiagnosticTestPump.waitUntil { self.verifyCompleted(app, TestEnvelopes.photosID) }
        await DiagnosticTestPump.settle()

        app.cancelVerify(for: entry.id)
        app.cancelHistory(for: entry.id)
        await DiagnosticTestPump.settle()

        let calls = diagnostics.recordedCalls
        XCTAssertEqual(calls.count, 3, "exactly selection history, reload history, explicit verify")
        let sources = [TestEnvelopes.photosSource, TestEnvelopes.photosSource, TestEnvelopes.photosSource]
        XCTAssertEqual(calls.map(\.arguments), [
            ["history", sources[0], "--json"],
            ["history", sources[1], "--json"],
            ["verify", sources[2], "--json"],
        ], "only the two read-only verbs, each with the source as one inert argument")
        for command in calls {
            XCTAssertFalse(command.arguments.contains { $0.lowercased().contains("baseline") },
                           "no baseline write is expressible through the app: \(command.arguments)")
        }
    }

    private func verifyCompleted(_ app: AppState, _ id: String) -> Bool {
        if case .completed(let diagnosis) = app.diagnostics[id]?.verify {
            return diagnosis.checkedAt == pinnedNow
        }
        return false
    }
}
