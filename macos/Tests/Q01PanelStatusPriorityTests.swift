import AppKit
import SwiftUI
import XCTest
@testable import Extmover

/// Q01 — the compact panel must prioritize actionable status: one concise
/// attention message (the verdict) before the secondary volume information,
/// in every ready state — including the state where the CLI reports no
/// external disks, which previously hid the volume line entirely. The
/// assertions walk the rendered panel's accessibility tree in visual order,
/// so ordering, presence and the keyboard-reachable footer are all checked
/// against what a user (or VoiceOver) actually sees.
@MainActor
final class Q01PanelStatusPriorityTests: XCTestCase {
    private let versionJSON = """
    {"v":1,"cmd":"version","generated_at":"2026-10-01T10:00:00Z","cli_version":"q01","go_version":"go1.26.6","arch":"arm64","build_commit":"6dce90d"}
    """

    private let mismatchJSON = """
    {"v":2,"cmd":"version","generated_at":"2026-10-01T10:00:00Z","cli_version":"q01","go_version":"go1.26.6","arch":"arm64","build_commit":"6dce90d"}
    """

    // MARK: - Deterministic v1 fixtures (synthetic; no real registry or disk)

    private func statusEnvelope(_ entries: [[String: Any]], ok: Int, offline: Int,
                                bs: Int, be: Int, bb: Int) -> Data {
        let summary: [String: Any] = ["total": entries.count, "ok": ok, "offline": offline,
                                      "broken_symlink": bs, "broken_external": be, "broken_both": bb]
        let obj: [String: Any] = ["v": 1, "cmd": "status", "generated_at": "2026-10-01T10:00:00Z",
                                  "entries": entries, "summary": summary]
        return try! JSONSerialization.data(withJSONObject: obj)
    }

    private func disksEnvelope(_ disks: [[String: Any]]) -> Data {
        let obj: [String: Any] = ["v": 1, "cmd": "disks", "generated_at": "2026-10-01T10:00:00Z",
                                  "disks": disks]
        return try! JSONSerialization.data(withJSONObject: obj)
    }

    private func entryJSON(_ id: Int, _ status: String, disk: String, uuid: String,
                           mounted: Bool) -> [String: Any] {
        var e: [String: Any] = [
            "id": String(format: "01Q01SCN%022d", id),
            "status": status,
            "source": "/Users/demo/src/Item\(id)",
            "source_kind": "symlink",
            "external_path": "/Volumes/\(disk)/Item\(id)",
            "read_target": status == "broken_symlink" ? "" : "/Volumes/\(disk)/Item\(id)",
            "disk_uuid": uuid,
            "disk_name": disk,
            "disk_mounted": mounted,
            "recorded_size_bytes": 4096,
            "moved_at": "2026-09-01T12:00:00Z",
            "imported": false,
            "checked_at": "2026-10-01T10:00:00Z",
            "repair_safe": status == "ok",
            "restore_safe": false,
        ]
        if mounted { e["disk_mount_point"] = "/Volumes/\(disk)" }
        return e
    }

    private let mounted = (uuid: "uuid-backup-disk-a", name: "Backup SSD")
    private let asleep = (uuid: "uuid-gone-disk-b", name: "Gone Disk")

    private var diskACapacity: [[String: Any]] {
        [["uuid": mounted.uuid, "name": mounted.name, "mount_point": "/Volumes/Backup SSD",
          "free_bytes": 5_000_000_000, "total_bytes": 10_000_000_000]]
    }

    /// The named scenario matrix, all as deterministic embedded fixtures.
    private var scenarios: [String: (status: Data, disks: Data)] {
        let healthyEntries = (1...3).map {
            entryJSON($0, "ok", disk: mounted.name, uuid: mounted.uuid, mounted: true)
        }
        let mountedOK = { (id: Int) in
            self.entryJSON(id, "ok", disk: self.mounted.name, uuid: self.mounted.uuid, mounted: true)
        }
        let sleepingOnB = { (id: Int) in
            self.entryJSON(id, "offline", disk: self.asleep.name, uuid: self.asleep.uuid, mounted: false)
        }
        return [
            "healthy": (
                statusEnvelope(healthyEntries, ok: 3, offline: 0, bs: 0, be: 0, bb: 0),
                disksEnvelope(diskACapacity)),
            "sleeping": (
                statusEnvelope([mountedOK(1), mountedOK(2), sleepingOnB(3), sleepingOnB(4), sleepingOnB(5)],
                               ok: 2, offline: 3, bs: 0, be: 0, bb: 0),
                disksEnvelope(diskACapacity)),
            "broken": (
                statusEnvelope([mountedOK(1), mountedOK(2),
                                entryJSON(3, "broken_symlink", disk: mounted.name, uuid: mounted.uuid, mounted: true),
                                entryJSON(4, "broken_external", disk: mounted.name, uuid: mounted.uuid, mounted: true),
                                sleepingOnB(5)],
                               ok: 2, offline: 1, bs: 1, be: 1, bb: 0),
                disksEnvelope(diskACapacity)),
            "nodisks": (
                statusEnvelope(healthyEntries, ok: 3, offline: 0, bs: 0, be: 0, bb: 0),
                disksEnvelope([])),
            "wide": (
                statusEnvelope((1...99).map(mountedOK)
                               + (100...133).map(sleepingOnB)
                               + (134...145).map { entryJSON($0, "broken_symlink", disk: mounted.name, uuid: mounted.uuid, mounted: true) },
                               ok: 99, offline: 34, bs: 12, be: 0, bb: 0),
                disksEnvelope(diskACapacity + [
                    ["uuid": "uuid-c", "name": "A Very Long External Volume Name Indeed",
                     "mount_point": "/Volumes/Long", "free_bytes": 1, "total_bytes": 2],
                    ["uuid": "uuid-d", "name": "Third", "mount_point": "/Volumes/Third",
                     "free_bytes": 1, "total_bytes": 2],
                ])),
            // A mounted disk with no tracked links keeps its populated
            // "0 tracked links" copy — only the no-disk state rewords.
            "mountednolinks": (
                statusEnvelope([], ok: 0, offline: 0, bs: 0, be: 0, bb: 0),
                disksEnvelope(diskACapacity)),
            "empty": (
                statusEnvelope([], ok: 0, offline: 0, bs: 0, be: 0, bb: 0),
                disksEnvelope([])),
        ]
    }

    private func startedApp(status: Data, disks: Data, version: Data? = nil) async -> AppState {
        let runner = FakeCLIRunner(responses: [
            "version": .success(version ?? Data(versionJSON.utf8)),
            "status": .success(status),
            "disks": .success(disks),
        ])
        return await AppState.started(runner: runner)
    }

    // MARK: - Rendered-order lens

    /// Renders the panel at its compact width and returns the accessibility
    /// labels of every element in visual (depth-first) order.
    private func panelLabels(_ app: AppState) throws -> [String] {
        try labelsOf(PanelView().environmentObject(app).environment(\.colorScheme, .light))
    }

    private func labelsOf(_ rootView: some View) throws -> [String] {
        let hosting = NSHostingView(rootView: rootView)
        hosting.frame = NSRect(x: 0, y: 0, width: 372, height: 480)
        let window = NSWindow(contentRect: hosting.frame,
                              styleMask: [.titled, .closable, .miniaturizable],
                              backing: .buffered, defer: false)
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
            }
        }
        for child in roots {
            walk(child as AnyObject)
        }
        return labels
    }

    // MARK: - Scenario matrix

    /// Every ready scenario reads the same way: the concise attention
    /// verdict first, the secondary volume information after it, and the
    /// keyboard-reachable Open Manager footer last. Since the disk-card
    /// redesign (cab1f32) the volume information is one card per mounted
    /// disk, each reading "name: X% free, N links"; the expectations below
    /// match those card labels exactly and still pin the ordering — every
    /// card must follow the verdict.
    func testEveryReadyScenarioLeadsWithAttentionBeforeVolumeInformation() async throws {
        let expectations: [String: (verdict: String, volume: [String])] = [
            "healthy": ("All 3 links healthy", ["Backup SSD: 50% free, 3 links"]),
            "sleeping": ("5 links healthy, 3 sleeping entries", ["Backup SSD: 50% free, 2 links"]),
            "broken": ("2 broken links", ["Backup SSD: 50% free, 4 links"]),
            "wide": ("12 broken links · 34 sleeping", [
                "Backup SSD: 50% free, 111 links",
                "A Very Long External Volume Name Indeed: 50% free, 0 links",
                "Third: 50% free, 0 links",
            ]),
            "mountednolinks": ("All 0 links healthy", ["Backup SSD: 50% free, 0 links"]),
        ]
        for (name, pair) in scenarios.sorted(by: { $0.key < $1.key })
        where expectations[name] != nil {
            let expected = expectations[name]!
            let app = await startedApp(status: pair.status, disks: pair.disks)
            XCTAssertEqual(app.phase, .ready, "\(name): scenario must reach ready")
            capturePNG(app, name: name)

            let labels = try panelLabels(app)
            guard let verdictIndex = labels.firstIndex(where: { $0.contains(expected.verdict) }) else {
                XCTFail("\(name): verdict '\(expected.verdict)' missing from \(labels)")
                continue
            }
            for volumeText in expected.volume {
                guard let volumeIndex = labels.firstIndex(where: { $0.contains(volumeText) }) else {
                    XCTFail("\(name): volume text '\(volumeText)' missing from \(labels)")
                    continue
                }
                XCTAssertGreaterThan(volumeIndex, verdictIndex,
                                     "\(name): volume information must follow the attention verdict")
            }
            XCTAssertNil(labels.first(where: { $0.contains("No external disks mounted") }),
                         "\(name): no-data copy must not appear while disks are reported")
            try assertFooterReachable(labels, scenario: name)
        }
    }

    /// The broken scenario carries the actionable state in the verdict the
    /// user reads first; sleeping alone never claims attention.
    func testBrokenLeadsAndSleepingStaysQuiet() async throws {
        let broken = await startedApp(status: scenarios["broken"]!.status,
                                disks: scenarios["broken"]!.disks)
        XCTAssertTrue(broken.needsAttention)
        XCTAssertFalse(broken.onlySleeping)

        let sleeping = await startedApp(status: scenarios["sleeping"]!.status,
                                  disks: scenarios["sleeping"]!.disks)
        XCTAssertFalse(sleeping.needsAttention, "sleeping is not attention by definition")
        XCTAssertTrue(sleeping.onlySleeping)
    }

    /// No disk data (every disk asleep or none attached) keeps the volume
    /// slot in place with one concise truthful line — it never silently
    /// vanishes from the compact summary.
    func testNoDiskDataKeepsOneConciseVolumeLine() async throws {
        for name in ["nodisks", "empty"] {
            let pair = scenarios[name]!
            let app = await startedApp(status: pair.status, disks: pair.disks)
            XCTAssertEqual(app.phase, .ready, "\(name): scenario must reach ready")
            capturePNG(app, name: name)

            let labels = try panelLabels(app)
            guard let line = labels.firstIndex(where: { $0.contains("No external disks mounted") }) else {
                XCTFail("\(name): concise no-data volume line missing from \(labels)")
                continue
            }
            guard let verdict = labels.firstIndex(where: { $0.contains("healthy") }) else {
                XCTFail("\(name): verdict missing from \(labels)")
                continue
            }
            XCTAssertGreaterThan(line, verdict, "\(name): volume line follows the verdict")
            if name == "nodisks" {
                let volumeLabel = labels[line]
                XCTAssertTrue(volumeLabel.contains("3 tracked links"),
                              "\(name): tracked links stay visible while no disk is mounted: '\(volumeLabel)'")
            }
            try assertFooterReachable(labels, scenario: name)
        }
    }

    /// Refresh pending: a refresh never blanks the compact summary — the
    /// last snapshot stays on screen with its verdict and volume line.
    func testRefreshPendingKeepsLastSnapshotReadable() async throws {
        let pair = scenarios["broken"]!
        let app = await startedApp(status: pair.status, disks: pair.disks)
        await app.refresh()
        XCTAssertEqual(app.refreshCount, 2, "the explicit second refresh completes")
        XCTAssertFalse(app.isRefreshing)
        let labels = try panelLabels(app)
        XCTAssertTrue(labels.contains { $0.contains("2 broken links") },
                      "the attention verdict survives a refresh: \(labels)")
    }

    /// Fail-closed: without a passed handshake only the gate card is shown —
    /// no verdict, no volume line, no footer.
    func testGateCardReplacesDataWhenContractMismatches() async throws {
        let app = await startedApp(status: scenarios["healthy"]!.status,
                             disks: scenarios["healthy"]!.disks,
                             version: Data(mismatchJSON.utf8))
        guard case .contractMismatch = app.phase else {
            return XCTFail("expected contractMismatch, got \(app.phase)")
        }
        capturePNG(app, name: "gate-mismatch")
        let labels = try panelLabels(app)
        XCTAssertTrue(labels.contains { $0.contains("Contract version mismatch") },
                      "the gate card is shown: \(labels)")
        XCTAssertFalse(labels.contains { $0.contains("% free") },
                       "no volume information while gated")
        XCTAssertFalse(labels.contains { $0.contains("healthy") }, "no verdict while gated")
    }

    /// Keyboard: Open Manager is a real footer button in every ready render
    /// (the ⌘O shortcut is declared on it; the action wiring is covered by
    /// LifecycleTests.testPopoverOpenManagerActionCallsOpenerOnceAndClosesPopover).
    private func assertFooterReachable(_ labels: [String], scenario: String) throws {
        XCTAssertTrue(labels.contains("Open Manager"), "\(scenario): Open Manager reachable")
        XCTAssertTrue(labels.contains("Quit"), "\(scenario): Quit reachable")
    }

    // MARK: - Temporary diagnostic renders (outside the repository)

    /// When EXTMOVER_Q01_CAPTURE_DIR is set, writes the scenario's rendered
    /// panel PNG there for shift evidence; a no-op otherwise, so the test
    /// stays deterministic in CI.
    private func capturePNG(_ app: AppState, name: String) {
        guard let dir = ProcessInfo.processInfo.environment["EXTMOVER_Q01_CAPTURE_DIR"] else { return }
        let view = PanelView().environmentObject(app)
            .environment(\.colorScheme, .light)
            .background(Color.white)
        let renderer = ImageRenderer(content: view)
        renderer.scale = 2
        guard let image = renderer.nsImage,
              let tiff = image.tiffRepresentation,
              let rep = NSBitmapImageRep(data: tiff),
              let png = rep.representation(using: .png, properties: [:]) else { return }
        let url = URL(fileURLWithPath: dir, isDirectory: true)
            .appendingPathComponent("panel-\(name).png")
        try? png.write(to: url)
    }
}
