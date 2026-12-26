import AppKit
import SwiftUI
import XCTest
@testable import Extmover

/// Q03 — the diagnostics card reads as a hierarchy: the verdict, the
/// differences or reason that justify it, and the CLI's safe next command
/// precede the secondary metadata (snapshot context, comparison
/// timestamps). The facts-level pins cover every named scenario over
/// deterministic fixtures; the rendered-order pins walk the card's
/// accessibility tree in visual order inside a real hosted window, so the
/// hierarchy is checked against what a user (or VoiceOver) actually reads,
/// at full and minimum layout widths. Nothing here spawns a child: every
/// verify answer is an inline v1 envelope through the fake runner.
@MainActor
final class Q03DiagnosticsScanHierarchyTests: XCTestCase {
    private let pinnedNow = Date(timeIntervalSince1970: 10_000)

    // MARK: - Deterministic entries (synthetic; no real registry or disk)

    private func entry(source: String, disk: String, mounted: Bool) -> StatusEntry {
        StatusEntry(id: "01Q03SCN0000000000000000000\(mounted ? 1 : 2)",
                    status: mounted ? .ok : .offline,
                    source: source,
                    sourceKind: "symlink",
                    externalPath: "/Volumes/\(disk)/Item",
                    readTarget: "/Volumes/\(disk)/Item",
                    diskUUID: "uuid-q03-\(disk)",
                    diskName: disk,
                    diskMounted: mounted,
                    diskMountPoint: mounted ? "/Volumes/\(disk)" : nil,
                    recordedSizeBytes: 4096,
                    movedAt: Date(timeIntervalSince1970: 5_000),
                    imported: false,
                    checkedAt: pinnedNow,
                    repairSafe: true,
                    restoreSafe: false,
                    warnings: nil)
    }

    private var mountedEntry: StatusEntry {
        entry(source: "/tmp/extmover-q03/home/src/Photos", disk: "Backup SSD", mounted: true)
    }

    private var offlineEntry: StatusEntry {
        entry(source: "/tmp/extmover-q03/home/src/Archive", disk: "Gone-Disk", mounted: false)
    }

    private static let offlineContext =
        "Disk “Gone-Disk” is not mounted; the CLI will report what it can see."

    private func diagnosis(_ report: VerifyReport, for entry: StatusEntry) -> VerifyDiagnosis {
        VerifyDiagnosis(entryID: entry.id, source: entry.source, report: report, checkedAt: pinnedNow)
    }

    /// The shape of a captured disk-detached answer: the comparison ran
    /// (registry read, manifest loaded) and the external copy is what is
    /// missing — the `.failed` bucket, not unverifiable.
    private static let offlineCopyEnvelope = """
    {"v":1,"cmd":"verify","generated_at":"2026-10-03T01:00:00Z","ok":false,"verifiable":true,
     "source":"/tmp/extmover-q03/home/src/Archive","files_matched":0,
     "error":"external copy not found: /Volumes/Gone-Disk/Item"}
    """

    // MARK: - Matched: the count is primary, the comparison stamp is metadata

    func testMatchedPinsCountAsPrimaryAndStampAsMetadata() throws {
        let report = try Contract.decodeVerify(Fixtures.data("verify-match"))
        let facts = VerifyFacts(entry: mountedEntry, diagnosis: diagnosis(report, for: mountedEntry))
        XCTAssertEqual(facts.headline, "Matches stored manifest")
        XCTAssertEqual(facts.primaryLines, ["3 files matched."],
                       "the match count is the only primary detail")
        XCTAssertEqual(facts.secondaryLines.count, 1)
        XCTAssertTrue(facts.secondaryLines[0].hasPrefix("Compared against the manifest written "),
                      "the comparison stamp is secondary metadata: \(facts.secondaryLines)")
        XCTAssertNil(facts.guidance, "a match needs no next command")

        // The same verdict on an offline disk: the snapshot context joins
        // the metadata after the primary count, never before it.
        let offline = VerifyFacts(entry: offlineEntry, diagnosis: diagnosis(report, for: offlineEntry))
        XCTAssertEqual(offline.primaryLines, ["3 files matched."])
        XCTAssertEqual(offline.secondaryLines.count, 2)
        XCTAssertTrue(offline.secondaryLines[0].hasPrefix("Compared against the manifest written "))
        XCTAssertEqual(offline.secondaryLines[1], Self.offlineContext)
    }

    // MARK: - Changed files: every difference precedes the metadata

    func testChangedFilesPinsDifferencesBeforeMetadata() throws {
        let report = try Contract.decodeVerify(Fixtures.data("verify-differences"))
        let facts = VerifyFacts(entry: offlineEntry, diagnosis: diagnosis(report, for: offlineEntry))
        XCTAssertEqual(facts.headline, "Drift detected (verify exit 1)")
        XCTAssertEqual(facts.primaryLines, [
            "changed · lake.txt",
            "  lake.txt: size changed 18 -> 36 bytes",
            "  lake.txt: content changed",
            "missing · beach.txt",
            "unexpected · stray.dat",
        ], "the CLI's drift lists, in its own order, are the primary detail")
        XCTAssertEqual(facts.secondaryLines, [Self.offlineContext],
                       "snapshot context is the only metadata, after the drift")
        XCTAssertNil(facts.guidance)
    }

    // MARK: - Missing baseline: the safe next command precedes the metadata

    func testMissingBaselinePinsGuidanceBetweenDetailAndMetadata() throws {
        let report = try Contract.decodeVerify(Fixtures.data("verify-unverifiable"))
        let facts = VerifyFacts(entry: offlineEntry, diagnosis: diagnosis(report, for: offlineEntry))
        XCTAssertEqual(facts.headline, "Unverifiable")
        XCTAssertEqual(facts.primaryLines, ["Nothing was compared."],
                       "the refusal stays primary detail")
        XCTAssertEqual(facts.guidance, report.error,
                       "the guidance is the CLI's error verbatim")
        XCTAssertTrue(facts.guidance?.contains("extmover verify <source> --baseline") ?? false,
                      "the only next command is the CLI's own; never an in-app control")
        XCTAssertEqual(facts.secondaryLines, [Self.offlineContext],
                       "the safe next command precedes the secondary context")
        XCTAssertFalse(facts.secondaryLines.contains { $0.contains("baseline") },
                       "no metadata line carries the command")
    }

    // MARK: - Offline disk, idle and running: context is metadata only

    func testOfflineDiskContextIsMetadataInIdleAndRunningStates() {
        let idle = VerifyFacts(entry: offlineEntry)
        XCTAssertEqual(idle.headline, "Not verified yet")
        XCTAssertTrue(idle.primaryLines.isEmpty, "the empty state invents no detail")
        XCTAssertEqual(idle.secondaryLines, [Self.offlineContext])
        XCTAssertNil(idle.guidance)

        let running = VerifyFacts(entry: offlineEntry, running: true)
        XCTAssertTrue(running.isRunning)
        XCTAssertTrue(running.primaryLines.isEmpty)
        XCTAssertEqual(running.secondaryLines, [Self.offlineContext])

        let mounted = VerifyFacts(entry: mountedEntry)
        XCTAssertTrue(mounted.secondaryLines.isEmpty, "a mounted disk carries no context line")
    }

    // MARK: - Running/cancel and explicit failure: reasons stay primary

    func testCancelledAndFailedReasonsStayPrimaryAboveMetadata() throws {
        let cancelled = VerifyFacts(entry: offlineEntry,
                                    failure: .unavailable(.cancelled), checkedAt: pinnedNow)
        XCTAssertEqual(cancelled.headline, "Cancelled")
        XCTAssertEqual(cancelled.primaryLines,
                       ["The check was cancelled; the CLI child was terminated."])
        XCTAssertEqual(cancelled.secondaryLines, [Self.offlineContext])

        let offlineCopy = try Contract.decodeVerify(Data(Self.offlineCopyEnvelope.utf8))
        XCTAssertEqual(offlineCopy.outcome, .failed,
                       "a missing external copy ran the comparison: failed, not unverifiable")
        let failed = VerifyFacts(entry: offlineEntry,
                                 diagnosis: diagnosis(offlineCopy, for: offlineEntry))
        XCTAssertEqual(failed.headline, "Verification failed")
        XCTAssertEqual(failed.primaryLines,
                       ["external copy not found: /Volumes/Gone-Disk/Item"])
        XCTAssertEqual(failed.secondaryLines, [Self.offlineContext])
    }

    // MARK: - Bounded differences: the overflow count stays primary

    func testBoundedDifferencesKeepOverflowCountInPrimaryLines() throws {
        var report = try Contract.decodeVerify(Fixtures.data("verify-differences"))
        report.changed = (0..<12).map { VerifyDifference(path: "node-\($0).txt", details: ["content changed"]) }
        let facts = VerifyFacts(entry: offlineEntry, diagnosis: diagnosis(report, for: offlineEntry))
        XCTAssertEqual(facts.primaryLines.count, VerifyFacts.lineLimit + 1)
        XCTAssertTrue(facts.primaryLines.last?.contains("more detail lines not shown") ?? false,
                      "the omitted drift is counted truthfully, never silently dropped")
        XCTAssertEqual(facts.secondaryLines, [Self.offlineContext],
                       "metadata never takes a difference's slot")
    }

    // MARK: - Rendered-order lens (hosted window, accessibility tree)

    /// The card as the app shows it at the manager window's minimum content
    /// width (the window's own minimum is 620 pt), plus a narrower 320 pt
    /// stress width. Returns every accessibility label in visual order.
    private func cardLabels(_ app: AppState, entry: StatusEntry, width: CGFloat = 600) throws -> [String] {
        try labelsOf(ManagerDiagnosticsView(entry: entry)
            .environmentObject(app)
            .environment(\.colorScheme, .light),
            width: width)
    }

    private func labelsOf(_ rootView: some View, width: CGFloat) throws -> [String] {
        let hosting = NSHostingView(rootView: rootView)
        hosting.frame = NSRect(x: 0, y: 0, width: width, height: 560)
        let window = NSWindow(contentRect: hosting.frame,
                              styleMask: [.titled, .closable, .miniaturizable],
                              backing: .buffered, defer: false)
        window.isReleasedWhenClosed = false
        window.contentView = hosting
        NSApp.activate(ignoringOtherApps: true)
        window.makeKeyAndOrderFront(nil)
        defer { window.orderOut(nil) }
        hosting.layoutSubtreeIfNeeded()

        // SwiftUI builds its accessibility tree lazily once the window is
        // on screen; poll briefly rather than assume the first read.
        var roots: [Any] = []
        for _ in 0..<40 {
            RunLoop.main.run(until: Date().addingTimeInterval(0.05))
            roots = hosting.accessibilityChildren() ?? []
            if !roots.isEmpty { break }
        }
        if roots.isEmpty {
            XCTFail("the rendered card never exposed an accessibility tree")
            return []
        }

        // SwiftUI's accessibility items are private classes; read them
        // through the NSObject accessibility selectors instead of protocol
        // casts so the walk survives SwiftUI-internal type changes.
        func attr(_ node: AnyObject, _ name: String) -> Any? {
            guard node.responds(to: NSSelectorFromString(name)) else { return nil }
            return node.perform(NSSelectorFromString(name))?.takeUnretainedValue()
        }
        var labels: [String] = []
        func walk(_ node: AnyObject) {
            let children = (attr(node, "accessibilityChildren") as? [Any]) ?? []
            for child in children { walk(child as AnyObject) }
            if let label = attr(node, "accessibilityLabel") as? String, !label.isEmpty {
                labels.append(label)
            }
        }
        for child in roots {
            walk(child as AnyObject)
        }
        return labels
    }

    private func verifyCompleted(_ app: AppState, _ id: String) -> Bool {
        if case .completed = app.diagnostics[id]?.verify { return true }
        return false
    }

    /// A started state over the golden status fixture (the Archive entry on
    /// it is the offline one), with the verify answer canned inline.
    private func appWith(verify: Data) async -> AppState {
        let app = AppState(
            runner: FakeCLIRunner(responses: [
                "version": .success(Fixtures.data("version_v1")),
                "status": .success(Fixtures.data("status_five_states")),
                "disks": .success(Fixtures.data("disks_v1")),
            ]),
            now: { [pinnedNow] in pinnedNow },
            diagnosticRunner: FakeDiagnosticRunner(verify: .captured(
                .json(String(decoding: verify, as: UTF8.self), exitStatus: 1))))
        await app.startIfNeeded()
        return app
    }

    /// The offline Archive entry from the status fixture, with its verify
    /// run to completion against the canned answer.
    private func offlineArchiveEntry(after verify: Data) async throws -> (AppState, StatusEntry) {
        let app = await appWith(verify: verify)
        let entry = try XCTUnwrap(app.status?.entries.first { $0.id == TestEnvelopes.archiveID })
        XCTAssertFalse(entry.diskMounted, "the fixture entry must be the offline one")
        app.selectEntry(entry)
        await DiagnosticTestPump.waitUntil { app.diagnostics[entry.id]?.history != nil }
        app.runVerify(for: entry)
        await DiagnosticTestPump.waitUntil { self.verifyCompleted(app, entry.id) }
        await DiagnosticTestPump.settle()
        return (app, entry)
    }

    private static func verifyJSON(ok: Bool, verifiable: Bool, source: String,
                                   filesMatched: Int, error: String? = nil,
                                   drift: String = "") -> Data {
        let errorPart = error.map { ",\"error\":\"\($0)\"" } ?? ""
        return Data("""
        {"v":1,"cmd":"verify","generated_at":"2026-10-03T01:00:00Z","ok":\(ok),"verifiable":\(verifiable),
         "source":"\(source)","files_matched":\(filesMatched)\(drift)\(errorPart)}
        """.utf8)
    }

    /// The drift lists, as the CLI writes them for the golden fixture.
    private static let driftMembers =
        ",\"changed\":[{\"path\":\"lake.txt\",\"details\":[\"lake.txt: size changed 18 -> 36 bytes\",\"lake.txt: content changed\"]}],\"missing\":[\"beach.txt\"],\"unexpected\":[\"stray.dat\"]"

    /// Missing baseline on an offline disk: the one scenario where all four
    /// layers coexist. The rendered card must read, in visual order:
    /// verdict → primary refusal → CLI's safe next command → metadata.
    func testRenderedHierarchyVerdictRefusalGuidanceMetadata() async throws {
        let envelope = Self.verifyJSON(ok: false, verifiable: false,
                                       source: TestEnvelopes.archiveSource,
                                       filesMatched: 0, error: TestEnvelopes.noManifestHint)
        let (app, entry) = try await offlineArchiveEntry(after: envelope)
        let labels = try cardLabels(app, entry: entry)

        let verdict = try XCTUnwrap(labels.firstIndex { $0.hasPrefix("Verification: Unverifiable") },
                                    "verdict missing: \(labels)")
        let refusal = try XCTUnwrap(labels.firstIndex(of: "Nothing was compared."),
                                    "refusal missing: \(labels)")
        let guidance = try XCTUnwrap(labels.firstIndex { $0.hasPrefix("CLI guidance: ") },
                                     "safe next command missing: \(labels)")
        let metadata = try XCTUnwrap(labels.firstIndex { $0.contains("is not mounted") },
                                     "offline metadata missing: \(labels)")
        XCTAssertLessThan(verdict, refusal, "the verdict precedes its refusal detail")
        XCTAssertLessThan(refusal, guidance, "the safe next command follows the refusal")
        XCTAssertLessThan(guidance, metadata,
                          "the safe next command precedes the secondary metadata")
        XCTAssertTrue(labels.contains("Verify against manifest"),
                      "the ⌘⇧V Verify button stays reachable: \(labels)")
    }

    /// Changed files on an offline disk: every difference label renders
    /// before the secondary metadata, and no guidance is invented.
    func testRenderedDifferencesPrecedeMetadata() async throws {
        let envelope = Self.verifyJSON(ok: false, verifiable: true,
                                       source: TestEnvelopes.archiveSource,
                                       filesMatched: 1, drift: Self.driftMembers)
        let (app, entry) = try await offlineArchiveEntry(after: envelope)
        let labels = try cardLabels(app, entry: entry)

        let verdict = try XCTUnwrap(labels.firstIndex { $0.hasPrefix("Verification: Drift detected") },
                                    "verdict missing: \(labels)")
        let differenceLabels = ["changed · lake.txt",
                                "  lake.txt: size changed 18 -> 36 bytes",
                                "  lake.txt: content changed",
                                "missing · beach.txt",
                                "unexpected · stray.dat"]
        var lastDifference = verdict
        for line in differenceLabels {
            let index = try XCTUnwrap(labels.firstIndex(of: line), "\(line) missing: \(labels)")
            XCTAssertLessThan(verdict, index, "the difference follows the verdict")
            lastDifference = max(lastDifference, index)
        }
        let metadata = try XCTUnwrap(labels.firstIndex { $0.contains("is not mounted") },
                                     "offline metadata missing: \(labels)")
        XCTAssertLessThan(lastDifference, metadata,
                          "every difference precedes the secondary metadata")
        XCTAssertFalse(labels.contains { $0.hasPrefix("CLI guidance: ") },
                       "drift invents no next command: \(labels)")
    }

    /// Empty and error states at the minimum window width: the idle card
    /// invents nothing, the failed card leads with its reason, and the
    /// keyboard-reachable Verify button survives the narrow layout.
    func testEmptyAndErrorStatesStayHonestAtNarrowWidth() async throws {
        // Empty: selected but never verified.
        let idleApp = await appWith(verify: Data())
        let entry = try XCTUnwrap(idleApp.status?.entries.first { $0.id == TestEnvelopes.archiveID })
        idleApp.selectEntry(entry)
        await DiagnosticTestPump.waitUntil { idleApp.diagnostics[entry.id]?.history != nil }
        await DiagnosticTestPump.settle()
        let idleLabels = try cardLabels(idleApp, entry: entry, width: 320)
        XCTAssertTrue(idleLabels.contains { $0.hasPrefix("Verification: Not verified yet") },
                      "idle verdict present: \(idleLabels)")
        XCTAssertFalse(idleLabels.contains { $0.hasPrefix("CLI guidance: ") },
                       "the empty state invents no guidance: \(idleLabels)")
        XCTAssertTrue(idleLabels.contains("Verify against manifest"),
                      "the ⌘⇧V Verify button is keyboard-reachable at the minimum width: \(idleLabels)")

        // Error: the comparison ran and the copy is gone.
        let (failedApp, failedEntry) = try await offlineArchiveEntry(
            after: Data(Self.offlineCopyEnvelope.utf8))
        let failedLabels = try cardLabels(failedApp, entry: failedEntry, width: 320)
        let verdict = try XCTUnwrap(
            failedLabels.firstIndex { $0.hasPrefix("Verification: Verification failed") },
            "failed verdict missing: \(failedLabels)")
        let reason = try XCTUnwrap(
            failedLabels.firstIndex(of: "external copy not found: /Volumes/Gone-Disk/Item"),
            "failure reason missing: \(failedLabels)")
        XCTAssertLessThan(verdict, reason, "the reason follows the verdict")
        let metadata = try XCTUnwrap(failedLabels.firstIndex { $0.contains("is not mounted") },
                                     "offline metadata missing: \(failedLabels)")
        XCTAssertLessThan(reason, metadata, "the reason precedes the secondary metadata")
        XCTAssertTrue(failedLabels.contains("Verify against manifest"),
                      "the ⌘⇧V Verify button is keyboard-reachable at the minimum width: \(failedLabels)")
    }
}
