import AppKit
import Combine
import SwiftUI

/// Owns one native, square status item for the entire app lifetime. SwiftUI
/// menu-bar scenes can vanish from the menu bar while their scene stays
/// alive; this item is installed explicitly so the regular app keeps its
/// compact control surface beside the Dock and app menu.
@MainActor
final class StatusBarController: NSObject {
    private let app: AppState
    private let item: NSStatusItem
    private let popover = NSPopover()
    private let openManager: () -> Void
    /// The action wired into the popover's Manager button: dismiss the
    /// popover, then open the Manager through the injected opener. Assigned
    /// once the popover exists (after super.init).
    private var openManagerAction: () -> Void = {}
    private var statusObservation: AnyCancellable?
    private var opening = false

    #if DEBUG
    var statusButton: NSStatusBarButton? { item.button }
    var isVisible: Bool { item.isVisible }
    var isPopoverShown: Bool { popover.isShown }
    /// Test seam: performs exactly the action wired into the popover's
    /// Manager button (dismiss, then the injected opener).
    func performOpenManagerAction() { openManagerAction() }
    #endif

    /// - openManager: the Manager opener the popover action calls through;
    ///   defaults to the live app delegate's opener (see AppDelegate).
    init(app: AppState, openManager: (() -> Void)? = nil) {
        self.app = app
        self.openManager = openManager ?? { AppDelegate.openManagerWindow() }
        item = NSStatusBar.system.statusItem(withLength: NSStatusItem.squareLength)
        super.init()
        openManagerAction = { [weak self] in
            guard let self = self else { return }
            // close() completes immediately, without the animated close:
            // the Manager must not wait on window-server animation.
            self.popover.close()
            self.openManager()
        }

        item.isVisible = true
        item.button?.target = self
        item.button?.action = #selector(togglePopover)

        popover.behavior = .transient
        let panel = PanelView(openManager: openManagerAction)
        let hosting = NSHostingController(rootView: AnyView(panel.environmentObject(app)))
        hosting.sizingOptions = [.preferredContentSize]
        popover.contentViewController = hosting
        updateButton()

        statusObservation = app.objectWillChange.sink { [weak self] in
            DispatchQueue.main.async { self?.updateButton() }
        }
    }

    /// Releases the controller's status-bar ownership: dismisses the
    /// popover and removes the status item. The production controller lives
    /// for the whole process lifetime, so the app never calls this — but a
    /// finished controller must have a release path: without one its item
    /// lingers as an orphaned status-item scene until process exit, and the
    /// system logs "Unhandled disconnected scene" churn while reaping it.
    func removeFromStatusBar() {
        popover.close()
        NSStatusBar.system.removeStatusItem(item)
    }

    @objc func togglePopover() {
        if popover.isShown || opening {
            opening = false
            // close() completes immediately, without the animated close
            // (performClose) that can hang when the window server cannot
            // animate the popover's fade-out.
            popover.close()
        } else {
            opening = true
            NSApp.activate(ignoringOtherApps: true)
            DispatchQueue.main.async { [weak self] in self?.showPopover(attemptsRemaining: 2) }
        }
    }

    private func showPopover(attemptsRemaining: Int) {
        guard opening, let button = item.button else { return }
        if let hosting = popover.contentViewController as? NSHostingController<AnyView> {
            popover.contentSize = hosting.sizeThatFits(in: NSSize(width: 372, height: 600))
        }
        popover.show(relativeTo: button.bounds, of: button, preferredEdge: .minY)
        if popover.isShown {
            opening = false
        } else if attemptsRemaining > 0 {
            // The first click can arrive before AppKit finishes activating
            // a freshly launched app. Give its status window another turn.
            DispatchQueue.main.asyncAfter(deadline: .now() + 0.1) { [weak self] in
                self?.showPopover(attemptsRemaining: attemptsRemaining - 1)
            }
        } else {
            opening = false
        }
    }

    private func updateButton() {
        guard let button = item.button else { return }
        let label = app.menuBarAccessibilityLabel
        let image = NSImage(systemSymbolName: app.menuBarSymbol, accessibilityDescription: label)
            ?? NSImage(systemSymbolName: "externaldrive", accessibilityDescription: label)
        image?.isTemplate = true
        button.image = image
        button.toolTip = label
        button.setAccessibilityLabel(label)
    }
}
