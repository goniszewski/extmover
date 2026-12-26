import AppKit
import SwiftUI
import XCTest
@testable import Extmover

/// Q03 — the manager's entry rows must keep long source/target paths readable
/// without forcing every row taller. A long source path currently wraps the
/// monospaced line across as many lines as it needs, so one deeply nested
/// entry can dwarf its neighbours; a long target path eats the caption's two
/// lines and hides the trailing disk/date metadata behind path text. The
/// assertions compare a long same-prefix fixture against an otherwise
/// identical short-path fixture: after the fix both rows render with the
/// same bounded line structure, while accessibility and the filter header
/// keep the full identities.
///
/// Named scenarios, all as deterministic synthetic fixtures (FakeCLIRunner
/// never spawns anything): long same-prefix paths, one broken row, narrow
/// manager (620 pt, the window's declared minimum), the count header, the
/// keyboard-reachable row toggle, and no move/restore/repair command ever
/// issued.
@MainActor
final class Q03ManagerPathReadabilityTests: XCTestCase {
    // MARK: - Deterministic v1 fixtures (synthetic; no real registry or disk)

    private let disk = (uuid: "uuid-q03-wanderlust", name: "Wanderlust")

    /// A path long enough that, unbounded, the monospaced row line wraps to
    /// well over ten lines at the manager's minimum width — and, once
    /// bounded, truncates in the middle so the head and the distinguishing
    /// file name both stay visible. Both fixtures share the prefix and
    /// differ only at the tail.
    private var longSourceAlpha: String {
        "/Users/demo/src/" + String(repeating: "containerized-media-library-segment/", count: 20)
            + "bundle/Data/Deep/Nested/Tree/alpha-source-name.ext"
    }

    private var longSourceBeta: String {
        "/Users/demo/src/" + String(repeating: "containerized-media-library-segment/", count: 20)
            + "bundle/Data/Deep/Nested/Tree/beta-source-name.ext"
    }

    private var longTargetAlpha: String {
        "/Volumes/Wanderlust/" + String(repeating: "photo-archive-year-segment/", count: 18)
            + "alpha-copy.ext"
    }

    private var longTargetBeta: String {
        "/Volumes/Wanderlust/" + String(repeating: "photo-archive-year-segment/", count: 18)
            + "beta-copy.ext"
    }

    /// Short fixtures are calibrated to the same bounded line structure the
    /// fix gives long paths: a one-line source and a two-line caption — so
    /// the height pair differs only in the source's line count.
    private let shortSourceAlpha = "/Users/demo/src/Alpha/alpha-source-name.ext"
    private let shortSourceBeta = "/Users/demo/src/Beta/beta-source-name.ext"
    private var shortTargetAlpha: String {
        "/Volumes/Wanderlust/" + String(repeating: "photo-archive-year-segment/", count: 7)
            + "alpha-copy.ext"
    }
    private var shortTargetBeta: String {
        "/Volumes/Wanderlust/" + String(repeating: "photo-archive-year-segment/", count: 7)
            + "beta-copy.ext"
    }

    private func entryJSON(id: String, status: String, source: String,
                           externalPath: String, warnings: [String]) -> [String: Any] {
        var e: [String: Any] = [
            "id": id,
            "status": status,
            "source": source,
            "source_kind": "symlink",
            "external_path": externalPath,
            "read_target": status == "broken_symlink" ? "" : externalPath,
            "disk_uuid": disk.uuid,
            "disk_name": disk.name,
            "disk_mounted": true,
            "disk_mount_point": "/Volumes/\(disk.name)",
            "recorded_size_bytes": 4_194_304,
            "moved_at": "2026-09-21T09:30:00Z",
            "imported": false,
            "checked_at": "2026-10-03T20:00:00Z",
            "repair_safe": status == "ok",
            "restore_safe": true,
        ]
        if !warnings.isEmpty { e["warnings"] = warnings }
        return e
    }

    private let sleptWarning = "Disk slept during the last move; the copy could not be re-checked."

    private func statusEnvelope(_ entries: [[String: Any]], ok: Int, bs: Int) -> Data {
        let summary: [String: Any] = ["total": entries.count, "ok": ok, "offline": 0,
                                      "broken_symlink": bs, "broken_external": 0, "broken_both": 0]
        let obj: [String: Any] = ["v": 1, "cmd": "status", "generated_at": "2026-10-03T20:00:00Z",
                                  "entries": entries, "summary": summary]
        return try! JSONSerialization.data(withJSONObject: obj)
    }

    private func entries(_ status: String, alpha: String, beta: String,
                         targetAlpha: String, targetBeta: String) -> Data {
        let warning = status == "ok" ? [] : [sleptWarning]
        let list = [
            entryJSON(id: "01Q03SCN\(status)000000000000000001", status: status,
                      source: alpha, externalPath: targetAlpha, warnings: warning),
            entryJSON(id: "01Q03SCN\(status)000000000000000002", status: status,
                      source: beta, externalPath: targetBeta, warnings: warning),
        ]
        return statusEnvelope(list, ok: status == "ok" ? 2 : 0, bs: status == "ok" ? 0 : 2)
    }

    private var shortOK: Data { entries("ok", alpha: shortSourceAlpha, beta: shortSourceBeta,
                                        targetAlpha: shortTargetAlpha, targetBeta: shortTargetBeta) }
    private var longOK: Data { entries("ok", alpha: longSourceAlpha, beta: longSourceBeta,
                                       targetAlpha: longTargetAlpha, targetBeta: longTargetBeta) }
    private var shortBroken: Data { entries("broken_symlink", alpha: shortSourceAlpha, beta: shortSourceBeta,
                                            targetAlpha: shortTargetAlpha, targetBeta: shortTargetBeta) }
    private var longBroken: Data { entries("broken_symlink", alpha: longSourceAlpha, beta: longSourceBeta,
                                           targetAlpha: longTargetAlpha, targetBeta: longTargetBeta) }

    private let versionJSON = """
    {"v":1,"cmd":"version","generated_at":"2026-10-03T20:00:00Z","cli_version":"q03","go_version":"go1.26.6","arch":"arm64","build_commit":"7ff6b83"}
    """

    private func startedApp(status: Data) async -> (app: AppState, runner: FakeCLIRunner) {
        let runner = FakeCLIRunner(responses: [
            "version": .success(Data(versionJSON.utf8)),
            "status": .success(status),
            "disks": .success(Data("{\"v\":1,\"cmd\":\"disks\",\"generated_at\":\"2026-10-03T20:00:00Z\",\"disks\":[]}".utf8)),
        ])
        return (await AppState.started(runner: runner), runner)
    }

    // MARK: - Rendered-height lens

    /// The manager rendered at its declared minimum width (the narrow
    /// scenario), un-wrapped like the debug capture, and its natural height
    /// in points. Bounded rows make this height identical for the short and
    /// the long fixture; unbounded wrapping makes the long fixture taller.
    private func renderedManagerHeight(status: Data) async -> CGFloat {
        let (app, _) = await startedApp(status: status)
        XCTAssertEqual(app.phase, .ready)
        return renderedHeight(of: app)
    }

    private func renderedHeight(of app: AppState) -> CGFloat {
        let view = ManagerView(wrapsInScrollView: false)
            .environmentObject(app)
            .environment(\.colorScheme, .light)
            .frame(width: 620)
            .background(Color.white)
        let renderer = ImageRenderer(content: view)
        renderer.scale = 2
        guard let image = renderer.nsImage else {
            XCTFail("the manager did not render off-screen")
            return 0
        }
        return image.size.height
    }

    /// The regression: a long same-prefix path must not render the row (and
    /// with it the whole manager) taller than an otherwise identical
    /// short-path entry. Fails while the source line wraps unbounded.
    func testLongPathRowsRenderNoTallerThanShortPathRows() async {
        let short = await renderedManagerHeight(status: shortOK)
        let long = await renderedManagerHeight(status: longOK)
        XCTAssertGreaterThan(short, 0)
        XCTAssertEqual(long, short, accuracy: 1.0,
                       "a long source path must not make the manager taller; got long \(long) vs short \(short)")
    }

    /// The same bounded-height property for a broken row with a warning
    /// line: the warning stays visible and the path stays bounded.
    func testBrokenLongPathRowStaysAsShortAsBrokenShortPathRow() async {
        let short = await renderedManagerHeight(status: shortBroken)
        let long = await renderedManagerHeight(status: longBroken)
        XCTAssertGreaterThan(short, 0)
        XCTAssertEqual(long, short, accuracy: 1.0,
                       "a broken row's long path must not make the manager taller; got long \(long) vs short \(short)")
    }

    // MARK: - Rendered-order lens (accessibility)

    /// The manager's accessibility elements in visual (depth-first) order —
    /// label plus the live node — rendered un-wrapped so scroll position can
    /// never hide a row.
    private func managerElements(_ app: AppState) throws -> [(label: String, node: AnyObject)] {
        let hosting = NSHostingView(rootView: ManagerView(wrapsInScrollView: false)
            .environmentObject(app)
            .environment(\.colorScheme, .light))
        hosting.frame = NSRect(x: 0, y: 0, width: 620, height: 2000)
        let window = NSWindow(contentRect: hosting.frame,
                              styleMask: [.titled, .closable, .miniaturizable],
                              backing: .buffered, defer: false)
        window.contentView = hosting
        NSApp.activate(ignoringOtherApps: true)
        window.makeKeyAndOrderFront(nil)
        defer { window.orderOut(nil) }
        hosting.layoutSubtreeIfNeeded()

        var roots: [Any] = []
        for _ in 0..<40 {
            RunLoop.main.run(until: Date().addingTimeInterval(0.05))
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
        for child in roots {
            walk(child as AnyObject)
        }
        return elements
    }

    /// Identity and filter counts survive the compact presentation: the
    /// combined row element keeps the full source and the full target path
    /// (so VoiceOver and the filter lens see what the row visually
    /// truncates), and the "N of M shown" header keeps its exact counts.
    func testRowsKeepFullSourceAndTargetIdentityAndHeaderCounts() async throws {
        let (app, _) = await startedApp(status: longOK)
        let elements = try managerElements(app)

        for (source, target) in [(longSourceAlpha, longTargetAlpha), (longSourceBeta, longTargetBeta)] {
            guard let row = elements.first(where: { $0.label.contains(source) }) else {
                return XCTFail("row for \(source) missing from \(elements.map(\.label))")
            }
            XCTAssertTrue(row.label.contains(target),
                          "row must keep the full target path in accessibility: \(row.label)")
            XCTAssertTrue(row.label.contains("alpha-source-name.ext") || row.label.contains("beta-source-name.ext"),
                          "row must name its entry: \(row.label)")
        }
        // The count header is the SectionHeader added in the cab1f32
        // redesign: its accessibility label reads "Links: N of M · bytes".
        // The byte total is locale-formatted, so the exact-count assertion
        // pins the stable "N of M" part.
        XCTAssertTrue(elements.contains { $0.label.contains("Links: 2 of 2") },
                      "count header keeps exact counts: \(elements.map(\.label))")
    }

    /// The row is a keyboard-reachable toggle: activating the entry's
    /// accessibility element (what full-keyboard-access and VoiceOver use)
    /// selects it, the diagnostics detail opens under the chosen row, and a
    /// second activation clears the selection. No move/restore/repair
    /// command is ever issued.
    func testRowToggleIsExposedAndDetailFollowsSelection() async throws {
        let (app, runner) = await startedApp(status: longOK)
        let press = NSSelectorFromString("accessibilityPerformPress")
        let alpha = try XCTUnwrap(app.status?.entries.first { $0.source == longSourceAlpha })

        var elements = try managerElements(app)
        let alphaElement = try XCTUnwrap(elements.first { $0.label.contains(longSourceAlpha) },
                                         "row missing: \(elements.map(\.label))")
        XCTAssertTrue(alphaElement.node.responds(to: press),
                      "the row element must support the press action")
        alphaElement.node.perform(press)
        RunLoop.main.run(until: Date().addingTimeInterval(0.2))
        XCTAssertEqual(app.selectedEntryID, alpha.id,
                       "activating the row through accessibility must select it")

        elements = try managerElements(app)
        guard let rowIndex = elements.firstIndex(where: { $0.label.contains(longSourceAlpha) }),
              let detailIndex = elements.firstIndex(where: { $0.label.contains("Diagnostics for alpha-source-name.ext") }) else {
            return XCTFail("detail did not open for the selected row: \(elements.map(\.label))")
        }
        XCTAssertGreaterThan(detailIndex, rowIndex, "the detail rides under its entry")

        let alphaAgain = try XCTUnwrap(elements.first { $0.label.contains(longSourceAlpha) })
        alphaAgain.node.perform(press)
        RunLoop.main.run(until: Date().addingTimeInterval(0.2))
        XCTAssertNil(app.selectedEntryID, "a second activation clears the selection")

        elements = try managerElements(app)
        XCTAssertFalse(elements.contains { $0.label.contains("Diagnostics for alpha-source-name.ext") },
                       "clearing the selection closes the detail: \(elements.map(\.label))")

        let issued = Set(runner.calls.compactMap(\.first))
        XCTAssertEqual(issued, ["version", "status", "disks", "presets"],
                       "no move/restore/repair may run: \(issued)")
    }

    /// The broken row's warning stays part of the row's accessibility so a
    /// sleeping-disk caveat is never lost to truncation.
    func testBrokenRowKeepsItsWarningReadable() async throws {
        let (app, _) = await startedApp(status: longBroken)
        let elements = try managerElements(app)
        XCTAssertTrue(elements.contains { $0.label.contains("Link broken") },
                      "the broken chip's word is exposed: \(elements.map(\.label))")
        XCTAssertTrue(elements.contains { $0.label.contains(sleptWarning) },
                      "the warning text is exposed: \(elements.map(\.label))")
    }

    // MARK: - Temporary diagnostic renders (outside the repository)

    /// When EXTMOVER_Q03_CAPTURE_DIR is set, writes the scenario's rendered
    /// manager PNG there for shift evidence; a no-op otherwise, so the test
    /// stays deterministic without it.
    func captureManagerPNG(status: Data, name: String, selectFirst: Bool = false) async {
        guard let dir = ProcessInfo.processInfo.environment["EXTMOVER_Q03_CAPTURE_DIR"] else { return }
        let (app, _) = await startedApp(status: status)
        if selectFirst, let entry = app.status?.entries.first {
            app.selectEntry(entry)
        }
        let view = ManagerView(wrapsInScrollView: false)
            .environmentObject(app)
            .environment(\.colorScheme, .light)
            .frame(width: 620)
            .background(Color.white)
        let renderer = ImageRenderer(content: view)
        renderer.scale = 2
        guard let image = renderer.nsImage,
              let tiff = image.tiffRepresentation,
              let rep = NSBitmapImageRep(data: tiff),
              let png = rep.representation(using: .png, properties: [:]) else { return }
        let url = URL(fileURLWithPath: dir, isDirectory: true)
            .appendingPathComponent("manager-\(name).png")
        try? png.write(to: url)
    }

    /// Captures land only when the environment asks for them; the render
    /// assertions above carry the deterministic verdicts.
    func testCaptureScenarioRenders() async {
        guard ProcessInfo.processInfo.environment["EXTMOVER_Q03_CAPTURE_DIR"] != nil else { return }
        await captureManagerPNG(status: shortOK, name: "short")
        await captureManagerPNG(status: longOK, name: "long")
        await captureManagerPNG(status: longBroken, name: "broken-long")
        await captureManagerPNG(status: longOK, name: "long-detail", selectFirst: true)
    }
}
