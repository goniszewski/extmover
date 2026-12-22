import AppKit
import SwiftUI

/// DEBUG-only inspection helper for shift evidence: run with
/// `--debug-open-manager --debug-capture <dir>`. The manager window is
/// opened, and once status data has arrived its live content view is drawn
/// to PNG (dataWithPDF — no screen-recording permission involved). The menu
/// bar panel content is rendered off-screen via ImageRenderer. Both PNGs
/// land in <dir>, then the app terminates. Data comes from the real bundled
/// CLI (pinned HOME) or from `--fixture-*` files — the capture never
/// fabricates UI state.
#if DEBUG
@MainActor
enum DebugCapture {
    static func requested() -> Bool {
        ProcessInfo.processInfo.arguments.contains("--debug-capture")
    }

    static func runAndTerminate(app: AppState) {
        let arguments = ProcessInfo.processInfo.arguments
        guard let i = arguments.firstIndex(of: "--debug-capture"), i + 1 < arguments.count else { return }
        let dir = URL(fileURLWithPath: arguments[i + 1], isDirectory: true)

        Task {
            // Wait until the handshake/refresh has settled (or failed).
            for _ in 0..<60 where app.status == nil && app.phase == .handshaking {
                try? await Task.sleep(nanoseconds: 250_000_000)
            }
            try? await Task.sleep(nanoseconds: 500_000_000)

            // Manager: rendered with the same light-scheme off-screen setup;
            // wrapsInScrollView=false because ImageRenderer draws ScrollView
            // content blank. The frame matches the Manager window's default
            // content size (see ManagerWindowController.makeWindow) so the
            // capture shows the layout users actually get on first open.
            let managerView = ManagerView(wrapsInScrollView: false)
                .environmentObject(app)
                .environment(\.colorScheme, .light)
                .frame(width: 820, height: 780)
                .background(Color.white)
            let manager = ImageRenderer(content: managerView)
            manager.scale = 2
            writePNG(manager.nsImage, to: dir.appendingPathComponent("manager.png"))

            // The menu bar panel window only exists while interactively
            // open; render its content off-screen. An explicit light color
            // scheme makes default/semantic text colors resolve in the
            // off-screen renderer (they draw transparent without it).
            let panelView = PanelView().environmentObject(app)
                .environment(\.colorScheme, .light)
                .background(Color.white)
            let panel = ImageRenderer(content: panelView)
            panel.scale = 2
            writePNG(panel.nsImage, to: dir.appendingPathComponent("panel.png"))
            NSApp.terminate(nil)
        }
    }

    private static func writePNG(_ image: NSImage?, to url: URL) {
        guard let image,
              let tiff = image.tiffRepresentation,
              let rep = NSBitmapImageRep(data: tiff),
              let data = rep.representation(using: .png, properties: [:]) else { return }
        try? data.write(to: url)
    }
}
#endif
