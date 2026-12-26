import AppKit
import SwiftUI
import XCTest
@testable import Extmover

/// Q03 — unknown/loading must never borrow the empty-registry or healthy
/// copy in the compact panel. The store's invariants make this hold today
/// (status and disks are co-assigned only by a successful refresh, and the
/// panel shows data only while the phase is ready), so these are no-change
/// regressions: each scenario renders the panel and asserts what the user
/// (or VoiceOver) actually reads —
///   * nil status (handshaking): only the unknown gate, never "healthy"
///     counts or the no-disk line;
///   * a failed refresh with last-good data: the gate replaces the stale
///     verdict instead of leaving it on screen as current;
///   * a handshake retry: stale data stays hidden while the gate is closed,
///     and recovery refetches rather than resurrecting the old snapshot;
///   * a decoded empty registry keeps its own truthful "0 links" copy,
///     which the unknown states never display;
///   * the no-disk line's accessibility text names both facts.
@MainActor
final class Q03PanelUnknownVersusEmptyTests: XCTestCase {
    private static let versionJSON = """
    {"v":1,"cmd":"version","generated_at":"2026-10-04T10:00:00Z","cli_version":"q03","go_version":"go1.26.6","arch":"arm64","build_commit":"838efd7"}
    """

    private static let mismatchJSON = """
    {"v":2,"cmd":"version","generated_at":"2026-10-04T10:00:00Z","cli_version":"q03","go_version":"go1.26.6","arch":"arm64","build_commit":"838efd7"}
    """

    // MARK: - Deterministic v1 fixtures (synthetic; no real registry or disk)

    private func statusEnvelope(_ entries: [[String: Any]], ok: Int, offline: Int,
                                bs: Int, be: Int, bb: Int) -> Data {
        let summary: [String: Any] = ["total": entries.count, "ok": ok, "offline": offline,
                                      "broken_symlink": bs, "broken_external": be, "broken_both": bb]
        let obj: [String: Any] = ["v": 1, "cmd": "status", "generated_at": "2026-10-04T10:00:00Z",
                                  "entries": entries, "summary": summary]
        return try! JSONSerialization.data(withJSONObject: obj)
    }

    private func disksEnvelope(_ disks: [[String: Any]]) -> Data {
        let obj: [String: Any] = ["v": 1, "cmd": "disks", "generated_at": "2026-10-04T10:00:00Z",
                                  "disks": disks]
        return try! JSONSerialization.data(withJSONObject: obj)
    }

    private func entryJSON(_ id: Int, _ status: String) -> [String: Any] {
        [
            "id": String(format: "01Q03UVE%022d", id),
            "status": status,
            "source": "/Users/demo/src/Item\(id)",
            "source_kind": "symlink",
            "external_path": "/Volumes/Backup SSD/Item\(id)",
            "read_target": status == "broken_symlink" ? "" : "/Volumes/Backup SSD/Item\(id)",
            "disk_uuid": "uuid-q03-disk",
            "disk_name": "Backup SSD",
            "disk_mounted": true,
            "disk_mount_point": "/Volumes/Backup SSD",
            "recorded_size_bytes": 4096,
            "moved_at": "2026-09-01T12:00:00Z",
            "imported": false,
            "checked_at": "2026-10-04T10:00:00Z",
            "repair_safe": status == "ok",
            "restore_safe": false,
        ]
    }

    private let disk = [["uuid": "uuid-q03-disk", "name": "Backup SSD",
                         "mount_point": "/Volumes/Backup SSD",
                         "free_bytes": 5_000_000_000, "total_bytes": 10_000_000_000]]

    /// Ready with attention-worthy data: 2 broken of 5, one mounted disk.
    private var brokenStatus: Data {
        statusEnvelope([
            entryJSON(1, "ok"), entryJSON(2, "ok"),
            entryJSON(3, "broken_symlink"), entryJSON(4, "broken_external"),
            entryJSON(5, "offline"),
        ], ok: 2, offline: 1, bs: 1, be: 1, bb: 0)
    }

    /// Ready with a genuinely decoded empty registry and no mounted disks.
    private var emptyStatus: Data {
        statusEnvelope([], ok: 0, offline: 0, bs: 0, be: 0, bb: 0)
    }

    private var emptyDisks: Data { disksEnvelope([]) }

    private var brokenDisks: Data { disksEnvelope(disk) }

    private func runner(status: Result<Data, Error> = .success(Data()),
                        disks: Result<Data, Error> = .success(Data()),
                        version: Result<Data, Error> = .success(Data(versionJSON.utf8))) -> FakeCLIRunner {
        FakeCLIRunner(responses: ["version": version, "status": status, "disks": disks])
    }

    // MARK: - Rendered-order lens

    /// Renders the panel at its compact width and returns the accessibility
    /// labels of every element in visual (depth-first) order.
    private func panelLabels(_ app: AppState) throws -> [String] {
        let hosting = NSHostingView(rootView: PanelView().environmentObject(app)
            .environment(\.colorScheme, .light))
        hosting.frame = NSRect(x: 0, y: 0, width: 372, height: 480)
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
            XCTFail("the rendered panel never exposed an accessibility tree")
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
            } else if let value = attr(node, "accessibilityValue") as? String, !value.isEmpty {
                // A bare SwiftUI Label may expose its title as the value
                // rather than the label; read either so absence checks
                // scan everything the element carries.
                labels.append(value)
            }
        }
        for child in roots {
            walk(child as AnyObject)
        }
        return labels
    }

    private func assertHidden(_ labels: [String], _ needles: [String], context: String) {
        for needle in needles {
            XCTAssertFalse(labels.contains { $0.contains(needle) },
                           "\(context): stale/unknown data copy \"\(needle)\" must not render: \(labels)")
        }
    }

    // MARK: - nil status

    /// A store that has never completed a refresh renders only the unknown
    /// gate: no verdict, no counts, no volume line, no footer — and the
    /// menu bar reads "status unknown", never a healthy claim.
    func testNilStatusRendersOnlyTheUnknownGate() throws {
        let app = AppState(runner: runner())
        XCTAssertEqual(app.phase, .handshaking)
        XCTAssertNil(app.status)
        XCTAssertNil(app.disks)

        let labels = try panelLabels(app)
        XCTAssertTrue(labels.contains { $0.contains("Checking bundled CLI") },
                      "the unknown gate is shown: \(labels)")
        assertHidden(labels, ["healthy", "broken", "linked", "sleeping",
                              "No external disks mounted", "Open Manager"],
                     context: "nil status")

        XCTAssertEqual(app.menuBarAccessibilityLabel, "Extmover, status unknown",
                       "nil status reads as unknown, not empty")
        XCTAssertEqual(app.menuBarSymbol, "externaldrive",
                       "unknown never wears the attention badge")
        XCTAssertFalse(app.needsAttention)
        XCTAssertFalse(app.onlySleeping)
    }

    // MARK: - failed refresh with last-good data

    /// A refresh that fails after a good snapshot closes the gate and hides
    /// the last-good verdict: the panel must not keep displaying the old
    /// snapshot as if it were current.
    func testFailedRefreshHidesLastGoodBehindTheGate() async throws {
        let cli = runner(status: .success(brokenStatus), disks: .success(brokenDisks))
        let app = await AppState.started(runner: cli)
        XCTAssertEqual(app.phase, .ready)
        XCTAssertEqual(app.refreshCount, 1)
        let freshLabels = try panelLabels(app)
        XCTAssertTrue(freshLabels.contains { $0.contains("2 broken links") },
                      "sanity: the current verdict renders while ready: \(freshLabels)")

        // The next refresh fails; the store keeps the last-good snapshot
        // (documented behavior) but the phase leaves ready.
        cli.responses["status"] = .failure(ContractError.cliFailed(exitCode: 1, stderr: "registry unreadable"))
        await app.refresh()
        guard case .failed = app.phase else {
            return XCTFail("expected failed phase, got \(app.phase)")
        }
        XCTAssertNotNil(app.status, "the last-good snapshot is kept in the store")
        XCTAssertEqual(app.refreshCount, 1, "a failed refresh publishes nothing")

        let labels = try panelLabels(app)
        XCTAssertTrue(labels.contains { $0.contains("Bundled CLI unavailable") },
                      "the failure gate is shown: \(labels)")
        assertHidden(labels, ["broken", "healthy", "1 disk", "tracked links", "Open Manager"],
                     context: "failed refresh with last-good")
    }

    // MARK: - handshake retry

    /// From the closed gate, a retry that fails again (here: a contract
    /// mismatch) keeps the stale data hidden; a retry that succeeds
    /// refetches and renders the fresh snapshot — the old verdict is
    /// replaced, never resurrected.
    func testRetryKeepsStaleDataHiddenUntilARefetchedSnapshotArrives() async throws {
        let cli = runner(status: .success(brokenStatus), disks: .success(brokenDisks))
        let app = await AppState.started(runner: cli)
        XCTAssertEqual(app.refreshCount, 1)

        // First failure: status breaks, last-good stays in the store.
        cli.responses["status"] = .failure(ContractError.cliFailed(exitCode: 1, stderr: "gone"))
        await app.refresh()
        guard case .failed = app.phase else {
            return XCTFail("expected failed phase, got \(app.phase)")
        }

        // Retry into a contract mismatch: still gated, still no stale data.
        cli.responses["version"] = .success(Data(Self.mismatchJSON.utf8))
        cli.responses["status"] = .success(brokenStatus)
        await app.retryHandshake()
        XCTAssertEqual(app.phase, .contractMismatch(expected: 1, received: 2))
        let mismatchLabels = try panelLabels(app)
        XCTAssertTrue(mismatchLabels.contains { $0.contains("Contract version mismatch") },
                      "the mismatch gate is shown: \(mismatchLabels)")
        assertHidden(mismatchLabels, ["broken", "healthy", "1 disk", "tracked links"],
                     context: "retry into mismatch")

        // Recovery: a healthy CLI whose snapshot differs from the stale
        // one. The render must show the fresh answer, and the runner must
        // have been consulted again (version, status, disks).
        cli.responses["version"] = .success(Data(Self.versionJSON.utf8))
        cli.responses["status"] = .success(statusEnvelope([
            entryJSON(11, "ok"), entryJSON(12, "ok"), entryJSON(13, "ok"),
        ], ok: 3, offline: 0, bs: 0, be: 0, bb: 0))
        await app.retryHandshake()
        XCTAssertEqual(app.phase, .ready)
        XCTAssertEqual(app.refreshCount, 2, "recovery refetches; it does not resurrect")
        XCTAssertEqual(cli.calls.map { $0.first }.suffix(4), ["version", "status", "disks", "presets"],
                       "recovery runs the full handshake + refresh")

        let recoveredLabels = try panelLabels(app)
        XCTAssertTrue(recoveredLabels.contains { $0.contains("All 3 links healthy") },
                      "the fresh snapshot renders after recovery: \(recoveredLabels)")
        assertHidden(recoveredLabels, ["2 broken links"], context: "recovered panel")
    }

    // MARK: - empty registry versus unknown

    /// A decoded empty registry keeps its own truthful copy — "0 links"
    /// healthy and the no-disk line without a link count. This test and
    /// testNilStatusRendersOnlyTheUnknownGate together pin the boundary:
    /// exactly one of the two copies is on screen in each state.
    func testEmptyRegistryRendersItsOwnCopyNeverTheUnknownGate() async throws {
        let app = await AppState.started(runner: runner(status: .success(emptyStatus),
                                                  disks: .success(emptyDisks)))
        XCTAssertEqual(app.phase, .ready)

        let labels = try panelLabels(app)
        XCTAssertTrue(labels.contains { $0.contains("All 0 links healthy") },
                      "a decoded empty registry reads as empty, not unknown: \(labels)")
        XCTAssertTrue(labels.contains { $0.contains("No external disks mounted") },
                      "the no-disk line stays in place: \(labels)")
        XCTAssertFalse(labels.contains { $0.contains("Checking bundled CLI") },
                       "a ready panel never shows the unknown gate: \(labels)")

        let volumeLabel = labels.first { $0.contains("No external disks mounted") }
        XCTAssertEqual(volumeLabel, "No external disks mounted",
                       "an empty registry adds no link count to the no-disk line")
    }

    // MARK: - accessibility text

    /// The no-disk line's accessibility text names both facts: no mounted
    /// disks and how many links stay tracked (the links survive asleep).
    func testNoDiskAccessibilityTextNamesLinksAndAbsence() async throws {
        let status = statusEnvelope([
            entryJSON(21, "ok"), entryJSON(22, "ok"), entryJSON(23, "ok"),
        ], ok: 3, offline: 0, bs: 0, be: 0, bb: 0)
        let app = await AppState.started(runner: runner(status: .success(status),
                                                  disks: .success(emptyDisks)))
        XCTAssertEqual(app.phase, .ready)

        let labels = try panelLabels(app)
        XCTAssertEqual(labels.first { $0.contains("No external disks mounted") },
                       "No external disks mounted, 3 tracked links",
                       "the volume line reads as one combined sentence: \(labels)")
    }
}
