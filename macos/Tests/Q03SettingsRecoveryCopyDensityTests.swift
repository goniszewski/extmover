import AppKit
import SwiftUI
import XCTest
@testable import Extmover

/// Q03 — the Settings pane's CLI identity/path recovery must scan in a
/// fixed order: the concise status (what is wrong and why it matters), the
/// concrete path on its own selectable line, the single in-app action when
/// one exists, and only after that the optional explanation. The pre-change
/// card rendered one run-on caption — status, a duplicated instruction
/// ("Clear the override to use the bundled CLI" restating the button), and
/// the explanation glued around the path — so the separation assertions
/// here fail against that presentation and pass against the separated card;
/// the lifecycle and removable-volumes guidance pins are parity assertions
/// that must pass before and after.
///
/// Named scenarios, all deterministic synthetic fixtures (FakeCLIRunner
/// never spawns anything, no real defaults are ever written): healthy
/// bundled CLI, invalid override (missing path and non-executable file),
/// contract mismatch, retry (failed → ready), keyboard activation, and a
/// long error path at the pane width and a narrower layout.
@MainActor
final class Q03SettingsRecoveryCopyDensityTests: XCTestCase {

    /// One rendered accessibility element: SwiftUI Text content arrives as
    /// the accessibility value in this host (the label carries explicit
    /// labels only), so matching uses `text` = label or value.
    private struct Element {
        let label: String
        let value: String?
        let node: AnyObject

        var text: String { label.isEmpty ? (value ?? "") : label }
    }

    // MARK: - Fixtures (synthetic strings only; nothing on disk)

    private let brokenHeadline = "CLI path override is broken"
    private let lifecycleLine = "quit and reopen Extmover to apply it"
    private let bundledPath = "/Applications/Extmover.app/Contents/Resources/cli/extmover"

    private let versionJSON = """
    {"v":1,"cmd":"version","generated_at":"2026-10-03T20:00:00Z","cli_version":"q03-srcd","go_version":"go1.26.6","arch":"arm64","build_commit":"07ee76d"}
    """

    private let mismatchedVersionJSON = """
    {"v":2,"cmd":"version","generated_at":"2026-10-03T20:00:00Z","cli_version":"q03-srcd","go_version":"go1.26.6","arch":"arm64","build_commit":"07ee76d"}
    """

    private let healthyStatusJSON = """
    {"v":1,"cmd":"status","generated_at":"2026-10-03T20:00:00Z","entries":[],"summary":{"total":0,"ok":0,"offline":0,"broken_symlink":0,"broken_external":0,"broken_both":0}}
    """

    private let emptyDisksJSON = """
    {"v":1,"cmd":"disks","generated_at":"2026-10-03T20:00:00Z","disks":[]}
    """

    private func startedApp() async -> AppState {
        await AppState.started(runner: FakeCLIRunner(responses: [
            "version": .success(Data(versionJSON.utf8)),
            "status": .success(Data(healthyStatusJSON.utf8)),
            "disks": .success(Data(emptyDisksJSON.utf8)),
        ]))
    }

    private func mismatchApp() async -> AppState {
        await AppState.started(runner: FakeCLIRunner(responses: [
            "version": .success(Data(mismatchedVersionJSON.utf8)),
        ]))
    }

    /// Read-only view of this host's health (the same lens Q01 uses): the
    /// pane derives from real storage, so pane-level assertions branch on it
    /// instead of mutating defaults.
    private var hostHealth: CLIPathHealth {
        CLIPathHealth.evaluate(override: UserDefaults.standard.string(forKey: CLIPathHealth.overrideDefaultsKey) ?? "")
    }

    /// A path long enough that, embedded mid-sentence, it turns the status
    /// line into soup; bounded on its own line it truncates in the middle.
    private var longPath: String {
        "/Users/demo/" + String(repeating: "deeply-nested-archive-segment/", count: 14)
            + "reference-library-source.ext"
    }

    // MARK: - Rendered-order lens (same technique as Q01/Q03 lenses)

    private func elements(of rootView: some View,
                          width: CGFloat = 460) throws -> [Element] {
        let hosting = NSHostingView(rootView: rootView)
        hosting.frame = NSRect(x: 0, y: 0, width: width, height: 640)
        let window = NSWindow(contentRect: hosting.frame,
                              styleMask: [.titled, .closable, .miniaturizable],
                              backing: .buffered, defer: false)
        window.isReleasedWhenClosed = false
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
            XCTFail("the rendered pane never exposed an accessibility tree")
            return []
        }

        func attr(_ node: AnyObject, _ name: String) -> Any? {
            guard node.responds(to: NSSelectorFromString(name)) else { return nil }
            return node.perform(NSSelectorFromString(name))?.takeUnretainedValue()
        }
        var found: [Element] = []
        func walk(_ node: AnyObject) {
            let children = (attr(node, "accessibilityChildren") as? [Any]) ?? []
            for child in children { walk(child as AnyObject) }
            let label = attr(node, "accessibilityLabel") as? String ?? ""
            let value = attr(node, "accessibilityValue") as? String
            if !label.isEmpty || (value?.isEmpty == false) {
                found.append(Element(label: label, value: value, node: node))
            }
        }
        for child in roots {
            walk(child as AnyObject)
        }
        return found
    }

    // MARK: - Broken override: status / path / action / explanation

    /// The broken-override card separates the concise status (problem and
    /// consequence, no path), the path on its own selectable line, the one
    /// action, and the optional explanation — and the old duplicated
    /// instruction ("Clear the override …") is gone because the button is
    /// the action. Holds at the pane width and at a narrower layout.
    func testBrokenOverrideCardSeparatesStatusActionPathAndExplanation() throws {
        let cases: [(health: CLIPathHealth, path: String, problem: String)] = [
            (.overrideMissing(path: "/tmp/q03-gone/cli"), "/tmp/q03-gone/cli", "does not exist"),
            (.overrideNotExecutable(path: "/tmp/q03-flat/notes.txt"),
             "/tmp/q03-flat/notes.txt", "is not an executable file"),
        ]
        let press = NSSelectorFromString("accessibilityPerformPress")
        for (health, path, problem) in cases {
            for width: CGFloat in [460, 320] {
                let elements = try elements(of: CLIPathSection(health: health, phase: .ready,
                                                               useBundledCLI: {}),
                                            width: width)
                let texts = elements.map(\.text)

                XCTAssertTrue(texts.contains { $0.contains(brokenHeadline) },
                              "\(width) pt: the status headline is present: \(texts)")

                // The status line names the problem and the consequence but
                // not the path — the path has its own line.
                let status = try XCTUnwrap(elements.first { $0.text.contains("every CLI check fails") },
                                           "\(width) pt: a concise status line exists: \(texts)")
                XCTAssertTrue(status.text.contains(problem),
                              "\(width) pt: the status names the concrete problem: \(status.text)")
                XCTAssertFalse(status.text.contains(path),
                               "\(width) pt: the status stays readable without the path: \(status.text)")

                // The path is its own element, exactly the path, separate
                // from the consequence.
                let pathElement = try XCTUnwrap(elements.first { $0.text == path },
                                                "\(width) pt: the path stands on its own line: \(texts)")
                XCTAssertFalse(pathElement.text.contains("every CLI check fails"),
                               "\(width) pt: the path line carries no consequence: \(pathElement.text)")

                XCTAssertTrue(texts.contains { $0.contains("Use Bundled CLI") },
                              "\(width) pt: the one recovery action is present: \(texts)")
                XCTAssertTrue(texts.contains { $0.contains("applies the next time Extmover starts") },
                              "\(width) pt: the explanation is present: \(texts)")
                XCTAssertFalse(texts.contains { $0.contains("Clear the override") },
                               "\(width) pt: the button is the action; the duplicated instruction is gone: \(texts)")
                XCTAssertFalse(texts.contains { $0.lowercased().contains("checking") },
                               "\(width) pt: no stale placeholder next to the card: \(texts)")

                if width == 460 {
                    let button = try XCTUnwrap(elements.first { $0.text.contains("Use Bundled CLI") },
                                               "the action is an element of its own: \(texts)")
                    XCTAssertTrue(button.node.responds(to: press),
                                  "the action supports keyboard/AX activation")
                }
            }
        }
    }

    /// A missing bundled CLI keeps its reinstall guidance and the path on
    /// separate lines, and truthfully offers no in-app action (reinstalling
    /// is not something the app can do).
    func testBundledMissingCardSeparatesGuidanceFromPath() throws {
        let elements = try elements(of: CLIPathSection(health: .bundledMissing(path: bundledPath),
                                                       phase: .failed("Bundled extmover CLI not found."),
                                                       useBundledCLI: {}))
        let texts = elements.map(\.text)
        XCTAssertTrue(texts.contains { $0.contains("Bundled CLI is missing") },
                      "the status headline is present: \(texts)")
        let guidance = try XCTUnwrap(elements.first { $0.text.contains("Reinstall Extmover") },
                                     "the recovery guidance is present: \(texts)")
        XCTAssertFalse(guidance.text.contains(bundledPath),
                       "the guidance stays readable without the path: \(guidance.text)")
        XCTAssertTrue(texts.contains { $0 == bundledPath },
                      "the path stands on its own line: \(texts)")
        XCTAssertFalse(texts.contains { $0.contains("Use Bundled CLI") },
                       "no in-app action is offered for a missing bundle: \(texts)")
    }

    /// The long-error scenario: a very long override path must not flow
    /// through the status sentence; the status stays scannable and the full
    /// path stays exposed on its own line (selectable, untruncated in
    /// accessibility).
    func testLongOverridePathKeepsStatusScannableWithPathOnItsOwnLine() throws {
        let elements = try elements(of: CLIPathSection(
            health: .overrideMissing(path: longPath), phase: .ready, useBundledCLI: {}))
        let texts = elements.map(\.text)
        XCTAssertGreaterThan(longPath.count, 300)

        let status = try XCTUnwrap(elements.first { $0.text.contains("every CLI check fails") },
                                   "a concise status line exists: \(texts)")
        XCTAssertFalse(status.text.contains(longPath),
                       "the status does not flow the long path through: \(status.text)")

        let pathElement = try XCTUnwrap(elements.first { $0.text == longPath },
                                        "the full path is exposed on its own line: \(texts)")
        XCTAssertEqual(pathElement.text, longPath,
                       "accessibility keeps the full path, not the visual truncation")
    }

    // MARK: - Keyboard

    /// Activating the action element (what full-keyboard-access and
    /// VoiceOver use) runs exactly the recovery closure, once.
    func testUseBundledCLIIsASingleKeyboardReachableAction() throws {
        var activations = 0
        let press = NSSelectorFromString("accessibilityPerformPress")
        let elements = try elements(of: CLIPathSection(
            health: .overrideMissing(path: "/tmp/q03-gone/cli"),
            phase: .failed("Bundled extmover CLI not found."),
            useBundledCLI: { activations += 1 }))
        let button = try XCTUnwrap(elements.first { $0.text == "Use Bundled CLI" },
                                   "the recovery action is its own reachable element: \(elements.map(\.text))")
        XCTAssertTrue(button.node.responds(to: press),
                      "the recovery action supports keyboard/AX activation")
        button.node.perform(press)
        RunLoop.main.run(until: Date().addingTimeInterval(0.2))
        XCTAssertEqual(activations, 1, "activation runs exactly the recovery action, once")
    }

    // MARK: - Mismatch / retry phases and preserved guidance

    /// The lifecycle guidance survives untouched: while the handshake has
    /// not landed (mismatch or failure) the pane says the changed path
    /// applies on reopen; once a retry lands (phase .ready) the guidance
    /// steps aside and the effective path is named.
    func testMismatchAndFailedPhasesCarryLifecycleGuidanceReadyPaneDoesNot() throws {
        let bundled = CLIPathHealth.bundled(path: bundledPath)
        for phase in [AppState.Phase.contractMismatch(expected: 1, received: 2),
                      AppState.Phase.failed("Bundled extmover CLI not found.")] {
            let texts = try elements(of: CLIPathSection(health: bundled, phase: phase,
                                                        useBundledCLI: {})).map(\.text)
            XCTAssertTrue(texts.contains { $0.contains(lifecycleLine) },
                          "\(phase): the lifecycle guidance is kept: \(texts)")
            XCTAssertFalse(texts.contains { $0.contains(brokenHeadline) },
                           "\(phase): a healthy bundled path shows no recovery card: \(texts)")
        }
        let ready = try elements(of: CLIPathSection(health: bundled, phase: .ready,
                                                    useBundledCLI: {})).map(\.text)
        XCTAssertFalse(ready.contains { $0.contains(lifecycleLine) },
                       "a ready pane carries no reopen guidance: \(ready)")
        XCTAssertTrue(ready.contains { $0.contains(bundledPath) },
                      "the effective path is named: \(ready)")
    }

    /// The mismatch scenario at pane level: the handshake has answered, so
    /// the version row never claims "checking…", states the CLI
    /// unavailable, and the path half matches this host's real health.
    func testMismatchPaneIsTruthfulAboutIdentityAndRecovery() async throws {
        let app = await mismatchApp()
        guard case .contractMismatch = app.phase else {
            return XCTFail("expected a contract mismatch, got \(app.phase)")
        }
        let texts = try elements(of: SettingsView().environmentObject(app)).map(\.text)
        XCTAssertFalse(texts.contains { $0.lowercased().contains("checking") },
                       "the handshake already answered: \(texts)")
        XCTAssertTrue(texts.contains { $0.lowercased().contains("unavailable") },
                      "the version row states the CLI is unavailable: \(texts)")
        switch hostHealth {
        case .bundled:
            XCTAssertTrue(texts.contains { $0.contains(lifecycleLine) },
                          "lifecycle guidance is kept: \(texts)")
        case .bundledMissing:
            XCTAssertTrue(texts.contains { $0.contains("Bundled CLI is missing") },
                          "a missing bundled CLI is named: \(texts)")
        case .overrideValid:
            XCTAssertTrue(texts.contains { $0.contains("Using the CLI path override") },
                          "an active override is named: \(texts)")
        case .overrideMissing, .overrideNotExecutable:
            XCTAssertTrue(texts.contains { $0.contains(brokenHeadline) },
                          "a broken override is named: \(texts)")
        }
    }

    /// Parity pin (must pass before and after): the lifecycle and
    /// removable-volumes guidance in the healthy pane is untouched.
    func testLifecycleAndRemovableVolumeGuidanceIsPreserved() async throws {
        let app = await startedApp()
        XCTAssertEqual(app.phase, .ready)
        let texts = try elements(of: SettingsView().environmentObject(app)).map(\.text)
        XCTAssertTrue(texts.contains { $0.contains("Closing the Manager or Settings leaves monitoring active") },
                      "the menu-bar lifecycle guidance is kept: \(texts)")
        XCTAssertTrue(texts.contains { $0.contains("removable volumes") },
                      "the removable-volumes guidance is kept: \(texts)")
        XCTAssertTrue(texts.contains { $0.contains("tccutil reset SystemPolicyRemovableVolumes dev.goniszewski.extmover.app") },
                      "the reset command is kept: \(texts)")
        XCTAssertTrue(texts.contains { $0.contains("q03-srcd") },
                      "the CLI identity row still names the version: \(texts)")
    }

    // MARK: - Temporary diagnostic renders (outside the repository)

    /// Renders the recovery-card scenarios into an owned temporary
    /// directory when asked, two ways: the house `EXTMOVER_Q03_SETTINGS_CAPTURE_DIR`
    /// environment variable, or — because this host's GUI test runner strips
    /// xcodebuild's shell environment — the existence of a `.capture-request`
    /// marker inside that directory. Without either, a no-op, so the suite
    /// stays deterministic.
    static let captureDirectory = "/tmp/extmover-q03-srcd-captures"

    func testCaptureScenarioRenders() {
        let marker = Self.captureDirectory + "/.capture-request"
        guard ProcessInfo.processInfo.environment["EXTMOVER_Q03_SETTINGS_CAPTURE_DIR"] != nil
            || FileManager.default.fileExists(atPath: marker) else { return }
        print("Q03-SRCD capturing into", Self.captureDirectory)
        capture(CLIPathSection(health: .overrideMissing(
                                   path: "/Users/demo/library-reference-collection/reference-library-source.ext"),
                               phase: .ready, useBundledCLI: {}),
                name: "card-missing")
        capture(CLIPathSection(health: .overrideNotExecutable(path: "/Users/demo/notes.txt"),
                               phase: .ready, useBundledCLI: {}),
                name: "card-not-executable")
        capture(CLIPathSection(health: .bundledMissing(path: bundledPath),
                               phase: .failed("Bundled extmover CLI not found."), useBundledCLI: {}),
                name: "card-bundled-missing")
        capture(CLIPathSection(health: .bundled(path: bundledPath),
                               phase: .failed("Bundled extmover CLI not found."), useBundledCLI: {}),
                name: "lifecycle-guidance")
    }

    private func capture(_ view: some View, name: String) {
        let renderer = ImageRenderer(content: view.frame(width: 460).background(Color.white))
        renderer.scale = 2
        guard let image = renderer.nsImage,
              let tiff = image.tiffRepresentation,
              let rep = NSBitmapImageRep(data: tiff),
              let png = rep.representation(using: .png, properties: [:]) else {
            print("Q03-SRCD render failed for", name)
            return
        }
        let url = URL(fileURLWithPath: Self.captureDirectory, isDirectory: true)
            .appendingPathComponent("settings-\(name).png")
        try? png.write(to: url)
        print("Q03-SRCD wrote", url.path)
    }
}
