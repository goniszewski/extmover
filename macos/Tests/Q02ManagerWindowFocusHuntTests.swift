import AppKit
import XCTest
@testable import Extmover

/// Q02 manager window focus hunt: the open → close → reopen lifecycle of
/// the single AppKit-owned Manager window, exercised through the injected
/// application/window seams and isolated real windows in the test host.
/// This is a deterministic lifecycle audit: every assertion pins
/// window-object facts (identity, visibility flags, recorded ordering
/// calls) — none of it infers native frontmost/focus behavior, which
/// stays an attended check. The recording window never joins the window
/// server (its ordering overrides do not call super), so the seam tests
/// are immune to locked-screen shield conditions.
@MainActor
final class Q02ManagerWindowFocusHuntTests: XCTestCase {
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
            // The test keeps an ARC reference past close(); the default
            // isReleasedWhenClosed would over-release it.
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
    ) -> (controller: ManagerWindowController, activator: RecordingActivator) {
        let app = AppState(runner: FakeCLIRunner(responses: [:]))
        let activator = activating
        let controller = ManagerWindowController(app: app, activating: activator)
        return (controller, activator)
    }

    /// The Manager title can leak from earlier tests' windows; every
    /// real-window test starts and ends from a clean set.
    private func resetManagerWindows() {
        NSApp.windows
            .filter { $0.title == ManagerWindowController.windowTitle }
            .forEach { $0.close() }
    }

    private func managerWindows() -> [NSWindow] {
        NSApp.windows.filter { $0.title == ManagerWindowController.windowTitle }
    }

    // MARK: Open intents route through one activation + one window

    /// Repeated open intents (the popover's Manager button, the File menu,
    /// a Finder reopen) all land in open(): each intent raises the
    /// activation floor exactly once, and the already-owned window is
    /// re-ordered — open() must not materialize a second Manager window.
    func testOpenIntentsActivateOnceEachAndReuseTheInstalledWindow() {
        resetManagerWindows()
        let (controller, activator) = makeController()
        let window = RecordingWindow()
        controller.installWindowForTesting(window)

        let managersBefore = managerWindows().count
        controller.open()
        controller.open()

        XCTAssertEqual(activator.activationCount, 2,
                       "every open intent raises the activation floor once")
        XCTAssertEqual(window.callLog, [
            "makeKeyAndOrderFront", "orderFrontRegardless",
            "makeKeyAndOrderFront", "orderFrontRegardless",
        ], "each open re-orders the existing window: key, then front regardless")
        XCTAssertEqual(managerWindows().count, managersBefore,
                       "an already-owned window is reused — open() must not create another Manager window")
    }

    /// The ordering sequence per open is exact: make key, then order front
    /// regardless. The front-regardless call is the floor that keeps the
    /// Manager visible while the activation triggered beside it is still
    /// landing.
    func testOpenOrderingSequencePinsKeyThenFrontRegardless() {
        let (controller, _) = makeController()
        let window = RecordingWindow()
        controller.installWindowForTesting(window)

        controller.open()

        XCTAssertEqual(window.callLog, ["makeKeyAndOrderFront", "orderFrontRegardless"],
                       "a normal open makes the window key, then orders it front regardless")
    }

    /// A Dock-miniaturized Manager is restored by the next open intent —
    /// the reopen journey must never leave the window in the Dock.
    func testOpenRestoresMiniaturizedWindowExactlyOnce() {
        let (controller, _) = makeController()
        let window = RecordingWindow()
        window.simulatedMiniaturized = true
        controller.installWindowForTesting(window)

        controller.open()

        XCTAssertEqual(window.callLog, [
            "deminiaturize", "makeKeyAndOrderFront", "orderFrontRegardless",
        ], "a miniaturized window is deminiaturized before the ordering calls")
        controller.open()
        XCTAssertEqual(window.callLog.filter { $0 == "deminiaturize" }.count, 1,
                       "once restored, a repeated open must not deminiaturize again")
    }

    // MARK: Close retains the app-owned window for reopen

    /// Closing the Manager must keep the app alive (pinned in
    /// LifecycleTests) and keep the window itself alive: the next open
    /// intent restores the same AppKit-owned window instance — a second
    /// instance would split Manager state across two windows.
    func testCloseThenReopenReusesTheSameWindowInstance() throws {
        resetManagerWindows()
        let (controller, _) = makeController()
        addTeardownBlock { [weak self] in self?.resetManagerWindows() }

        controller.open()
        let managers = managerWindows()
        XCTAssertEqual(managers.count, 1)
        let first = try XCTUnwrap(managers.first)
        XCTAssertFalse(first.isReleasedWhenClosed,
                       "a closed Manager must stay alive so the next open restores it")

        first.close()
        XCTAssertFalse(first.isVisible, "fixture: the window is actually closed")
        XCTAssertEqual(managerWindows().count, 1,
                       "the closed window stays enlisted (isReleasedWhenClosed is false)")

        controller.open()
        let restored = managerWindows()
        XCTAssertEqual(restored.count, 1, "the reopen must not materialize a second Manager window")
        XCTAssertTrue(restored.first?.isVisible ?? false,
                      "the reopen makes the retained window visible again")
        let restoredWindow = try XCTUnwrap(restored.first)
        XCTAssertEqual(ObjectIdentifier(restoredWindow), ObjectIdentifier(first),
                       "the reopen restores the same window instance")
    }

    // MARK: Settings owner coexistence

    /// The Settings scene's window is an independent owner. Across the
    /// Manager's full lifecycle — open, repeated open, close, reopen —
    /// the settings window stays on screen and untouched, and it never
    /// multiplies or absorbs the Manager window.
    func testSettingsOwnerWindowCoexistsWithManagerLifecycle() throws {
        resetManagerWindows()
        let settings = NSWindow(contentRect: NSRect(x: 0, y: 0, width: 400, height: 300),
                                styleMask: [.titled, .closable], backing: .buffered, defer: false)
        settings.title = "Extmover Settings"
        // The teardown keeps an ARC reference past close(); the default
        // isReleasedWhenClosed would over-release the window here.
        settings.isReleasedWhenClosed = false
        addTeardownBlock { settings.close() }

        let (controller, _) = makeController()
        addTeardownBlock { [weak self] in self?.resetManagerWindows() }

        settings.orderFrontRegardless()
        XCTAssertTrue(settings.isVisible, "fixture: the settings owner is on screen")

        controller.open()
        controller.open()

        var managers = managerWindows()
        XCTAssertEqual(managers.count, 1, "the settings owner must not multiply Manager windows")
        XCTAssertTrue(settings.isVisible, "opening the Manager must not disturb the settings owner")
        XCTAssertTrue(managers.first !== settings, "the Manager window is its own window")

        managers.first?.close()
        XCTAssertTrue(settings.isVisible, "closing the Manager must not disturb the settings owner")

        controller.open()
        managers = managerWindows()
        XCTAssertEqual(managers.count, 1, "the reopen brings back exactly one Manager window")
        XCTAssertTrue(managers.first?.isVisible ?? false)
        XCTAssertTrue(settings.isVisible, "the settings owner survives the Manager's full lifecycle")
    }
}
