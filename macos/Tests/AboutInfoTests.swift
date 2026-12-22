import AppKit
import XCTest
@testable import Extmover

/// About window tests: the displayed facts stay pinned to the
/// repository's real LICENSE and remote, the system About menu item is
/// found by its action (never by title, which localization could
/// change), and open() keeps the exact activation + ordering sequence
/// the Manager window established.
@MainActor
final class AboutInfoTests: XCTestCase {
    // MARK: - Displayed facts

    func testRepositoryURLIsTheOriginRemote() {
        XCTAssertEqual(AboutInfo.repositoryURL.scheme, "https")
        XCTAssertEqual(AboutInfo.repositoryURL.host, "github.com")
        XCTAssertEqual(AboutInfo.repositoryURL.path, "/goniszewski/extmover")
        XCTAssertEqual(AboutInfo.repositoryDisplay, "github.com/goniszewski/extmover")
    }

    func testLicenseURLPointsAtTheLicenseFileInsideTheRepository() {
        XCTAssertEqual(AboutInfo.licenseURL.scheme, "https")
        XCTAssertTrue(AboutInfo.licenseURL.absoluteString.hasPrefix(
            AboutInfo.repositoryURL.absoluteString),
            "the license link must stay inside the repository")
        XCTAssertEqual(AboutInfo.licenseURL.lastPathComponent, "LICENSE")
    }

    func testAuthorAndLicenseFactsMatchTheLICENSEFile() {
        XCTAssertEqual(AboutInfo.author, "Robert Goniszewski")
        XCTAssertEqual(AboutInfo.licenseName, "MIT License")
        XCTAssertTrue(AboutInfo.copyright.contains(AboutInfo.author),
                      "the copyright line must name the author")
        XCTAssertFalse(AboutInfo.tagline.isEmpty)
    }

    func testVersionStringIsNeverEmpty() {
        XCTAssertFalse(AboutInfo.versionString.isEmpty)
    }

    // MARK: - About menu item discovery

    func testStandardAboutMenuItemIsFoundByActionNotTitle() {
        let menu = NSMenu()
        let appMenuItem = NSMenuItem()
        let submenu = NSMenu()
        // A decoy with a misleading title but a different action must
        // not match; discovery rides the selector, not the string.
        let decoy = NSMenuItem(title: "About Extmover",
                               action: #selector(NSApplication.terminate(_:)),
                               keyEquivalent: "")
        let about = NSMenuItem(title: "About",
                               action: #selector(NSApplication.orderFrontStandardAboutPanel(_:)),
                               keyEquivalent: "")
        submenu.addItem(decoy)
        submenu.addItem(about)
        appMenuItem.submenu = submenu
        menu.addItem(appMenuItem)

        XCTAssertTrue(AboutWindowController.standardAboutMenuItem(in: menu) === about)
    }

    func testStandardAboutMenuItemIsNilWhenAbsent() {
        XCTAssertNil(AboutWindowController.standardAboutMenuItem(in: nil))
        XCTAssertNil(AboutWindowController.standardAboutMenuItem(in: NSMenu()))
        let menu = NSMenu()
        menu.addItem(NSMenuItem(title: "Quit",
                                action: #selector(NSApplication.terminate(_:)),
                                keyEquivalent: "q"))
        XCTAssertNil(AboutWindowController.standardAboutMenuItem(in: menu))
    }

    // MARK: - open() ordering (mirrors the Manager window contract)

    private final class RecordingActivator: ManagerActivating {
        private(set) var activationCount = 0
        func activateIgnoringOtherApps() { activationCount += 1 }
    }

    private final class RecordingWindow: NSWindow {
        private(set) var callLog: [String] = []
        var simulatedMiniaturized = false

        convenience init() {
            self.init(contentRect: NSRect(x: 0, y: 0, width: 1, height: 1),
                      styleMask: [.titled], backing: .buffered, defer: false)
            isReleasedWhenClosed = false
        }

        override var isMiniaturized: Bool { simulatedMiniaturized }
        override func deminiaturize(_ sender: Any?) {
            simulatedMiniaturized = false
            callLog.append("deminiaturize")
        }
        override func makeKeyAndOrderFront(_ sender: Any?) {
            callLog.append("makeKeyAndOrderFront")
        }
        override func orderFrontRegardless() {
            callLog.append("orderFrontRegardless")
        }
    }

    private func makeController(
        activating: RecordingActivator = RecordingActivator()
    ) -> (controller: AboutWindowController, activator: RecordingActivator) {
        let app = AppState(runner: FakeCLIRunner(responses: [:]))
        let activator = activating
        let controller = AboutWindowController(app: app, activating: activator)
        return (controller, activator)
    }

    func testOpenActivatesOnceAndOrdersKeyThenFrontRegardless() {
        let (controller, activator) = makeController()
        let window = RecordingWindow()
        controller.installWindowForTesting(window)

        controller.open()

        XCTAssertEqual(activator.activationCount, 1)
        XCTAssertEqual(window.callLog, ["makeKeyAndOrderFront", "orderFrontRegardless"])
    }

    func testRepeatedOpenReusesTheInstalledWindow() {
        let (controller, activator) = makeController()
        let window = RecordingWindow()
        controller.installWindowForTesting(window)

        controller.open()
        controller.open()

        XCTAssertEqual(activator.activationCount, 2,
                       "every open intent raises the activation floor once")
        XCTAssertEqual(window.callLog, [
            "makeKeyAndOrderFront", "orderFrontRegardless",
            "makeKeyAndOrderFront", "orderFrontRegardless",
        ], "each open re-orders the same window — no second window is created")
    }

    func testOpenRestoresMiniaturizedWindowExactlyOnce() {
        let (controller, _) = makeController()
        let window = RecordingWindow()
        window.simulatedMiniaturized = true
        controller.installWindowForTesting(window)

        controller.open()

        XCTAssertEqual(window.callLog, [
            "deminiaturize", "makeKeyAndOrderFront", "orderFrontRegardless",
        ])
        controller.open()
        XCTAssertEqual(window.callLog.filter { $0 == "deminiaturize" }.count, 1,
                       "once restored, a repeated open must not deminiaturize again")
    }
}
