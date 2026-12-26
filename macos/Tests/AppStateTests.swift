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

    func testSuccessfulHandshakePopulatesReadyState() async {
        let runner = fakeRunner()
        let app = await AppState.started(runner: runner)
        XCTAssertEqual(app.phase, .ready)
        XCTAssertEqual(app.cliVersion?.cliVersion, "e69dd57-dirty-app06")
        XCTAssertEqual(app.status?.summary.total, 5)
        XCTAssertEqual(app.disks?.disks.first?.name, "extmover-fixture")
        XCTAssertNotNil(app.lastChecked)
        XCTAssertEqual(app.refreshCount, 1)
        // version, status, disks — exactly one spawn per command.
        XCTAssertEqual(runner.calls.map { $0.first }, ["version", "status", "disks", "presets"])
    }

    func testContractMismatchDisablesOperationSurfaces() async {
        let runner = fakeRunner(version: .failure(ContractError.versionMismatch(expected: 1, received: 2)))
        // The real runner returns bytes; simulate a CLI answering v2.
        let runner2 = fakeRunner(version: .success(Fixtures.data("version_v2_mismatch")))
        _ = runner
        let app = await AppState.started(runner: runner2)
        XCTAssertEqual(app.phase, .contractMismatch(expected: 1, received: 2))
        XCTAssertNil(app.status, "fail closed: no status surface on mismatch")
        XCTAssertNil(app.disks, "fail closed: no disk surface on mismatch")
        XCTAssertFalse(app.needsAttention)

        // Refresh requests are ignored while the gate is closed.
        await app.refresh()
        app.requestRefresh()
        XCTAssertEqual(app.phase, .contractMismatch(expected: 1, received: 2))
        XCTAssertNil(app.status)
    }

    func testCLIFailureSurfacesGate() async {
        let runner = fakeRunner(status: .failure(ContractError.cliFailed(exitCode: 1, stderr: "registry unreadable")))
        let app = await AppState.started(runner: runner)
        // The handshake itself passed, but its first refresh failed, so the
        // gate is closed with the CLI's error surfaced verbatim.
        guard case let .failed(message) = app.phase else {
            return XCTFail("expected failed phase, got \(app.phase)")
        }
        XCTAssertTrue(message.contains("registry unreadable"))
        XCTAssertNil(app.status, "no fabricated snapshot when no refresh ever succeeded")

        // While the gate is closed, data commands are refused outright.
        await app.refresh()
        app.requestRefresh()
        XCTAssertEqual(runner.calls.count, 2, "version+status only; gated refresh never spawns")

        // Recovery: retrying the handshake with a healthy CLI reopens.
        runner.responses["status"] = .success(Fixtures.data("status_five_states"))
        await app.retryHandshake()
        XCTAssertEqual(app.phase, .ready)
        XCTAssertEqual(app.status?.summary.total, 5)
    }

    func testDebouncedRequestsCollapseIntoOneRefresh() async throws {
        let runner = fakeRunner()
        let app = AppState(runner: runner, debounceInterval: 0.3)
        await app.startIfNeeded()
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

    func testRetryHandshakeRecoversFromMismatch() async {
        let runner = fakeRunner(version: .success(Fixtures.data("version_v2_mismatch")))
        let app = await AppState.started(runner: runner)
        XCTAssertEqual(app.phase, .contractMismatch(expected: 1, received: 2))

        runner.responses["version"] = .success(Fixtures.data("version_v1"))
        await app.retryHandshake()
        XCTAssertEqual(app.phase, .ready)
        XCTAssertEqual(app.status?.summary.total, 5)
    }

    func testMenuBarSymbolsAndLabels() async {
        let app = await AppState.started(runner: fakeRunner())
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
        await quiet.startIfNeeded()
        XCTAssertEqual(quiet.menuBarSymbol, "externaldrive")
        XCTAssertEqual(quiet.menuBarAccessibilityLabel, "Extmover, all 1 link healthy")
    }

    // MARK: - Entry diagnostics: state machine over held answers

    private static let pinnedNow = Date(timeIntervalSince1970: 10_000)

    /// Status snapshot naming only one entry (id/source from the five-state
    /// fixture), for removal reconciliation tests.
    private static func singleEntryStatus(id: String, source: String, status: String) -> Data {
        Data("""
        {"v":1,"cmd":"status","generated_at":"2026-09-15T21:12:11Z",
         "entries":[{"id":"\(id)","status":"\(status)","source":"\(source)","source_kind":"symlink",
                     "external_path":"/Volumes/extmover-fixture/extmover/Photos","read_target":"/Volumes/extmover-fixture/extmover/Photos",
                     "disk_uuid":"1E4398AA-2412-4BA7-9F64-65B8799B7F98","disk_name":"extmover-fixture","disk_mounted":true,
                     "recorded_size_bytes":4096,"moved_at":"2026-09-01T12:00:00Z","imported":false,
                     "checked_at":"2026-09-15T21:12:11Z","repair_safe":true,"restore_safe":true}],
         "summary":{"total":1,"ok":1,"offline":0,"broken_symlink":0,"broken_external":0,"broken_both":0}}
        """.utf8)
    }

    private func diagnosticsApp(status: Data = Fixtures.data("status_five_states"),
                                diagnostics: FakeDiagnosticRunner) async -> (app: AppState, cli: FakeCLIRunner) {
        let cli = fakeRunner(status: .success(status))
        let app = AppState(
            runner: cli,
            now: { Self.pinnedNow },
            diagnosticRunner: diagnostics)
        await app.startIfNeeded()
        return (app, cli)
    }

    private func photosEntry(in app: AppState) -> StatusEntry {
        app.status!.entries.first { $0.id == TestEnvelopes.photosID }!
    }

    private func waitUntilHistoryLoaded(_ app: AppState, _ id: String) async {
        let loaded = await DiagnosticTestPump.waitUntil {
            if case .loaded = app.diagnostics[id]?.history { return true }
            return false
        }
        XCTAssertTrue(loaded, "the selection's history never landed")
    }

    /// Selection loads the journal read exactly once and never spawns a
    /// verify: verification has exactly one entry point, the explicit one.
    func testSelectingEntryLoadsHistoryOnceAndNeverVerifies() async {
        let diagnostics = FakeDiagnosticRunner(
            history: .captured(.json(TestEnvelopes.historyJSON(records: [
                ("2026-09-30T21:07:57.978592+02:00", "move"),
                ("2026-09-30T21:08:24.356785+02:00", "undo"),
            ]))))
        let (app, _) = await diagnosticsApp(diagnostics: diagnostics)
        let entry = photosEntry(in: app)

        app.selectEntry(entry)
        await waitUntilHistoryLoaded(app, TestEnvelopes.photosID)
        await DiagnosticTestPump.settle()

        guard case .loaded(let history) = app.diagnostics[TestEnvelopes.photosID]?.history else {
            return XCTFail("expected loaded history")
        }
        XCTAssertEqual(history.records.map(\.event), ["move", "undo"], "journal order, never re-sorted")
        XCTAssertEqual(history.checkedAt, Self.pinnedNow)
        XCTAssertEqual(app.selectedEntryID, TestEnvelopes.photosID)
        XCTAssertEqual(app.diagnostics[TestEnvelopes.photosID]?.verify, .idle,
                       "selection never verifies")
        XCTAssertEqual(diagnostics.recordedCalls.map { $0.arguments },
                       [["history", TestEnvelopes.photosSource, "--json"]])
    }

    /// The explicit Verify action binds its answer to entry ID, source and
    /// the checked time, and its argv is the exact read-only allowlist.
    func testExplicitVerifyBindsIdentityAndCarriesCheckedTime() async {
        let diagnostics = FakeDiagnosticRunner(
            verify: .captured(.json(TestEnvelopes.verifyJSON(ok: true, verifiable: true, filesMatched: 3))))
        let (app, _) = await diagnosticsApp(diagnostics: diagnostics)
        let entry = photosEntry(in: app)
        app.selectEntry(entry)
        await waitUntilHistoryLoaded(app, TestEnvelopes.photosID)

        app.runVerify(for: entry)
        let landed = await DiagnosticTestPump.waitUntil {
            if case .completed = app.diagnostics[TestEnvelopes.photosID]?.verify { return true }
            return false
        }
        XCTAssertTrue(landed, "the verify answer never landed")
        guard case .completed(let diagnosis) = app.diagnostics[TestEnvelopes.photosID]?.verify else {
            return XCTFail("expected completed verify")
        }
        XCTAssertEqual(diagnosis.entryID, TestEnvelopes.photosID)
        XCTAssertEqual(diagnosis.source, TestEnvelopes.photosSource)
        XCTAssertEqual(diagnosis.checkedAt, Self.pinnedNow)
        XCTAssertEqual(diagnosis.report.outcome, .match)
        XCTAssertEqual(diagnostics.recordedCalls.last?.arguments,
                       ["verify", TestEnvelopes.photosSource, "--json"])
    }

    /// Drift answers arrive on exit 1 with a valid envelope; they are a
    /// completed diagnosis, never a runner failure and never a pass.
    func testVerifyDifferencesRemainVisibleWithExitOne() async {
        let diagnostics = FakeDiagnosticRunner(
            verify: .captured(.json(Fixtures.string("verify-differences"), exitStatus: 1)))
        let (app, _) = await diagnosticsApp(diagnostics: diagnostics)
        let entry = photosEntry(in: app)
        app.selectEntry(entry)
        await waitUntilHistoryLoaded(app, TestEnvelopes.photosID)

        app.runVerify(for: entry)
        let landed = await DiagnosticTestPump.waitUntil {
            if case .completed = app.diagnostics[TestEnvelopes.photosID]?.verify { return true }
            return false
        }
        XCTAssertTrue(landed)
        guard case .completed(let diagnosis) = app.diagnostics[TestEnvelopes.photosID]?.verify else {
            return XCTFail("expected completed verify")
        }
        XCTAssertEqual(diagnosis.report.outcome, .differences)
        XCTAssertEqual(diagnosis.report.changed.first?.path, "lake.txt")
    }

    /// A missing manifest is unverifiable and carries the CLI's own
    /// `--baseline` guidance verbatim; the app records no baseline write
    /// and offers none.
    func testUnverifiableSurfacesCLIGuidanceOnly() async {
        let diagnostics = FakeDiagnosticRunner(
            verify: .captured(.json(TestEnvelopes.verifyJSON(ok: false, verifiable: false,
                                                             error: TestEnvelopes.noManifestHint),
                                    exitStatus: 1)))
        let (app, _) = await diagnosticsApp(diagnostics: diagnostics)
        let entry = photosEntry(in: app)
        app.selectEntry(entry)
        await waitUntilHistoryLoaded(app, TestEnvelopes.photosID)

        app.runVerify(for: entry)
        let landed = await DiagnosticTestPump.waitUntil {
            if case .completed = app.diagnostics[TestEnvelopes.photosID]?.verify { return true }
            return false
        }
        XCTAssertTrue(landed)
        guard case .completed(let diagnosis) = app.diagnostics[TestEnvelopes.photosID]?.verify else {
            return XCTFail("expected completed verify")
        }
        XCTAssertEqual(diagnosis.report.outcome, .unverifiable)
        XCTAssertEqual(diagnosis.report.error, TestEnvelopes.noManifestHint)
        XCTAssertTrue(diagnostics.recordedCalls.allSatisfy { call in
            !call.arguments.contains { $0.lowercased().contains("baseline") }
        }, "no baseline write is ever expressible through the app")
    }

    /// A superseded run's late answer cannot land: the second Verify bumps
    /// the generation, so the first response is dropped while the second
    /// one completes.
    func testSupersededVerifyResponseCannotLand() async {
        let diagnostics = FakeDiagnosticRunner()
        diagnostics.hold("verify")
        let (app, _) = await diagnosticsApp(diagnostics: diagnostics)
        let entry = photosEntry(in: app)
        app.selectEntry(entry)
        await DiagnosticTestPump.waitUntil { diagnostics.recordedCalls.count == 1 }

        app.runVerify(for: entry)
        await DiagnosticTestPump.waitUntil { diagnostics.recordedCalls.count == 2 }
        app.runVerify(for: entry)
        await DiagnosticTestPump.waitUntil { diagnostics.recordedCalls.count == 3 }
        XCTAssertEqual(diagnostics.recordedCalls.count, 3, "two verifies, no more")

        XCTAssertTrue(diagnostics.releaseFirst("verify", with: .captured(.json(
            TestEnvelopes.verifyJSON(ok: true, verifiable: true, filesMatched: 3)))),
                      "the first generation's run was held")
        await DiagnosticTestPump.settle()
        if case .checking = app.diagnostics[TestEnvelopes.photosID]?.verify {} else {
            return XCTFail("the superseded answer must not land; state should still be checking")
        }

        XCTAssertTrue(diagnostics.releaseFirst("verify", with: .captured(.json(
            TestEnvelopes.verifyJSON(ok: false, verifiable: true, filesMatched: 1), exitStatus: 1))))
        let landed = await DiagnosticTestPump.waitUntil {
            if case .completed(let diagnosis) = app.diagnostics[TestEnvelopes.photosID]?.verify {
                return diagnosis.report.outcome == .differences
            }
            return false
        }
        XCTAssertTrue(landed, "the current generation's drift answer is the one that shows")
    }

    /// Leaving the selection cancels the in-flight run, reverts the loading
    /// phase to idle, and drops the late answer entirely.
    func testLeavingSelectionRevertsInFlightAndDropsLateResult() async {
        let diagnostics = FakeDiagnosticRunner()
        diagnostics.hold("verify")
        let (app, _) = await diagnosticsApp(diagnostics: diagnostics)
        let entry = photosEntry(in: app)
        app.selectEntry(entry)
        await DiagnosticTestPump.waitUntil { diagnostics.recordedCalls.count == 1 }
        app.runVerify(for: entry)
        await DiagnosticTestPump.waitUntil { diagnostics.recordedCalls.count == 2 }
        if case .checking = app.diagnostics[TestEnvelopes.photosID]?.verify {} else {
            return XCTFail("expected checking after explicit verify")
        }

        app.selectEntry(nil)
        XCTAssertEqual(app.selectedEntryID, nil)
        if case .idle = app.diagnostics[TestEnvelopes.photosID]?.verify {} else {
            return XCTFail("navigation cancels the in-flight check back to idle")
        }

        diagnostics.releaseAll(with: .captured(.json(TestEnvelopes.verifyJSON(ok: true, verifiable: true))))
        await DiagnosticTestPump.settle()
        if case .idle = app.diagnostics[TestEnvelopes.photosID]?.verify {} else {
            return XCTFail("the cancelled run's late answer must never land")
        }
    }

    /// A refresh whose snapshot no longer knows the selected entry clears
    /// the selection, cancels the in-flight work and prunes the slot; the
    /// late answer has nowhere to land.
    func testRemovedEntryOnRefreshClearsSelectionAndDropsLateResult() async {
        let diagnostics = FakeDiagnosticRunner()
        diagnostics.hold("verify")
        let (app, cli) = await diagnosticsApp(diagnostics: diagnostics)
        let entry = photosEntry(in: app)
        app.selectEntry(entry)
        await DiagnosticTestPump.waitUntil { diagnostics.recordedCalls.count == 1 }
        app.runVerify(for: entry)
        await DiagnosticTestPump.waitUntil { diagnostics.recordedCalls.count == 2 }

        // A refresh that no longer knows the entry (fixture swap).
        cli.responses["status"] = .success(Data(Self.singleEntryStatus(
            id: "01K5ZQ00000000000000000009",
            source: "/tmp/extmover-app06-fixtures/home/src/Other",
            status: "ok")))
        await app.refresh()

        XCTAssertNil(app.selectedEntryID, "a removed entry cannot keep the detail open")
        XCTAssertNil(app.diagnostics[TestEnvelopes.photosID], "the pruned slot cannot resurrect")

        diagnostics.releaseAll(with: .captured(.json(TestEnvelopes.verifyJSON(ok: true, verifiable: true))))
        await DiagnosticTestPump.settle()
        XCTAssertNil(app.diagnostics[TestEnvelopes.photosID], "the late answer stays homeless")
    }

    /// A refresh that still knows the entry preserves earned results and
    /// reruns nothing: diagnostics never ride a refresh or mount event.
    func testRefreshPreservesCompletedVerifyWithoutRerun() async {
        let diagnostics = FakeDiagnosticRunner(
            verify: .captured(.json(TestEnvelopes.verifyJSON(ok: true, verifiable: true, filesMatched: 3))),
            history: .captured(.json(TestEnvelopes.emptyHistory)))
        let (app, cli) = await diagnosticsApp(diagnostics: diagnostics)
        let entry = photosEntry(in: app)
        app.selectEntry(entry)
        await waitUntilHistoryLoaded(app, TestEnvelopes.photosID)
        app.runVerify(for: entry)
        let landed = await DiagnosticTestPump.waitUntil {
            if case .completed = app.diagnostics[TestEnvelopes.photosID]?.verify { return true }
            return false
        }
        XCTAssertTrue(landed)
        let before = app.diagnostics[TestEnvelopes.photosID]

        let cliCallsBefore = cli.calls.count
        await app.refresh()
        XCTAssertEqual(app.diagnostics[TestEnvelopes.photosID], before,
                       "earned results survive a refresh unchanged")
        XCTAssertEqual(cli.calls.count, cliCallsBefore + 2,
                       "a refresh runs status+disks only, no diagnostics")
        XCTAssertEqual(diagnostics.recordedCalls.count, 2, "history once, verify once — no reruns")
    }

    /// Zero records is a successful envelope with an empty list; an
    /// unreadable journal is a nonzero exit with stderr and no envelope.
    /// The two states never blur.
    func testHistoryEmptyIsNotUnreadable() async {
        let diagnostics = FakeDiagnosticRunner(history: .captured(.json(TestEnvelopes.emptyHistory)))
        let (app, _) = await diagnosticsApp(diagnostics: diagnostics)
        app.selectEntry(photosEntry(in: app))
        await waitUntilHistoryLoaded(app, TestEnvelopes.photosID)
        guard case .loaded(let history) = app.diagnostics[TestEnvelopes.photosID]?.history else {
            return XCTFail("expected loaded history")
        }
        XCTAssertTrue(history.records.isEmpty, "an empty journal is a real, loaded answer")
    }

    func testUnreadableJournalFailsWithCLIStderr() async {
        let diagnostics = FakeDiagnosticRunner(
            history: .captured(.json("", exitStatus: 1, stderr: "error: cannot read journal: permission denied")))
        let (app, _) = await diagnosticsApp(diagnostics: diagnostics)
        app.selectEntry(photosEntry(in: app))
        let settled = await DiagnosticTestPump.waitUntil {
            if case .failed = app.diagnostics[TestEnvelopes.photosID]?.history { return true }
            return false
        }
        XCTAssertTrue(settled)
        guard case .failed(let failure, let at) = app.diagnostics[TestEnvelopes.photosID]?.history else {
            return XCTFail("expected failed history")
        }
        guard case let .noEnvelope(exitCode, stderr) = failure else {
            return XCTFail("expected noEnvelope, got \(failure)")
        }
        XCTAssertEqual(exitCode, 1)
        XCTAssertTrue(stderr.contains("cannot read journal"))
        XCTAssertEqual(at, Self.pinnedNow)
    }

    /// The bounded runner's explicit non-answers surface as explicit
    /// failures, and the detail's cancel records the cancelled state.
    func testRunnerUnavailableAndExplicitCancelBecomeExplicitStates() async {
        let diagnostics = FakeDiagnosticRunner(verify: .unavailable(.timedOut))
        let (app, _) = await diagnosticsApp(diagnostics: diagnostics)
        let entry = photosEntry(in: app)
        app.selectEntry(entry)
        await waitUntilHistoryLoaded(app, TestEnvelopes.photosID)

        app.runVerify(for: entry)
        let timedOut = await DiagnosticTestPump.waitUntil {
            if case .failed(let failure, _) = app.diagnostics[TestEnvelopes.photosID]?.verify,
               case .unavailable(.timedOut) = failure { return true }
            return false
        }
        XCTAssertTrue(timedOut, "timeout is an explicit verify state")

        // Cancel while a run is held: the state is the explicit cancelled
        // answer, and the late .cancelled response cannot overwrite it.
        diagnostics.hold("verify")
        app.runVerify(for: entry)
        await DiagnosticTestPump.waitUntil { diagnostics.recordedCalls.count == 3 }
        app.cancelVerify(for: TestEnvelopes.photosID)
        if case .failed(let failure, _) = app.diagnostics[TestEnvelopes.photosID]?.verify,
           case .unavailable(.cancelled) = failure {} else {
            return XCTFail("expected the explicit cancelled state")
        }
        diagnostics.releaseAll(with: .unavailable(.cancelled))
        await DiagnosticTestPump.settle()
        if case .failed(let failure, _) = app.diagnostics[TestEnvelopes.photosID]?.verify,
           case .unavailable(.cancelled) = failure {} else {
            return XCTFail("the explicit cancelled state survives the late response")
        }
    }

    /// With the handshake gate closed, no diagnostics surface can spawn.
    func testDiagnosticsRefusedWhileGateClosed() async {
        let healthy = await AppState.started(runner: fakeRunner())
        let entry = photosEntry(in: healthy)

        let diagnostics = FakeDiagnosticRunner()
        let app = AppState(
            runner: fakeRunner(version: .success(Fixtures.data("version_v2_mismatch"))),
            diagnosticRunner: diagnostics)
        await app.startIfNeeded()
        XCTAssertEqual(app.phase, .contractMismatch(expected: 1, received: 2))
        XCTAssertFalse(app.canRunDiagnostics)

        app.selectEntry(entry)
        app.runVerify(for: entry)
        app.reloadHistory(for: entry)
        await DiagnosticTestPump.settle()
        XCTAssertEqual(diagnostics.recordedCalls, [], "a closed gate refuses every diagnostic")
        XCTAssertNil(app.selectedEntryID, "selection cannot open while the gate is closed")
    }

    /// An offline entry verifies on demand and reports the CLI's explicit
    /// failure truthfully — the app never blocks the action or invents a
    /// verdict from the snapshot.
    func testOfflineEntryVerifiesOnDemandWithTruthfulFailure() async {
        let diagnostics = FakeDiagnosticRunner(
            verify: .captured(.json(TestEnvelopes.verifyJSON(ok: false, verifiable: true,
                                                             error: "external copy not found: /Volumes/Gone-Disk/archive"),
                                    exitStatus: 1)))
        let (app, _) = await diagnosticsApp(diagnostics: diagnostics)
        let offline = app.status!.entries.first { $0.id == TestEnvelopes.archiveID }!
        XCTAssertFalse(offline.diskMounted)

        app.selectEntry(offline)
        await waitUntilHistoryLoaded(app, TestEnvelopes.archiveID)
        app.runVerify(for: offline)
        let landed = await DiagnosticTestPump.waitUntil {
            if case .completed = app.diagnostics[TestEnvelopes.archiveID]?.verify { return true }
            return false
        }
        XCTAssertTrue(landed)
        guard case .completed(let diagnosis) = app.diagnostics[TestEnvelopes.archiveID]?.verify else {
            return XCTFail("expected completed verify")
        }
        XCTAssertEqual(diagnosis.report.outcome, .failed)
        XCTAssertTrue(diagnosis.report.error?.contains("external copy not found") ?? false)
        XCTAssertEqual(diagnostics.recordedCalls.last?.arguments,
                       ["verify", TestEnvelopes.archiveSource, "--json"])
    }

    // MARK: - Repair plan (read-only preview)

    private static let cannedPlan =
        TestEnvelopes.repairPlanJSON(state: "link-broken", status: "broken_symlink")

    /// The explicit plan action runs exactly the whitelisted argv and binds
    /// the answer to entry ID, source and checked time. Selection itself
    /// never plans.
    func testRepairPlanRunsWhitelistedArgvAndCompletes() async {
        let diagnostics = FakeDiagnosticRunner(
            history: .captured(.json(TestEnvelopes.emptyHistory)),
            plan: .captured(.json(Self.cannedPlan)))
        let (app, _) = await diagnosticsApp(diagnostics: diagnostics)
        let entry = photosEntry(in: app)
        app.selectEntry(entry)
        await waitUntilHistoryLoaded(app, TestEnvelopes.photosID)
        XCTAssertEqual(diagnostics.recordedCalls.count, 1, "selection only reads the journal")

        app.runRepairPlan(for: entry)
        let landed = await DiagnosticTestPump.waitUntil {
            if case .completed = app.diagnostics[TestEnvelopes.photosID]?.plan { return true }
            return false
        }
        XCTAssertTrue(landed, "the plan never landed")
        guard case .completed(let diagnosis) = app.diagnostics[TestEnvelopes.photosID]?.plan else {
            return XCTFail("expected a completed plan")
        }
        XCTAssertEqual(diagnosis.entryID, TestEnvelopes.photosID)
        XCTAssertEqual(diagnosis.source, TestEnvelopes.photosSource)
        XCTAssertEqual(diagnosis.checkedAt, Self.pinnedNow)
        XCTAssertEqual(diagnosis.entry.state, "link-broken")
        XCTAssertEqual(diagnostics.recordedCalls.map { $0.arguments },
                       [["history", TestEnvelopes.photosSource, "--json"],
                        ["repair", "--plan", TestEnvelopes.photosSource, "--json"]],
                       "the plan is the only additional child, with the exact whitelisted argv")
    }

    /// A readable repair envelope that is not this entry's dry-run plan —
    /// dry_run false, an empty entries list, a foreign entry — is an
    /// explicit refusal, never a success, whatever the exit code.
    func testRepairPlanRefusesAnswersThatAreNotThisEntryPlan() async {
        let cases: [(String, String, String)] = [
            ("not dry-run",
             TestEnvelopes.repairPlanJSON(state: "healthy", status: "ok", dryRun: false),
             "dry_run"),
            ("empty plan",
             "{\"v\":1,\"cmd\":\"repair\",\"generated_at\":\"2026-09-30T19:09:11Z\",\"dry_run\":true,\"entries\":[]}",
             "no entries"),
            ("foreign entry",
             TestEnvelopes.repairPlanJSON(state: "healthy", status: "ok",
                                          entryID: TestEnvelopes.archiveID,
                                          source: TestEnvelopes.archiveSource),
             "different entry"),
        ]
        for (name, payload, refusedPart) in cases {
            let diagnostics = FakeDiagnosticRunner(
                history: .captured(.json(TestEnvelopes.emptyHistory)),
                plan: .captured(.json(payload)))
            let (app, _) = await diagnosticsApp(diagnostics: diagnostics)
            let entry = photosEntry(in: app)
            app.selectEntry(entry)
            await waitUntilHistoryLoaded(app, TestEnvelopes.photosID)

            app.runRepairPlan(for: entry)
            let settled = await DiagnosticTestPump.waitUntil {
                if case .refused = app.diagnostics[TestEnvelopes.photosID]?.plan { return true }
                return false
            }
            XCTAssertTrue(settled, "\(name): the plan never settled")
            guard case .refused(let reason, let at) = app.diagnostics[TestEnvelopes.photosID]?.plan else {
                return XCTFail("\(name): expected refused, got \(app.diagnostics[TestEnvelopes.photosID]?.plan as Any)")
            }
            XCTAssertTrue(reason.contains(refusedPart), "\(name): \(reason)")
            XCTAssertEqual(at, Self.pinnedNow)
        }
    }

    /// Wrong command, wrong version, malformed bytes and a nonzero exit
    /// with stderr are all unreadable answers — explicit failures, never
    /// successes.
    func testRepairPlanWrongEnvelopeIsNeverSuccess() async {
        let cases: [(String, DiagnosticResult)] = [
            ("wrong cmd", .captured(.json(
                "{\"v\":1,\"cmd\":\"status\",\"generated_at\":\"2026-09-30T19:09:11Z\",\"dry_run\":true,\"entries\":[]}"))),
            ("wrong version", .captured(.json(
                "{\"v\":2,\"cmd\":\"repair\",\"generated_at\":\"2026-09-30T19:09:11Z\",\"dry_run\":true,\"entries\":[]}"))),
            ("malformed", .captured(.json("not json"))),
            ("exit 1 stderr", .captured(.json("", exitStatus: 1,
                                              stderr: "error: no registry entry for /x"))),
        ]
        for (name, result) in cases {
            let diagnostics = FakeDiagnosticRunner(
                history: .captured(.json(TestEnvelopes.emptyHistory)),
                plan: result)
            let (app, _) = await diagnosticsApp(diagnostics: diagnostics)
            let entry = photosEntry(in: app)
            app.selectEntry(entry)
            await waitUntilHistoryLoaded(app, TestEnvelopes.photosID)

            app.runRepairPlan(for: entry)
            let settled = await DiagnosticTestPump.waitUntil {
                if case .failed = app.diagnostics[TestEnvelopes.photosID]?.plan { return true }
                return false
            }
            XCTAssertTrue(settled, "\(name): the plan never settled")
            guard case .failed(.noEnvelope(let code, _), _) = app.diagnostics[TestEnvelopes.photosID]?.plan else {
                return XCTFail("\(name): expected noEnvelope, got \(app.diagnostics[TestEnvelopes.photosID]?.plan as Any)")
            }
            if name == "exit 1 stderr" {
                XCTAssertEqual(code, 1)
            } else {
                XCTAssertEqual(code, 0, "\(name): a readable-but-wrong envelope arrived on exit 0")
            }
        }
    }

    /// The bounded runner's explicit non-answers stay explicit failures.
    func testRepairPlanUnavailableFailsExplicitly() async {
        let diagnostics = FakeDiagnosticRunner(
            history: .captured(.json(TestEnvelopes.emptyHistory)),
            plan: .unavailable(.timedOut))
        let (app, _) = await diagnosticsApp(diagnostics: diagnostics)
        let entry = photosEntry(in: app)
        app.selectEntry(entry)
        await waitUntilHistoryLoaded(app, TestEnvelopes.photosID)

        app.runRepairPlan(for: entry)
        let settled = await DiagnosticTestPump.waitUntil {
            if case .failed(let failure, _) = app.diagnostics[TestEnvelopes.photosID]?.plan,
               case .unavailable(.timedOut) = failure { return true }
            return false
        }
        XCTAssertTrue(settled, "timeout is an explicit plan state")
    }

    /// Cancelling a planning run records the explicit cancelled answer, and
    /// the late response cannot overwrite it.
    func testCancelRepairPlanRecordsCancelledState() async {
        let diagnostics = FakeDiagnosticRunner()
        diagnostics.hold("plan")
        let (app, _) = await diagnosticsApp(diagnostics: diagnostics)
        let entry = photosEntry(in: app)
        app.selectEntry(entry)
        await waitUntilHistoryLoaded(app, TestEnvelopes.photosID)

        app.runRepairPlan(for: entry)
        await DiagnosticTestPump.waitUntil { diagnostics.recordedCalls.count == 2 }
        if case .planning = app.diagnostics[TestEnvelopes.photosID]?.plan {} else {
            return XCTFail("expected planning after the explicit preview")
        }

        app.cancelRepairPlan(for: TestEnvelopes.photosID)
        guard case .failed(.unavailable(.cancelled), _) = app.diagnostics[TestEnvelopes.photosID]?.plan else {
            return XCTFail("expected the explicit cancelled state")
        }
        diagnostics.releaseAll(with: .captured(.json(Self.cannedPlan)))
        await DiagnosticTestPump.settle()
        guard case .failed(.unavailable(.cancelled), _) = app.diagnostics[TestEnvelopes.photosID]?.plan else {
            return XCTFail("the cancelled state must survive the late answer")
        }
    }

    /// Selection policy: a plan is a point-in-time read, so selecting away
    /// and back invalidates the earned plan (unlike verify/history, whose
    /// earned answers stay) and a rerun is required.
    func testSelectionChangeInvalidatesEarnedPlan() async {
        let diagnostics = FakeDiagnosticRunner(
            history: .captured(.json(TestEnvelopes.emptyHistory)),
            plan: .captured(.json(Self.cannedPlan)))
        let (app, _) = await diagnosticsApp(diagnostics: diagnostics)
        let photos = photosEntry(in: app)
        let archive = app.status!.entries.first { $0.id == TestEnvelopes.archiveID }!
        app.selectEntry(photos)
        await waitUntilHistoryLoaded(app, TestEnvelopes.photosID)
        app.runRepairPlan(for: photos)
        let earned = await DiagnosticTestPump.waitUntil {
            if case .completed = app.diagnostics[TestEnvelopes.photosID]?.plan { return true }
            return false
        }
        XCTAssertTrue(earned)

        app.selectEntry(archive)
        await DiagnosticTestPump.settle()
        if case .idle = app.diagnostics[TestEnvelopes.photosID]?.plan {} else {
            return XCTFail("selecting away must invalidate the earned plan")
        }
        app.selectEntry(photos)
        if case .idle = app.diagnostics[TestEnvelopes.photosID]?.plan {} else {
            return XCTFail("the stale plan cannot come back with the selection")
        }

        app.runRepairPlan(for: photos)
        let reEarned = await DiagnosticTestPump.waitUntil {
            if case .completed = app.diagnostics[TestEnvelopes.photosID]?.plan { return true }
            return false
        }
        XCTAssertTrue(reEarned, "a fresh preview earns a fresh answer")
        XCTAssertEqual(diagnostics.recordedCalls.last?.arguments,
                       ["repair", "--plan", TestEnvelopes.photosSource, "--json"])
    }

    /// Refresh policy: the snapshot moved, so earned plans drop to idle
    /// while earned verify answers stay — and a refresh spawns no plan.
    func testRefreshInvalidatesEarnedPlanButKeepsVerify() async {
        let diagnostics = FakeDiagnosticRunner(
            verify: .captured(.json(TestEnvelopes.verifyJSON(ok: true, verifiable: true, filesMatched: 3))),
            history: .captured(.json(TestEnvelopes.emptyHistory)),
            plan: .captured(.json(Self.cannedPlan)))
        let (app, _) = await diagnosticsApp(diagnostics: diagnostics)
        let entry = photosEntry(in: app)
        app.selectEntry(entry)
        await waitUntilHistoryLoaded(app, TestEnvelopes.photosID)
        app.runVerify(for: entry)
        await DiagnosticTestPump.waitUntil {
            if case .completed = app.diagnostics[TestEnvelopes.photosID]?.verify { return true }
            return false
        }
        app.runRepairPlan(for: entry)
        await DiagnosticTestPump.waitUntil {
            if case .completed = app.diagnostics[TestEnvelopes.photosID]?.plan { return true }
            return false
        }

        await app.refresh()
        if case .completed = app.diagnostics[TestEnvelopes.photosID]?.verify {} else {
            return XCTFail("earned verify answers survive a refresh")
        }
        if case .idle = app.diagnostics[TestEnvelopes.photosID]?.plan {} else {
            return XCTFail("a refresh invalidates the earned plan")
        }
        XCTAssertEqual(diagnostics.recordedCalls.count, 3,
                       "the refresh spawns status+disks only, never a plan")
    }

    /// A plan answer held past its selection's lifetime has nowhere to
    /// land: the invalidated request identity drops it entirely.
    func testInFlightPlanDropsLateAnswerAfterSelectionLeaves() async {
        let diagnostics = FakeDiagnosticRunner()
        diagnostics.hold("plan")
        let (app, _) = await diagnosticsApp(diagnostics: diagnostics)
        let entry = photosEntry(in: app)
        app.selectEntry(entry)
        await waitUntilHistoryLoaded(app, TestEnvelopes.photosID)
        app.runRepairPlan(for: entry)
        await DiagnosticTestPump.waitUntil { diagnostics.recordedCalls.count == 2 }

        app.selectEntry(nil)
        if case .idle = app.diagnostics[TestEnvelopes.photosID]?.plan {} else {
            return XCTFail("leaving the selection reverts the planning run to idle")
        }
        diagnostics.releaseAll(with: .captured(.json(Self.cannedPlan)))
        await DiagnosticTestPump.settle()
        if case .idle = app.diagnostics[TestEnvelopes.photosID]?.plan {} else {
            return XCTFail("the cancelled run's late answer must never land")
        }
    }

    /// With the diagnostics gate closed, the plan surface cannot spawn.
    func testRepairPlanRefusedWhileGateClosed() async {
        let healthy = await AppState.started(runner: fakeRunner())
        let entry = photosEntry(in: healthy)

        let diagnostics = FakeDiagnosticRunner()
        let app = AppState(
            runner: fakeRunner(version: .success(Fixtures.data("version_v2_mismatch"))),
            diagnosticRunner: diagnostics)
        await app.startIfNeeded()
        XCTAssertFalse(app.canRunDiagnostics)

        app.selectEntry(entry)
        app.runRepairPlan(for: entry)
        await DiagnosticTestPump.settle()
        XCTAssertEqual(diagnostics.recordedCalls, [], "a closed gate refuses the plan too")
    }
}


extension AppStateTests {
    /// Cancelled fake runners deliberately still return replies: slot removal
    /// and A -> B -> A resets must not make an old request current again.
    @MainActor
    private func exerciseDiagnosticIdentityReset(kind: String, removeEntry: Bool) async {
        let diagnostics = FakeDiagnosticRunner()
        diagnostics.hold(kind)
        defer { diagnostics.releaseAll(with: .captured(.json(TestEnvelopes.emptyHistory))) }
        let (app, cli) = await diagnosticsApp(diagnostics: diagnostics)
        let entry = photosEntry(in: app)
        app.selectEntry(entry)
        if kind == "verify" { app.runVerify(for: entry) }
        let began = await DiagnosticTestPump.waitUntil {
            diagnostics.recordedCalls.filter { $0.arguments.first == kind }.count == 1
        }
        XCTAssertTrue(began)

        if removeEntry {
            cli.responses["status"] = .success(Self.singleEntryStatus(
                id: "01K5ZQ00000000000000000009", source: "/tmp/owned/Other", status: "ok"))
            await app.refresh()
            XCTAssertNil(app.diagnostics[entry.id])
        } else {
            cli.responses["status"] = .success(Self.singleEntryStatus(
                id: entry.id, source: "/tmp/owned/Renamed", status: "ok"))
            await app.refresh()
            XCTAssertEqual(app.diagnostics[entry.id]?.source, "/tmp/owned/Renamed")
        }
        cli.responses["status"] = .success(Fixtures.data("status_five_states"))
        await app.refresh()
        app.selectEntry(entry)
        if kind == "verify" { app.runVerify(for: entry) }
        let restarted = await DiagnosticTestPump.waitUntil {
            diagnostics.recordedCalls.filter { $0.arguments.first == kind }.count == 2
        }
        XCTAssertTrue(restarted)

        let oldAnswer = kind == "verify"
            ? TestEnvelopes.verifyJSON(ok: true, verifiable: true, filesMatched: 111)
            : TestEnvelopes.historyJSON(records: [("2026-09-30T21:07:57.978592+02:00", "move")])
        XCTAssertTrue(diagnostics.releaseFirst(kind, with: .captured(.json(oldAnswer))))
        await DiagnosticTestPump.settle()
        if kind == "verify" {
            guard case .checking = app.diagnostics[entry.id]?.verify else {
                return XCTFail("Old verify crossed the slot lifetime boundary")
            }
        } else {
            guard case .loading = app.diagnostics[entry.id]?.history else {
                return XCTFail("Old history crossed the slot lifetime boundary")
            }
        }

        if removeEntry {
            let currentAnswer = kind == "verify"
                ? TestEnvelopes.verifyJSON(ok: true, verifiable: true, filesMatched: 222)
                : TestEnvelopes.historyJSON(records: [("2026-09-30T21:08:24.356785+02:00", "undo")])
            XCTAssertTrue(diagnostics.releaseFirst(kind, with: .captured(.json(currentAnswer))))
            let landed = await DiagnosticTestPump.waitUntil {
                if kind == "verify", case .completed(let result) = app.diagnostics[entry.id]?.verify {
                    return result.report.filesMatched == 222
                }
                if kind == "history", case .loaded(let result) = app.diagnostics[entry.id]?.history {
                    return result.records.map(\.event) == ["undo"]
                }
                return false
            }
            XCTAssertTrue(landed, "Only the replacement request may finish")
        } else {
            // A discarded reply must not clear the replacement task handle.
            if kind == "verify" { app.cancelVerify(for: entry.id) }
            else { app.cancelHistory(for: entry.id) }
            XCTAssertTrue(diagnostics.releaseFirst(kind, with: .captured(.json(oldAnswer))))
            await DiagnosticTestPump.settle()
            if kind == "verify" {
                guard case .failed(.unavailable(.cancelled), _) = app.diagnostics[entry.id]?.verify else {
                    return XCTFail("Replacement verify lost cancellation ownership")
                }
            } else {
                guard case .failed(.unavailable(.cancelled), _) = app.diagnostics[entry.id]?.history else {
                    return XCTFail("Replacement history lost cancellation ownership")
                }
            }
        }
    }

    @MainActor func testVerifyReplyCannotCrossRemoveReadd() async {
        await exerciseDiagnosticIdentityReset(kind: "verify", removeEntry: true)
    }
    @MainActor func testHistoryReplyCannotCrossRemoveReadd() async {
        await exerciseDiagnosticIdentityReset(kind: "history", removeEntry: true)
    }
    @MainActor func testVerifyReplyCannotCrossSourceReset() async {
        await exerciseDiagnosticIdentityReset(kind: "verify", removeEntry: false)
    }
    @MainActor func testHistoryReplyCannotCrossSourceReset() async {
        await exerciseDiagnosticIdentityReset(kind: "history", removeEntry: false)
    }
}
