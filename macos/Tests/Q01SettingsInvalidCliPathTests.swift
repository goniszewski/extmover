import AppKit
import SwiftUI
import XCTest
@testable import Extmover

/// Q01 — Settings must make an invalid or missing bundled-CLI path truthful
/// and recoverable: after the handshake has answered, the CLI version row
/// must never claim the app is still "checking…", the effective CLI path is
/// named, and a broken `cliPathOverride` gets one concise, actionable card
/// whose single action restores the bundled CLI. The override key and its
/// empty-means-bundled meaning are the pre-existing configuration contract
/// (read by `ProcessCLIRunner.bundled()`); the pane only reads or clears it.
/// The scenario matrix — absent path, nonexecutable path, valid path,
/// validation failure, reopen after clearing — runs against owned temporary
/// fixtures and the rendered accessibility tree at the pane's fixed 460 pt
/// width, so it checks what a user (or VoiceOver) actually sees.
@MainActor
final class Q01SettingsInvalidCliPathTests: XCTestCase {

    private var root: URL!

    override func setUpWithError() throws {
        root = FileManager.default.temporaryDirectory
            .appendingPathComponent("q01-cli-path-\(UUID().uuidString)", isDirectory: true)
        try FileManager.default.createDirectory(at: root, withIntermediateDirectories: true)
    }

    override func tearDownWithError() throws {
        // Guard-safe removal of the owned fixture, file by file; the known
        // shape is one level of files plus a `cli` subdirectory.
        guard let root else { return }
        for name in (try? FileManager.default.contentsOfDirectory(atPath: root.path)) ?? [] {
            let child = root.appendingPathComponent(name)
            var isDirectory: ObjCBool = false
            if FileManager.default.fileExists(atPath: child.path, isDirectory: &isDirectory),
               isDirectory.boolValue {
                for nested in (try? FileManager.default.contentsOfDirectory(atPath: child.path)) ?? [] {
                    try? FileManager.default.removeItem(at: child.appendingPathComponent(nested))
                }
            }
            try? FileManager.default.removeItem(at: child)
        }
        try? FileManager.default.removeItem(at: root)
    }

    // MARK: - Deterministic v1 fixtures (synthetic; no real registry or disk)

    private let versionJSON = """
    {"v":1,"cmd":"version","generated_at":"2026-10-01T10:00:00Z","cli_version":"q01","go_version":"go1.26.6","arch":"arm64","build_commit":"6dce90d"}
    """

    private let healthyStatusJSON = """
    {"v":1,"cmd":"status","generated_at":"2026-10-01T10:00:00Z","entries":[],"summary":{"total":0,"ok":0,"offline":0,"broken_symlink":0,"broken_external":0,"broken_both":0}}
    """

    private let emptyDisksJSON = """
    {"v":1,"cmd":"disks","generated_at":"2026-10-01T10:00:00Z","disks":[]}
    """

    /// Creates an owned fixture file with a chosen executability.
    private func makeFile(_ relative: String, executable: Bool) throws -> URL {
        let url = root.appendingPathComponent(relative)
        try FileManager.default.createDirectory(at: url.deletingLastPathComponent(),
                                                withIntermediateDirectories: true)
        try Data("#!/bin/sh\nexit 0\n".utf8).write(to: url)
        try FileManager.default.setAttributes(
            [.posixPermissions: executable ? 0o755 : 0o644], ofItemAtPath: url.path)
        return url
    }

    private func startedApp(version: Data? = nil) async -> AppState {
        let runner = FakeCLIRunner(responses: [
            "version": .success(version ?? Data(versionJSON.utf8)),
            "status": .success(Data(healthyStatusJSON.utf8)),
            "disks": .success(Data(emptyDisksJSON.utf8)),
        ])
        return await AppState.started(runner: runner)
    }

    private func failedApp() async -> AppState {
        await AppState.started(runner: FakeCLIRunner(responses: [
            "version": .failure(ContractError.binaryNotFound(path: "/missing/cli")),
        ]))
    }

    /// The pane's health in this very host, from real storage (read-only):
    /// full-pane assertions branch on it so the host never needs its
    /// defaults mutated and the test never depends on whether this build
    /// embedded the CLI.
    private var currentHostHealth: CLIPathHealth {
        CLIPathHealth.evaluate(override: UserDefaults.standard.string(forKey: CLIPathHealth.overrideDefaultsKey) ?? "")
    }

    // MARK: - Path health evaluation (owned temporary fixtures)

    func testEvaluateNamesTheTruthAboutEveryPathState() throws {
        let resources = root
        let bundled = try makeFile("cli/extmover", executable: true)

        // Absent path: the bundled CLI is used and named.
        XCTAssertEqual(CLIPathHealth.evaluate(override: "", resourcesURL: resources),
                       .bundled(path: bundled.path))

        // The runner's emptiness rule is plain isEmpty: a whitespace
        // override is a path the runner would try to exec, and the pane
        // agrees with the runner instead of second-guessing it.
        XCTAssertEqual(CLIPathHealth.evaluate(override: "   ", resourcesURL: resources),
                       .overrideMissing(path: "   "))

        // Valid path: an existing executable file.
        let tool = try makeFile("tool", executable: true)
        XCTAssertEqual(CLIPathHealth.evaluate(override: tool.path, resourcesURL: resources),
                       .overrideValid(path: tool.path))

        // Nonexecutable path.
        let flat = try makeFile("flat.txt", executable: false)
        XCTAssertEqual(CLIPathHealth.evaluate(override: flat.path, resourcesURL: resources),
                       .overrideNotExecutable(path: flat.path))

        // A directory is never a usable CLI.
        let folder = root.appendingPathComponent("adir")
        try FileManager.default.createDirectory(at: folder, withIntermediateDirectories: true)
        XCTAssertEqual(CLIPathHealth.evaluate(override: folder.path, resourcesURL: resources),
                       .overrideNotExecutable(path: folder.path))

        // Missing path.
        let missing = root.appendingPathComponent("nowhere")
        XCTAssertEqual(CLIPathHealth.evaluate(override: missing.path, resourcesURL: resources),
                       .overrideMissing(path: missing.path))

        // Absent path with the bundle never assembled (or its CLI missing).
        let emptyResources = root.appendingPathComponent("empty-resources")
        try FileManager.default.createDirectory(at: emptyResources, withIntermediateDirectories: true)
        XCTAssertEqual(CLIPathHealth.evaluate(override: "", resourcesURL: emptyResources),
                       .bundledMissing(path: emptyResources.appendingPathComponent("cli/extmover").path))

        // Absent path with a nonexecutable bundled binary.
        let lameResources = try makeFile("lame-resources/cli/extmover", executable: false)
            .deletingLastPathComponent().deletingLastPathComponent()
        XCTAssertEqual(CLIPathHealth.evaluate(override: "", resourcesURL: lameResources),
                       .bundledMissing(path: lameResources.appendingPathComponent("cli/extmover").path))
    }

    /// The pane may only write the exact key the runner reads.
    func testOverrideKeyMatchesTheStorageTheRunnerReads() {
        XCTAssertEqual(CLIPathHealth.overrideDefaultsKey, "cliPathOverride")
    }

    // MARK: - Rendered-order lens (same technique as Q01PanelStatusPriorityTests)

    /// Renders the pane and returns the accessibility labels and values of
    /// every element in visual (depth-first) order. Values are collected
    /// beside labels because `LabeledContent` may carry the row's meaning
    /// (e.g. a version placeholder) in its value, not its label.
    private func labelsOf(_ rootView: some View) throws -> [String] {
        let hosting = NSHostingView(rootView: rootView)
        hosting.frame = NSRect(x: 0, y: 0, width: 460, height: 640)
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
            XCTFail("the rendered pane never exposed an accessibility tree")
            return []
        }

        func attr(_ node: AnyObject, _ name: String) -> Any? {
            guard node.responds(to: NSSelectorFromString(name)) else { return nil }
            return node.perform(NSSelectorFromString(name))?.takeUnretainedValue()
        }
        var texts: [String] = []
        func walk(_ node: AnyObject) {
            let children = (attr(node, "accessibilityChildren") as? [Any]) ?? []
            for child in children { walk(child as AnyObject) }
            if let label = attr(node, "accessibilityLabel") as? String, !label.isEmpty {
                texts.append(label)
            }
            if let value = attr(node, "accessibilityValue") as? String, !value.isEmpty {
                texts.append(value)
            }
        }
        for child in roots {
            walk(child as AnyObject)
        }
        return texts
    }

    // MARK: - Failed handshake truth (full pane)

    /// The handshake has answered, so Settings must stop showing the
    /// "checking…" placeholder, must state the CLI is unavailable, and must
    /// name the recovery that matches the stored path state.
    func testFailedHandshakePaneIsTruthfulAndNamesTheRecovery() async throws {
        let app = await failedApp()
        guard case .failed = app.phase else {
            return XCTFail("expected a failed handshake, got \(app.phase)")
        }
        let texts = try labelsOf(SettingsView().environmentObject(app))
        XCTAssertFalse(texts.contains { $0.lowercased().contains("checking") },
                       "the handshake already failed; Settings must not claim it is still checking: \(texts)")
        XCTAssertTrue(texts.contains { $0.lowercased().contains("unavailable") },
                      "the version row must state the CLI is unavailable: \(texts)")
        switch currentHostHealth {
        case .bundled:
            XCTAssertTrue(texts.contains { $0.contains("quit and reopen Extmover to apply it") },
                          "a changed CLI path must carry its apply-on-restart guidance: \(texts)")
        case .bundledMissing:
            XCTAssertTrue(texts.contains { $0.contains("Bundled CLI is missing") },
                          "a missing bundled CLI must be named: \(texts)")
        case .overrideValid:
            XCTAssertTrue(texts.contains { $0.contains("Using the CLI path override") },
                          "an active override must be named: \(texts)")
        case .overrideMissing, .overrideNotExecutable:
            XCTAssertTrue(texts.contains { $0.contains("CLI path override is broken") },
                          "a broken override must be named: \(texts)")
        }
        capture(SettingsView().environmentObject(app), name: "pane-failed")
    }

    /// Healthy handshake: the version is named, no placeholder and no
    /// recovery noise clutter the default pane.
    func testReadyPaneNamesTheVersionWithoutPlaceholders() async throws {
        let app = await startedApp()
        XCTAssertEqual(app.phase, .ready)
        let texts = try labelsOf(SettingsView().environmentObject(app))
        XCTAssertTrue(texts.contains { $0.contains("q01") }, "the CLI version is shown: \(texts)")
        XCTAssertFalse(texts.contains { $0.lowercased().contains("checking") },
                       "no checking placeholder after a passed handshake: \(texts)")
        capture(SettingsView().environmentObject(app), name: "pane-ready")
    }

    // MARK: - Broken override card (rendered branches)

    /// A broken override gets one concise card: what is wrong (with the
    /// path), why it matters, and one keyboard-reachable action.
    func testBrokenOverrideRendersOneConciseActionableCard() throws {
        let cases: [(CLIPathHealth, String, String)] = [
            (.overrideMissing(path: "/tmp/q01-gone/cli"), "does not exist", "card-missing"),
            (.overrideNotExecutable(path: "/tmp/q01-flat/notes.txt"), "is not an executable file", "card-notexecutable"),
        ]
        for (health, fragment, name) in cases {
            let texts = try labelsOf(CLIPathSection(health: health,
                                                    phase: .failed("Bundled extmover CLI not found."),
                                                    useBundledCLI: {}))
            XCTAssertTrue(texts.contains { $0.contains("CLI path override is broken") },
                          "\(name): \(texts)")
            XCTAssertTrue(texts.contains { $0.contains(fragment) },
                          "\(name): the concrete problem is named: \(texts)")
            XCTAssertTrue(texts.contains { $0.contains("every CLI check fails") },
                          "\(name): the consequence is named: \(texts)")
            XCTAssertTrue(texts.contains { $0.contains("Use Bundled CLI") },
                          "\(name): the one recovery action is named: \(texts)")
            XCTAssertFalse(texts.contains { $0.contains("checking") },
                           "\(name): no stale placeholder next to the card: \(texts)")
            capture(CLIPathSection(health: health,
                                   phase: .failed("Bundled extmover CLI not found."),
                                   useBundledCLI: {}), name: name)
        }
    }

    /// Reopen after the action: the pane derives from storage, so the broken
    /// card is gone and the pane carries the apply-on-restart guidance.
    func testAfterClearingTheOverrideThePaneRecovers() throws {
        let broken = try labelsOf(CLIPathSection(health: .overrideMissing(path: "/tmp/q01-gone/cli"),
                                                 phase: .failed("Bundled extmover CLI not found."),
                                                 useBundledCLI: {}))
        XCTAssertTrue(broken.contains { $0.contains("CLI path override is broken") })

        let recovered = try labelsOf(CLIPathSection(health: .bundled(path: "/Applications/Extmover.app/Contents/Resources/cli/extmover"),
                                                    phase: .failed("Bundled extmover CLI not found at /tmp/q01-gone/cli."),
                                                    useBundledCLI: {}))
        XCTAssertFalse(recovered.contains { $0.contains("override is broken") },
                       "the broken card is gone once the override is cleared: \(recovered)")
        XCTAssertTrue(recovered.contains { $0.contains("quit and reopen Extmover to apply it") },
                      "the apply-on-restart guidance is shown while the phase still fails: \(recovered)")
        XCTAssertTrue(recovered.contains { $0.contains("/Applications/Extmover.app/Contents/Resources/cli/extmover") },
                      "the effective path is named: \(recovered)")
        capture(CLIPathSection(health: .bundled(path: "/Applications/Extmover.app/Contents/Resources/cli/extmover"),
                               phase: .failed("Bundled extmover CLI not found at /tmp/q01-gone/cli."),
                               useBundledCLI: {}), name: "card-recovered")
    }

    /// A working override is stated as such, with the path selectable.
    func testValidOverrideIsStatedNotHidden() throws {
        let path = "/usr/local/bin/extmover-dev"
        let texts = try labelsOf(CLIPathSection(health: .overrideValid(path: path),
                                                phase: .ready,
                                                useBundledCLI: {}))
        XCTAssertTrue(texts.contains { $0.contains(path) }, "\(texts)")
        XCTAssertTrue(texts.contains { $0.contains("Using the CLI path override") }, "\(texts)")
        XCTAssertFalse(texts.contains { $0.contains("broken") }, "\(texts)")
        capture(CLIPathSection(health: .overrideValid(path: path), phase: .ready, useBundledCLI: {}),
                name: "card-valid")
    }

    // MARK: - Temporary diagnostic renders (outside the repository)

    /// When EXTMOVER_Q01_SETTINGS_CAPTURE_DIR is set, writes the rendered
    /// view's PNG there for shift evidence; a no-op otherwise, so the test
    /// stays deterministic in CI.
    private func capture(_ view: some View, name: String) {
        guard let dir = ProcessInfo.processInfo.environment["EXTMOVER_Q01_SETTINGS_CAPTURE_DIR"] else { return }
        let renderer = ImageRenderer(content: view.frame(width: 460).background(Color.white))
        renderer.scale = 2
        guard let image = renderer.nsImage,
              let tiff = image.tiffRepresentation,
              let rep = NSBitmapImageRep(data: tiff),
              let png = rep.representation(using: .png, properties: [:]) else { return }
        let url = URL(fileURLWithPath: dir, isDirectory: true)
            .appendingPathComponent("settings-\(name).png")
        try? png.write(to: url)
    }
}
