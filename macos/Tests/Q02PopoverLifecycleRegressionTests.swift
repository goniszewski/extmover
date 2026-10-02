import AppKit
import XCTest
@testable import Extmover

/// Q02 popover lifecycle regression: the status-item ownership release.
///
/// The two LifecycleTests popover close assertions fail only while a
/// locked-screen shield covers the session (the window server cannot
/// complete the status-item scene's presentation, so `popover.close()` is
/// dropped) — an environment condition, classified in the Q02 shift
/// report. The defect that exists in every environment is ownership: a
/// finished StatusBarController used to have no release path at all, so
/// its NSStatusItem lingered as an orphaned status-item scene until
/// process exit (the "Unhandled disconnected scene" churn visible in every
/// test run). These tests pin the release path.
@MainActor
final class Q02PopoverLifecycleRegressionTests: XCTestCase {
    /// True while the controller's status item is still presented by the
    /// status bar. Removal unorders the item's button window, while the
    /// button pointer and the `item.isVisible` flag survive removal — so
    /// window visibility is the truthful installed observable (and it does
    /// not depend on the shield state).
    private func isItemPresented(_ controller: StatusBarController) -> Bool {
        controller.statusButton?.window?.isVisible ?? false
    }

    /// Release while the popover is shown — the Manager journey's state:
    /// the released item must leave the status bar. The popover's
    /// in-process `isShown` flag is deliberately not asserted here: its
    /// close is window-server work that a locked-screen shield can delay
    /// (see the header), whereas the item's presentation is observable in
    /// every environment.
    func testRemoveFromStatusBarDetachesStatusItemWhilePopoverShown() async throws {
        let app = AppState(runner: FakeCLIRunner(responses: [:]))
        let controller = StatusBarController(app: app)
        addTeardownBlock { controller.removeFromStatusBar() }
        for _ in 0..<20 where !isItemPresented(controller) {
            try await Task.sleep(nanoseconds: 50_000_000)
        }
        XCTAssertTrue(isItemPresented(controller), "fixture: the status item is presented")

        controller.togglePopover()
        try await waitForPopover(controller, shown: true)
        XCTAssertTrue(controller.isPopoverShown, "fixture: the popover journey is live when ownership is released")

        controller.removeFromStatusBar()
        for _ in 0..<20 where isItemPresented(controller) {
            try await Task.sleep(nanoseconds: 50_000_000)
        }
        XCTAssertFalse(isItemPresented(controller),
                       "a released controller must no longer present its status item")
    }

    /// Isolated repeats: two sequential controller lifecycles in one
    /// process must each install and fully release their item — a released
    /// item must not interfere with the next one's install.
    func testSequentialControllerLifecyclesEachReleaseTheirItem() async throws {
        for round in 1...2 {
            let app = AppState(runner: FakeCLIRunner(responses: [:]))
            let controller = StatusBarController(app: app)
            addTeardownBlock { controller.removeFromStatusBar() }
            for _ in 0..<20 where !isItemPresented(controller) {
                try await Task.sleep(nanoseconds: 50_000_000)
            }
            XCTAssertTrue(isItemPresented(controller), "round \(round): item installed")

            controller.removeFromStatusBar()
            for _ in 0..<20 where isItemPresented(controller) {
                try await Task.sleep(nanoseconds: 50_000_000)
            }
            XCTAssertFalse(isItemPresented(controller), "round \(round): item fully released")
        }
    }

    private func waitForPopover(_ controller: StatusBarController, shown: Bool) async throws {
        for _ in 0..<20 {
            if controller.isPopoverShown == shown { return }
            try await Task.sleep(nanoseconds: 50_000_000)
        }
    }
}
