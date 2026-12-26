import XCTest
@testable import Extmover

/// Q03 — delayed diagnostics cannot cross an entry-identity change. The
/// store keys every result by entry ID and re-checks the source and the
/// request generation before an answer applies; these tests pin the one
/// boundary the earlier race tests did not cover: two registry entries
/// that share a display name (same `sourceName`, different ID and source).
/// A late answer earned for one must never surface under the other, and
/// each entry's earned verdict stays bound to its own identity. Every
/// interleaving is deterministic: the fake runner holds answers until the
/// test releases them, and nothing spawns a child or touches a real
/// registry or disk.
@MainActor
final class Q03DiagnosticEntryChangeRaceTests: XCTestCase {
    private static let firstID = "01Q03RACE00000000000000000001"
    private static let firstSource = "/tmp/extmover-q03-race/home/src/Photos"
    private static let secondID = "01Q03RACE00000000000000000002"
    private static let secondSource = "/tmp/extmover-q03-race/home/Moved/Photos"

    /// Two tracked entries sharing the display name "Photos": the link was
    /// re-imported after a move, so both rows exist in one snapshot.
    private static let twinNameStatus = Data("""
    {"v":1,"cmd":"status","generated_at":"2026-10-04T01:00:00Z",
     "entries":[
      {"id":"\(firstID)","status":"ok","source":"\(firstSource)","source_kind":"symlink",
       "external_path":"/Volumes/Alpha/Photos","read_target":"/Volumes/Alpha/Photos",
       "disk_uuid":"uuid-alpha","disk_name":"Alpha","disk_mounted":true,
       "recorded_size_bytes":4096,"moved_at":"2026-09-01T12:00:00Z","imported":false,
       "checked_at":"2026-10-04T01:00:00Z","repair_safe":true,"restore_safe":true},
      {"id":"\(secondID)","status":"ok","source":"\(secondSource)","source_kind":"symlink",
       "external_path":"/Volumes/Beta/Photos","read_target":"/Volumes/Beta/Photos",
       "disk_uuid":"uuid-beta","disk_name":"Beta","disk_mounted":true,
       "recorded_size_bytes":4096,"moved_at":"2026-09-02T12:00:00Z","imported":false,
       "checked_at":"2026-10-04T01:00:00Z","repair_safe":true,"restore_safe":true}],
     "summary":{"total":2,"ok":2,"offline":0,"broken_symlink":0,"broken_external":0,"broken_both":0}}
    """.utf8)

    private func twinApp(_ diagnostics: FakeDiagnosticRunner) async -> AppState {
        let cli = FakeCLIRunner(responses: [
            "version": .success(Fixtures.data("version_v1")),
            "status": .success(Self.twinNameStatus),
            "disks": .success(Fixtures.data("disks_v1")),
        ])
        let app = AppState(runner: cli,
                           now: { Date(timeIntervalSince1970: 10_000) },
                           diagnosticRunner: diagnostics)
        await app.startIfNeeded()
        return app
    }

    private func entry(_ id: String, in app: AppState) -> StatusEntry {
        app.status!.entries.first { $0.id == id }!
    }

    /// A verify run superseded by selecting the same-named sibling must
    /// never land: not in the abandoned entry's slot (the switch cancelled
    /// and reverted it), and not in the sibling's slot (which keys by its
    /// own ID and was never asked).
    func testLateVerifyAnswerCannotCrossSameNamedSelectionSwitch() async {
        let diagnostics = FakeDiagnosticRunner()
        diagnostics.hold("verify")
        let app = await twinApp(diagnostics)
        let first = entry(Self.firstID, in: app)
        let second = entry(Self.secondID, in: app)
        XCTAssertEqual(first.sourceName, second.sourceName,
                       "the fixture pins the shared display name this hunt is about")

        app.selectEntry(first)
        await DiagnosticTestPump.waitUntil { diagnostics.recordedCalls.count == 1 }
        app.runVerify(for: first)
        await DiagnosticTestPump.waitUntil { diagnostics.recordedCalls.count == 2 }

        app.selectEntry(second)
        XCTAssertEqual(app.diagnostics[Self.firstID]?.verify, .idle,
                       "the switch reverts the abandoned check")
        await DiagnosticTestPump.waitUntil { diagnostics.recordedCalls.count == 3 }

        XCTAssertTrue(diagnostics.releaseFirst("verify", with: .captured(.json(
            TestEnvelopes.verifyJSON(ok: true, verifiable: true, filesMatched: 111,
                                     source: Self.firstSource)))),
                      "the first entry's verify was held")
        await DiagnosticTestPump.settle()

        XCTAssertEqual(app.diagnostics[Self.firstID]?.verify, .idle,
                       "the switched-away entry's late answer must not land")
        XCTAssertEqual(app.diagnostics[Self.secondID]?.verify, .idle,
                       "the same-named sibling must not inherit the late answer")
        // Binding, not global order (see the earned-verdicts test): the one
        // verify named the first entry's source, and the sibling's own
        // history read names the sibling's source.
        XCTAssertEqual(diagnostics.recordedCalls.filter { $0.arguments.first == "verify" }.map(\.arguments),
                       [["verify", Self.firstSource, "--json"]])
        XCTAssertEqual(diagnostics.recordedCalls.last(where: { $0.arguments.first == "history" })?.arguments,
                       ["history", Self.secondSource, "--json"],
                       "the sibling's own history read names its own source")
    }

    /// The same boundary for the delayed journal read: the first entry's
    /// held history arrives after the switch and stays homeless, while the
    /// sibling's own read lands bound to the sibling's identity.
    func testLateHistoryAnswerCannotCrossSameNamedSelectionSwitch() async {
        let diagnostics = FakeDiagnosticRunner()
        diagnostics.hold("history")
        let app = await twinApp(diagnostics)
        let first = entry(Self.firstID, in: app)
        let second = entry(Self.secondID, in: app)

        app.selectEntry(first)
        await DiagnosticTestPump.waitUntil { diagnostics.recordedCalls.count == 1 }

        app.selectEntry(second)
        XCTAssertEqual(app.diagnostics[Self.firstID]?.history, .idle,
                       "the switch reverts the abandoned journal read")
        await DiagnosticTestPump.waitUntil { diagnostics.recordedCalls.count == 2 }

        XCTAssertTrue(diagnostics.releaseFirst("history", with: .captured(.json(
            TestEnvelopes.historyJSON(records: [("2026-09-30T21:07:57.978592+02:00", "old-first")])))),
                      "the first entry's history read was held")
        await DiagnosticTestPump.settle()
        if case .loaded = app.diagnostics[Self.firstID]?.history {
            return XCTFail("the switched-away entry's late journal must not land")
        }
        if case .loaded = app.diagnostics[Self.secondID]?.history {
            return XCTFail("the same-named sibling must not inherit the late journal")
        }

        XCTAssertTrue(diagnostics.releaseFirst("history", with: .captured(.json(
            TestEnvelopes.historyJSON(records: [("2026-09-30T21:08:24.356785+02:00", "second-move")])))),
                      "the sibling's own history read was held")
        let landed = await DiagnosticTestPump.waitUntil {
            if case .loaded(let diagnosis) = app.diagnostics[Self.secondID]?.history {
                return diagnosis.records.map(\.event) == ["second-move"]
            }
            return false
        }
        XCTAssertTrue(landed, "the sibling's own journal answer is the one that shows")
        guard case .loaded(let bound) = app.diagnostics[Self.secondID]?.history else {
            return XCTFail("expected the sibling's loaded history")
        }
        XCTAssertEqual(bound.entryID, Self.secondID)
        XCTAssertEqual(bound.source, Self.secondSource)
    }

    /// Earned verdicts are keyed by entry ID forever: completing a verify on
    /// one "Photos" leaves the same-named sibling untouched ("Not verified
    /// yet" in the presentation facts), and the sibling's own verify binds
    /// to the sibling's source and identity.
    func testEarnedVerdictsStayBoundToTheirOwnSameNamedEntry() async {
        let diagnostics = FakeDiagnosticRunner(
            verify: .captured(.json(TestEnvelopes.verifyJSON(ok: true, verifiable: true,
                                                             filesMatched: 7,
                                                             source: Self.firstSource))),
            history: .captured(.json(TestEnvelopes.emptyHistory)))
        let app = await twinApp(diagnostics)
        let first = entry(Self.firstID, in: app)
        let second = entry(Self.secondID, in: app)

        app.selectEntry(first)
        await DiagnosticTestPump.waitUntil { diagnostics.recordedCalls.count == 1 }
        app.runVerify(for: first)
        let firstLanded = await DiagnosticTestPump.waitUntil {
            if case .completed(let diagnosis) = app.diagnostics[Self.firstID]?.verify {
                return diagnosis.report.filesMatched == 7
            }
            return false
        }
        XCTAssertTrue(firstLanded, "the first entry's own verdict completes")

        let firstSlotBefore = app.diagnostics[Self.firstID]
        app.selectEntry(second)
        // The earned phases survive the switch untouched; the request IDs
        // legitimately renew on every invalidation, so phases are the
        // compared surface, not the whole slot.
        XCTAssertEqual(app.diagnostics[Self.firstID]?.verify, firstSlotBefore?.verify,
                       "the earned verdict survives the switch unchanged in its own slot")
        XCTAssertEqual(app.diagnostics[Self.firstID]?.history, firstSlotBefore?.history,
                       "the earned journal survives the switch unchanged in its own slot")
        guard case .completed(let kept) = app.diagnostics[Self.firstID]?.verify else {
            return XCTFail("the earned verdict stays bound to the first entry")
        }
        XCTAssertEqual(kept.entryID, Self.firstID)
        XCTAssertEqual(kept.source, Self.firstSource)
        XCTAssertEqual(kept.report.filesMatched, 7)
        XCTAssertEqual(app.diagnostics[Self.secondID]?.verify, .idle,
                       "the sibling starts from its own idle slot")

        // The sibling's card reads its own slot, so it renders the idle
        // state — never the first entry's verdict.
        XCTAssertEqual(VerifyFacts(entry: second).headline, "Not verified yet")

        diagnostics.hold("verify")
        app.runVerify(for: second)
        await DiagnosticTestPump.waitUntil { diagnostics.recordedCalls.count == 4 }
        XCTAssertTrue(diagnostics.releaseFirst("verify", with: .captured(.json(
            TestEnvelopes.verifyJSON(ok: false, verifiable: true, filesMatched: 9,
                                     source: Self.secondSource), exitStatus: 1))),
                      "the sibling's verify was held")
        let secondLanded = await DiagnosticTestPump.waitUntil {
            if case .completed(let diagnosis) = app.diagnostics[Self.secondID]?.verify {
                return diagnosis.report.filesMatched == 9
            }
            return false
        }
        XCTAssertTrue(secondLanded, "the sibling's own verdict completes")
        guard case .completed(let own) = app.diagnostics[Self.secondID]?.verify else {
            return XCTFail("expected the sibling's completed verdict")
        }
        XCTAssertEqual(own.entryID, Self.secondID)
        XCTAssertEqual(own.source, Self.secondSource)
        // Binding, not global order: the two kinds' task bodies append their
        // argv when the scheduler reaches them, so each kind's call is
        // asserted within its own kind. Exactly one verify was asked, and
        // both of the sibling's reads name the sibling's source.
        XCTAssertEqual(diagnostics.recordedCalls.filter { $0.arguments.first == "verify" }.map(\.arguments),
                       [["verify", Self.firstSource, "--json"],
                        ["verify", Self.secondSource, "--json"]],
                       "each entry's verify names its own source")
        XCTAssertEqual(diagnostics.recordedCalls.last(where: { $0.arguments.first == "history" })?.arguments,
                       ["history", Self.secondSource, "--json"])
        guard case .completed(let untouched) = app.diagnostics[Self.firstID]?.verify else {
            return XCTFail("the first entry's verdict must remain")
        }
        XCTAssertEqual(untouched.report.filesMatched, 7,
                       "the sibling's answer never rewrites the first entry")
    }
}
