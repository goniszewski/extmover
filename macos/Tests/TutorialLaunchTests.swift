import AppKit
import XCTest
@testable import Extmover

/// Tutorial tests: the launch decision defaults to SHOW (first-run
/// onboarding) and honors only an explicit opt-out; the persisted key
/// round-trips through real UserDefaults; the page content keeps its
/// invariants; and the window controller keeps the exact activation +
/// ordering sequence the Manager and About windows established.
@MainActor
final class TutorialLaunchTests: XCTestCase {
    // MARK: - Launch decision

    func testAbsentPreferenceShowsTutorial() {
        XCTAssertTrue(TutorialLaunch.shouldShowOnLaunch(storedValue: nil),
                      "first run must show the tutorial — it is the onboarding")
    }

    func testStoredTrueShowsTutorial() {
        XCTAssertTrue(TutorialLaunch.shouldShowOnLaunch(storedValue: true))
    }

    func testStoredFalseSuppressesTutorial() {
        XCTAssertFalse(TutorialLaunch.shouldShowOnLaunch(storedValue: false),
                       "only an explicit opt-out may suppress the tutorial")
    }

    func testDefaultsKeyIsStable() {
        // Pin the key: the tutorial window, Settings, and the launch
        // path all ride it, so a silent rename would reset user choices.
        XCTAssertEqual(TutorialLaunch.defaultsKey, "showTutorialOnStartup")
    }

    func testUserDefaultsRoundTrip() {
        let suite = "TutorialLaunchTests.\(UUID().uuidString)"
        guard let defaults = UserDefaults(suiteName: suite) else {
            return XCTFail("could not create a test defaults suite")
        }
        defer { defaults.removePersistentDomain(forName: suite) }

        XCTAssertTrue(TutorialLaunch.shouldShowOnLaunch(defaults: defaults),
                      "an absent key means show")
        defaults.set(false, forKey: TutorialLaunch.defaultsKey)
        XCTAssertFalse(TutorialLaunch.shouldShowOnLaunch(defaults: defaults),
                       "a stored false must suppress the launch")
        defaults.set(true, forKey: TutorialLaunch.defaultsKey)
        XCTAssertTrue(TutorialLaunch.shouldShowOnLaunch(defaults: defaults))
        defaults.removeObject(forKey: TutorialLaunch.defaultsKey)
        XCTAssertTrue(TutorialLaunch.shouldShowOnLaunch(defaults: defaults),
                      "clearing the key restores the show default")
    }

    // MARK: - Page content invariants

    func testPagesAreNonEmptyWithUniqueIDs() {
        XCTAssertFalse(TutorialPage.all.isEmpty)
        let ids = TutorialPage.all.map(\.id)
        XCTAssertEqual(Set(ids).count, ids.count, "page ids must be unique")
    }

    func testEveryPageHasTitleIconAndBullets() {
        for page in TutorialPage.all {
            XCTAssertFalse(page.title.isEmpty, "page \(page.id) needs a title")
            XCTAssertFalse(page.icon.isEmpty, "page \(page.id) needs an icon")
            XCTAssertFalse(page.bullets.isEmpty, "page \(page.id) needs bullets")
            for bullet in page.bullets {
                XCTAssertFalse(bullet.isEmpty, "page \(page.id) has an empty bullet")
            }
        }
    }

    func testTutorialCoversTheCoreLoop() {
        // The one invariant the tutorial must teach: data moves, a
        // symlink stays, nothing is deleted.
        let copy = TutorialPage.all.map { $0.title + " " + $0.bullets.joined(separator: " ") }
            .joined(separator: " ").lowercased()
        XCTAssertTrue(copy.contains("symlink"), "the tutorial must explain the symlink")
        XCTAssertTrue(copy.contains("nothing is deleted"),
                      "the tutorial must state that nothing is deleted")
    }

    // MARK: - open() ordering (mirrors the About window contract)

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

    func testOpenActivatesOnceAndOrdersKeyThenFrontRegardless() {
        let activator = RecordingActivator()
        let controller = TutorialWindowController(activating: activator)
        let window = RecordingWindow()
        controller.installWindowForTesting(window)

        controller.open()

        XCTAssertEqual(activator.activationCount, 1)
        XCTAssertEqual(window.callLog, ["makeKeyAndOrderFront", "orderFrontRegardless"])
    }

    func testRepeatedOpenReusesTheInstalledWindow() {
        let activator = RecordingActivator()
        let controller = TutorialWindowController(activating: activator)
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
        let controller = TutorialWindowController(activating: RecordingActivator())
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
