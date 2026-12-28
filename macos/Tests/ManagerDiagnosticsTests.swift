import AppKit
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
    /// Progress handlers registered by progress-carrying calls, in call
    /// order, so tests can stream events into a specific in-flight run.
    private var progressHandlers: [(DiagnosticCommand, (ProgressEvent) -> Void)] = []

    var recordedCalls: [DiagnosticCommand] {
        lock.lock(); defer { lock.unlock() }
        return calls
    }

    init(verify: DiagnosticResult? = nil, history: DiagnosticResult? = nil,
         plan: DiagnosticResult? = nil, analyze: DiagnosticResult? = nil,
         presets: DiagnosticResult? = nil, historyAll: DiagnosticResult? = nil) {
        if let verify { results["verify"] = verify }
        if let history { results["history"] = history }
        if let plan { results["plan"] = plan }
        if let analyze { results["analyze"] = analyze }
        if let presets { results["presets"] = presets }
        if let historyAll { results["historyAll"] = historyAll }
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

    /// Progress-carrying variant: records the handler, then behaves
    /// exactly like `run(_:)` so hold/release control still applies.
    func run(_ command: DiagnosticCommand,
             onProgress: @escaping (ProgressEvent) -> Void) async -> DiagnosticResult {
        lock.withLock { progressHandlers.append((command, onProgress)) }
        return await run(command)
    }

    /// Invokes the progress handler of the `index`-th progress-carrying
    /// call, letting a test stream events into one specific in-flight run.
    func emitProgress(at index: Int, _ event: ProgressEvent) {
        let handler = lock.withLock { progressHandlers[index].1 }
        handler(event)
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
        case .repairPlan: return "plan"
        case .analyze: return "analyze"
        case .historyAll: return "historyAll"
        case .presetsWithSizes: return "presets"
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

    // MARK: Repair plan envelopes (`repair --plan --json`)

    /// The full action set of a relinkable entry: the recreate-link offer
    /// with the exact source and proposed target, the restore-source
    /// copy-back with its byte count, reveal, and the always-unavailable
    /// forget-entry.
    static let recreateLinkAvailable: String =
        """
        [{"action":"recreate-link","available":true,"paths":["\(photosSource)","/Volumes/extmover-fixture/extmover/Photos"],"note":"relinks the source to the verified live copy"},
         {"action":"restore-source","available":true,"paths":["/Volumes/extmover-fixture/extmover/Photos","\(photosSource)"],"bytes":4096},
         {"action":"reveal","available":true,"paths":["\(photosSource)","/Volumes/extmover-fixture/extmover/Photos"]},
         {"action":"forget-entry","available":false,"reason":"unavailable in this build: extmover has no forget verb","paths":["\(photosSource)"]}]
        """

    /// A relink that cannot be offered: the plan names why instead, and
    /// only reveal and forget-entry remain.
    static let recreateLinkUnavailable: String =
        """
        [{"action":"recreate-link","available":false,"reason":"the recorded external copy is unreachable and the recorded disk is offline"},
         {"action":"reveal","available":true,"paths":["\(photosSource)","/Volumes/Gone-Disk/extmover/Photos"]},
         {"action":"forget-entry","available":false,"reason":"unavailable in this build: extmover has no forget verb","paths":["\(photosSource)"]}]
        """

    /// One plan entry inside a v1 `repair` envelope, bound to the status
    /// fixture's photos identity by default.
    static func repairPlanJSON(state: String,
                               status: String,
                               dryRun: Bool = true,
                               entryID: String = photosID,
                               source: String = photosSource,
                               actions: String = recreateLinkAvailable,
                               linkTarget: String? = nil,
                               residue: String = "",
                               lastEvent: Bool = false,
                               warnings: [String] = []) -> String {
        let linkPart = linkTarget.map { ",\"link_target\":\"\($0)\"" } ?? ""
        let residuePart = residue.isEmpty ? "" : ",\"residue\":\(residue)"
        let eventPart = lastEvent
            ? ",\"last_event\":{\"event\":\"move\",\"at\":\"2026-09-30T21:07:57.978592+02:00\",\"external_path\":\"/Volumes/extmover-fixture/extmover/Photos\"}"
            : ""
        let warningPart = warnings.isEmpty
            ? ""
            : ",\"warnings\":[" + warnings.map { "\"\($0)\"" }.joined(separator: ",") + "]"
        return """
        {"v":1,"cmd":"repair","generated_at":"2026-09-30T19:09:10Z","dry_run":\(dryRun),
         "entries":[{"id":"\(entryID)","state":"\(state)","status":"\(status)","source":"\(source)",
         "external_path":"/Volumes/extmover-fixture/extmover/Photos"\(linkPart),
         "disk_uuid":"1E4398AA-2412-4BA7-9F64-65B8799B7F98","disk_name":"extmover-fixture","disk_mounted":true,
         "actions":\(actions)\(residuePart)\(eventPart)\(warningPart)}]}
        """
    }

    /// The richest plan payload: every optional member present.
    static var repairPlanFull: String {
        repairPlanJSON(state: "link-broken", status: "broken_symlink",
                       linkTarget: "/Volumes/Gone-Disk/extmover/Photos",
                       residue: "[{\"kind\":\"repair-tmp\",\"path\":\"\(photosSource).repair-tmp\",\"bytes\":18,\"note\":\"left by an interrupted repair; the next repair removes it before relinking\"}]",
                       lastEvent: true,
                       warnings: ["Disk slept during the last move; the copy could not be re-checked."])
    }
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

    private func photosEntry(in app: AppState) -> StatusEntry {
        app.status!.entries.first { $0.id == TestEnvelopes.photosID }!
    }

    private func offlineEntry(in app: AppState) -> StatusEntry {
        app.status!.entries.first { $0.id == TestEnvelopes.archiveID }!
    }

    // MARK: Truthful labels over the golden fixtures

    func testGoldenFixtureOutcomesRenderTruthfulFacts() async throws {
        let match = try Contract.decodeVerify(Fixtures.data("verify-match"))
        let matchFacts = await VerifyFacts(entry: photosEntry(in: appWith(diagnostics: FakeDiagnosticRunner())),
                                     diagnosis: VerifyDiagnosis(entryID: TestEnvelopes.photosID,
                                                                source: TestEnvelopes.photosSource,
                                                                report: match, checkedAt: pinnedNow))
        XCTAssertEqual(matchFacts.headline, "Matches stored manifest")
        XCTAssertEqual(matchFacts.tint, DesignSystem.success)
        // Before the Q03 hierarchy split this asserted `lines.contains(…)`
        // over the mixed detail+metadata array; the match count is now the
        // exact primary detail, the manifest timestamp secondary metadata.
        XCTAssertEqual(matchFacts.primaryLines, ["3 files matched."])
        XCTAssertEqual(matchFacts.secondaryLines.count, 1)
        XCTAssertTrue(matchFacts.secondaryLines[0].hasPrefix("Compared against the manifest written "))
        XCTAssertNil(matchFacts.guidance)

        let drift = try Contract.decodeVerify(Fixtures.data("verify-differences"))
        let driftFacts = await VerifyFacts(entry: photosEntry(in: appWith(diagnostics: FakeDiagnosticRunner())),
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
        let unverifiableFacts = await VerifyFacts(entry: photosEntry(in: appWith(diagnostics: FakeDiagnosticRunner())),
                                            diagnosis: VerifyDiagnosis(entryID: TestEnvelopes.photosID,
                                                                       source: TestEnvelopes.photosSource,
                                                                       report: unverifiable, checkedAt: pinnedNow))
        XCTAssertEqual(unverifiableFacts.headline, "Unverifiable")
        XCTAssertEqual(unverifiableFacts.guidance, unverifiable.error,
                       "the guidance is the CLI's error verbatim")
        XCTAssertTrue(unverifiableFacts.guidance?.contains("extmover verify <source> --baseline") ?? false,
                      "the only baseline guidance is the CLI command, not an in-app control")
    }

    func testRunnerFailuresRenderExplicitHeadlines() async {
        let app = await appWith(diagnostics: FakeDiagnosticRunner())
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

    func testOfflineEntryContextComesFromSnapshotOnly() async {
        let app = await appWith(diagnostics: FakeDiagnosticRunner())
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
        let app = await appWith(diagnostics: diagnostics)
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

    // MARK: Repair plan presentation (read-only preview)

    private func planFacts(_ json: String,
                           entryID: String = TestEnvelopes.photosID) async throws -> RepairPlanFacts {
        let report = try Contract.decodeRepairPlan(Data(json.utf8))
        let app = await appWith(diagnostics: FakeDiagnosticRunner())
        let entry = app.status!.entries.first { $0.id == entryID }!
        return RepairPlanFacts(entry: entry,
                               diagnosis: RepairPlanDiagnosis(entryID: entryID,
                                                              source: entry.source,
                                                              entry: report.entries[0],
                                                              checkedAt: pinnedNow))
    }

    /// Every repair-center state renders its own honest headline; the
    /// CLI-guidance text exists only where the decoded plan actually offers
    /// recreate-link in a state this app understands, and an unknown state
    /// from a newer CLI is named verbatim instead of translated.
    func testRepairPlanFactsRenderEveryStateTruthfully() async throws {
        // A healthy entry is offered no recreate-link at all (the CLI lists
        // only restore-source when restore-safe, reveal and forget-entry).
        let healthyActions: String =
            """
            [{"action":"restore-source","available":true,"paths":["/Volumes/extmover-fixture/extmover/Photos","\(TestEnvelopes.photosSource)"],"bytes":4096},
             {"action":"reveal","available":true,"paths":["\(TestEnvelopes.photosSource)","/Volumes/extmover-fixture/extmover/Photos"]},
             {"action":"forget-entry","available":false,"reason":"unavailable in this build: extmover has no forget verb","paths":["\(TestEnvelopes.photosSource)"]}]
            """
        let healthy = await try planFacts(TestEnvelopes.repairPlanJSON(
            state: "healthy", status: "ok", actions: healthyActions))
        XCTAssertEqual(healthy.headline, "Healthy")
        XCTAssertEqual(healthy.tint, DesignSystem.success)
        XCTAssertNil(healthy.guidance, "a healthy entry is never offered a repair")
        XCTAssertFalse(healthy.primaryLines.contains { $0.contains("recreate-link") })

        let offline = await try planFacts(TestEnvelopes.repairPlanJSON(
            state: "offline", status: "offline", actions: TestEnvelopes.recreateLinkUnavailable),
            entryID: TestEnvelopes.archiveID)
        XCTAssertEqual(offline.headline, "Offline")
        XCTAssertNil(offline.guidance)
        XCTAssertTrue(offline.secondaryLines.contains { $0.contains("not mounted") },
                      "the snapshot's offline-disk context still rides along")

        let relink = await try planFacts(TestEnvelopes.repairPlanJSON(
            state: "link-broken", status: "broken_symlink"))
        XCTAssertEqual(relink.headline, "Link broken")
        XCTAssertEqual(relink.tint, DesignSystem.warning)
        XCTAssertTrue(relink.primaryLines.contains {
            $0.contains("recreate-link · \(TestEnvelopes.photosSource) -> /Volumes/extmover-fixture/extmover/Photos")
        }, "the proposed source and destination render exactly: \(relink.primaryLines)")
        XCTAssertTrue(relink.primaryLines.contains {
            $0.contains("restore-source · /Volumes/extmover-fixture/extmover/Photos -> \(TestEnvelopes.photosSource) (4096 bytes to copy back)")
        })
        XCTAssertEqual(relink.guidance, "extmover repair \(TestEnvelopes.photosSource)",
                       "the apply path stays CLI-only: shown as text, never a control")

        let missing = await try planFacts(TestEnvelopes.repairPlanJSON(
            state: "destination-missing", status: "broken_external",
            actions: TestEnvelopes.recreateLinkUnavailable))
        XCTAssertEqual(missing.headline, "Destination missing")
        XCTAssertTrue(missing.primaryLines.contains { $0.contains("recreate-link unavailable:") })
        XCTAssertNil(missing.guidance, "an unavailable relink never earns CLI guidance")

        let ambiguous = await try planFacts(TestEnvelopes.repairPlanJSON(
            state: "ambiguous", status: "broken_both", actions: TestEnvelopes.recreateLinkUnavailable))
        XCTAssertEqual(ambiguous.headline, "Ambiguous")
        XCTAssertNil(ambiguous.guidance)
        XCTAssertNil(ambiguous.primaryLines.first { $0.hasPrefix("recreate-link · ") },
                     "an ambiguous state proposes nothing automatically")

        let unknown = await try planFacts(TestEnvelopes.repairPlanJSON(state: "newer-source", status: "ok"))
        XCTAssertTrue(unknown.headline.contains("newer-source"),
                      "an unrecognized state from a newer CLI is named verbatim")
        XCTAssertNil(unknown.guidance, "an unknown state never translates into a repair recommendation")
        XCTAssertTrue(unknown.primaryLines.contains { $0.contains("recreate-link · ") },
                      "the raw offered actions still render verbatim")
    }

    /// The plan command's argv is the whitelisted read-only form, and a
    /// flag-shaped source is refused before any spawn: a hostile source
    /// spelled `--baseline` (the CLI extracts flags from any argument
    /// position) can never turn the preview into a manifest write.
    func testRepairPlanCommandIsWhitelistedAndRefusesFlagShapedSource() {
        XCTAssertEqual(DiagnosticCommand.repairPlan(source: "/tmp/owned/src").arguments,
                       ["repair", "--plan", "/tmp/owned/src", "--json"])
        for hostile in ["--baseline", "-plan", "--json", "-h"] {
            let command = DiagnosticCommand.repairPlan(source: hostile)
            XCTAssertEqual(command.refusedSource, hostile,
                           "a flag-shaped source is refused before any spawn")
        }
        XCTAssertNil(DiagnosticCommand.repairPlan(source: "/tmp/owned/src").refusedSource)
    }

    /// Residue, the last journal event and warnings render with the CLI's
    /// exact paths, sizes and texts.
    func testRepairPlanFactsRenderResidueHistoryAndWarnings() async throws {
        let facts = await try planFacts(TestEnvelopes.repairPlanFull)
        XCTAssertTrue(facts.primaryLines.contains {
            $0.contains("residue repair-tmp · \(TestEnvelopes.photosSource).repair-tmp (18 bytes)")
        }, "\(facts.primaryLines)")
        XCTAssertTrue(facts.primaryLines.contains { $0.contains("interrupted repair") },
                      "the CLI's residue note travels verbatim")
        XCTAssertTrue(facts.secondaryLines.contains { $0.contains("Last journal event: move") })
        XCTAssertTrue(facts.secondaryLines.contains { $0.contains("Disk slept during the last move") })
    }

    /// Refusals and runner failures are explicit non-answers; none of them
    /// can be mistaken for a plan.
    func testRepairPlanRefusedAndFailureFactsAreExplicit() async {
        let app = await appWith(diagnostics: FakeDiagnosticRunner())
        let entry = photosEntry(in: app)
        let refused = RepairPlanFacts(entry: entry, refused: "the plan names a different entry",
                                      checkedAt: pinnedNow)
        XCTAssertEqual(refused.headline, "Not this entry's plan")
        XCTAssertEqual(refused.primaryLines, ["the plan names a different entry"])

        for (failure, headline, detail) in [
            (DiagnosticFailure.unavailable(.timedOut), "Repair plan timed out", "deadline"),
            (DiagnosticFailure.unavailable(.outputOverflow(limitBytes: 4096)),
             "Repair plan output too large", "4096-byte"),
            (DiagnosticFailure.noEnvelope(exitCode: 0, stderr: ""), "Unreadable answer",
             "not a readable v1 envelope"),
            (DiagnosticFailure.noEnvelope(exitCode: 1, stderr: "error: no registry entry for /x"),
             "Repair plan failed (exit 1)", "no registry entry"),
        ] {
            let facts = RepairPlanFacts(entry: entry, failure: failure, checkedAt: pinnedNow)
            XCTAssertEqual(facts.headline, headline)
            XCTAssertTrue(facts.primaryLines.contains { $0.contains(detail) },
                          "\(headline): \(facts.primaryLines)")
            XCTAssertNil(facts.guidance)
        }
    }

    /// A plan with many residue items stays bounded: past the cap the rest
    /// collapses into one truthful count, exactly like verify drift.
    func testRepairPlanPrimaryDetailIsBounded() async throws {
        let residueItems = (0..<12).map { index in
            "{\"kind\":\"repair-tmp\",\"path\":\"\(TestEnvelopes.photosSource).\(index).repair-tmp\",\"bytes\":\(index)}"
        }
        let json = TestEnvelopes.repairPlanJSON(state: "link-broken", status: "broken_symlink",
                                                residue: "[\(residueItems.joined(separator: ","))]")
        let facts = await try planFacts(json)
        XCTAssertEqual(facts.primaryLines.count, VerifyFacts.lineLimit + 1)
        XCTAssertTrue(facts.primaryLines.last?.contains("more detail lines not shown") ?? false)
    }

    // MARK: Rendered surface (small window, AX, keyboard)

    /// The manager rendered off-screen into a small (minimum-width) window;
    /// the hosting view and window stay alive for re-walks.
    private func smallManagerWindow(_ app: AppState) throws -> (window: NSWindow, hosting: NSView) {
        let rootView = ManagerView(wrapsInScrollView: false)
            .environmentObject(app)
            .environment(\.colorScheme, .light)
        let hosting: NSView = NSHostingView(rootView: rootView)
        let frame = NSRect(x: 0, y: 0, width: 620, height: 1400)
        hosting.frame = frame
        let window = NSWindow(contentRect: frame,
                              styleMask: [.titled, .closable, .miniaturizable],
                              backing: .buffered, defer: false)
        window.isReleasedWhenClosed = false
        window.contentView = hosting
        NSApp.activate(ignoringOtherApps: true)
        window.makeKeyAndOrderFront(nil)
        hosting.layoutSubtreeIfNeeded()
        return (window: window, hosting: hosting)
    }

    /// The manager's accessibility elements in depth-first order, after the
    /// run loop let the tree materialize.
    private func smallManagerElements(_ hosting: NSView) throws
        -> [(label: String, node: AnyObject)] {
        var roots: [Any] = []
        for _ in 0..<40 {
            RunLoop.main.run(until: Date().addingTimeInterval(0.02))
            roots = hosting.accessibilityChildren() ?? []
            if !roots.isEmpty { break }
        }
        if roots.isEmpty {
            XCTFail("the rendered manager never exposed an accessibility tree")
            return []
        }
        func attr(_ node: AnyObject, _ name: String) -> Any? {
            guard node.responds(to: NSSelectorFromString(name)) else { return nil }
            return node.perform(NSSelectorFromString(name))?.takeUnretainedValue()
        }
        var elements: [(label: String, node: AnyObject)] = []
        func walk(_ node: AnyObject) {
            let children = (attr(node, "accessibilityChildren") as? [Any]) ?? []
            for child in children { walk(child as AnyObject) }
            if let label = attr(node, "accessibilityLabel") as? String, !label.isEmpty {
                elements.append((label, node))
            }
        }
        for child in roots { walk(child as AnyObject) }
        return elements
    }

    /// Pumps until the condition holds or the deadline passes. DELIBERATE
    /// UPDATE: yields to the main actor instead of spinning RunLoop.main —
    /// these test methods are async now, so the test method itself occupies
    /// the main actor and a RunLoop spin would starve the fake answers the
    /// condition waits for (they land on the main actor).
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

    /// The selected entry's earned plan renders inside the small manager
    /// window: verdict, exact proposed source/destination, and the CLI-only
    /// guidance as text — with no apply/mutation control anywhere in the
    /// tree. The preview button is keyboard-reachable through accessibility,
    /// and pressing it runs exactly the whitelisted
    /// `repair --plan <source> --json` argv.
    func testSelectedPlanRendersInSmallWindowWithKeyboardAndNoApplyControls() async throws {
        let diagnostics = FakeDiagnosticRunner(
            history: .captured(.json(TestEnvelopes.emptyHistory)),
            plan: .captured(.json(TestEnvelopes.repairPlanJSON(
                state: "link-broken", status: "broken_symlink"))))
        let app = await appWith(diagnostics: diagnostics)
        let entry = photosEntry(in: app)
        app.selectEntry(entry)
        app.runRepairPlan(for: entry)
        // The history read and the plan preview are independent async
        // tasks; wait for BOTH so the call log is complete before any
        // assertion about it below.
        await expectPump( {
            if case .completed = app.diagnostics[entry.id]?.plan,
               case .loaded = app.diagnostics[entry.id]?.history { return true }
            return false
        }, "the canned plan and history never landed")

        let (window, hosting) = try smallManagerWindow(app)
        defer { window.orderOut(nil) }
        var elements = try smallManagerElements(hosting)
        XCTAssertTrue(elements.contains { $0.label.contains("Repair plan") }, "\(elements.map(\.label))")
        XCTAssertTrue(elements.contains { $0.label.contains("Link broken") },
                      "the decoded verdict renders: \(elements.map(\.label))")
        XCTAssertTrue(elements.contains { label, _ in
            label.contains(TestEnvelopes.photosSource)
                && label.contains("/Volumes/extmover-fixture/extmover/Photos")
        }, "the proposed source and destination render: \(elements.map(\.label))")
        XCTAssertTrue(elements.contains { $0.label.contains("CLI guidance: extmover repair") })
        for (label, _) in elements {
            let lower = label.lowercased()
            XCTAssertFalse(lower.contains("apply"), "no apply control may exist: \(label)")
            XCTAssertFalse(lower.contains("repair now"), "no mutation button may exist: \(label)")
            XCTAssertFalse(lower.contains("restore now"), "no mutation button may exist: \(label)")
        }

        let renderer = ImageRenderer(content: ManagerView(wrapsInScrollView: false)
            .environmentObject(app)
            .environment(\.colorScheme, .light)
            .frame(width: 620)
            .background(Color.white))
        renderer.scale = 2
        XCTAssertNotNil(renderer.nsImage, "the manager with a completed plan renders at 620 pt")

        // Re-collect after the ImageRenderer pass: rendering re-creates
        // the accessibility nodes, and pressing a stale node silently
        // no-ops — which made this test flaky under load.
        elements = try smallManagerElements(hosting)
        let press = NSSelectorFromString("accessibilityPerformPress")
        let preview = try XCTUnwrap(
            elements.first { $0.label.contains("Preview repair plan") },
            "the preview button is missing from: \(elements.map(\.label))")
        XCTAssertTrue(preview.node.responds(to: press), "the preview must be keyboard-reachable")
        preview.node.perform(press)
        await expectPump( { diagnostics.recordedCalls.count == 3 },
                      "the AX press must run the preview: \(diagnostics.recordedCalls.map { $0.arguments })")
        // The history read and the plan preview are independent async
        // tasks, so their relative order is not a product guarantee. What
        // IS guaranteed — and asserted here — is that nothing but the
        // whitelisted read-only argv ever ran: one journal read and two
        // plan previews, no mutating command.
        let argv = diagnostics.recordedCalls.map { $0.arguments }
        XCTAssertEqual(argv.count, 3,
                       "exactly the history read and two plan previews may run: \(argv)")
        XCTAssertEqual(argv.filter { $0 == ["history", TestEnvelopes.photosSource, "--json"] }.count, 1,
                       "exactly one journal read: \(argv)")
        XCTAssertEqual(argv.filter { $0 == ["repair", "--plan", TestEnvelopes.photosSource, "--json"] }.count, 2,
                       "exactly two read-only plan previews and no mutating argv: \(argv)")

        elements = try smallManagerElements(hosting)
        XCTAssertTrue(elements.contains { $0.label.contains("Repair plan") },
                      "the section survives the re-render")
    }

    /// Empty and failure plan states render honestly in the small window.
    func testPlanIdleAndFailureStatesRenderInSmallWindow() async throws {
        let diagnostics = FakeDiagnosticRunner(
            history: .captured(.json(TestEnvelopes.emptyHistory)),
            plan: .unavailable(.timedOut))
        let app = await appWith(diagnostics: diagnostics)
        let entry = photosEntry(in: app)
        app.selectEntry(entry)
        // Wait for the history read to land before spawning the plan, so
        // the exact call-order assertion below is deterministic rather
        // than dependent on async task scheduling.
        await expectPump( { if case .loaded = app.diagnostics[entry.id]?.history { return true }; return false },
                      "the canned history never landed")

        let (window, hosting) = try smallManagerWindow(app)
        defer { window.orderOut(nil) }
        var elements = try smallManagerElements(hosting)
        XCTAssertTrue(elements.contains { $0.label.contains("No repair plan yet") },
                      "the idle state is its own state: \(elements.map(\.label))")

        app.runRepairPlan(for: entry)
        await expectPump( { if case .failed = app.diagnostics[entry.id]?.plan { return true }; return false },
                      "the timed-out run never settled")
        elements = try smallManagerElements(hosting)
        XCTAssertTrue(elements.contains { $0.label.contains("Repair plan timed out") },
                      "\(elements.map(\.label))")
        XCTAssertTrue(elements.contains {
            $0.label.contains("bounded runner stopped the CLI at its deadline")
        })
        XCTAssertEqual(diagnostics.recordedCalls.map { $0.arguments },
                       [["history", TestEnvelopes.photosSource, "--json"],
                        ["repair", "--plan", TestEnvelopes.photosSource, "--json"]])
    }
}
