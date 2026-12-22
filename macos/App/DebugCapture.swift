import AppKit
import SwiftUI

/// DEBUG-only inspection helper for shift evidence and README
/// screenshots: run with `--debug-capture <dir>` plus `--fixture-*`
/// files (see docs/assets/fixtures/). The manager window is
/// opened, and once status data has arrived its live content view is
/// drawn to PNG (dataWithPDF — no screen-recording permission
/// involved). The menu bar panel content is rendered off-screen via
/// ImageRenderer, as are the Home dashboard, the Space analyzer, and
/// the tutorial window. All PNGs land in <dir>, then the app
/// terminates. Data comes from the real bundled CLI (pinned HOME) or
/// from `--fixture-*` files — the capture never fabricates UI state.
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

            // Manager: rendered with the same dark-scheme off-screen setup;
            // wrapsInScrollView=false because ImageRenderer draws ScrollView
            // content blank. The frame matches the Manager window's default
            // content size (see ManagerWindowController.makeWindow) so the
            // capture shows the layout users actually get on first open.
            let managerView = ManagerView(wrapsInScrollView: false)
                .environmentObject(app)
                .environment(\.colorScheme, .dark)
                .frame(width: 820, height: 780)
                .background(Color.black)
            let manager = ImageRenderer(content: managerView)
            manager.scale = 2
            writePNG(manager.nsImage, to: dir.appendingPathComponent("manager.png"))

            // The menu bar panel window only exists while interactively
            // open; render its content off-screen. An explicit dark color
            // scheme makes default/semantic text colors resolve in the
            // off-screen renderer (they draw transparent without it).
            let panelView = PanelView().environmentObject(app)
                .environment(\.colorScheme, .dark)
                .background(Color.black)
            let panel = ImageRenderer(content: panelView)
            panel.scale = 2
            writePNG(panel.nsImage, to: dir.appendingPathComponent("panel.png"))

            // Home dashboard: off-screen views never fire onAppear, so
            // drive the measurement and the activity feed explicitly and
            // wait for the (fixture or real) answers before rendering.
            app.loadPresetSizes()
            app.loadActivityFeed()
            for _ in 0..<40 {
                if case .loaded = app.presetSizesPhase { break }
                if case .failed = app.presetSizesPhase { break }
                try? await Task.sleep(nanoseconds: 250_000_000)
            }
            try? await Task.sleep(nanoseconds: 500_000_000)
            let homeView = DashboardView(state: app, onReviewPath: { _ in },
                                         wrapsInScrollView: false)
                .environment(\.colorScheme, .dark)
                // alignment: .top — a fixed-height frame centers overflowing
                // content by default, which would crop the headline off the
                // top of the image; the dashboard is taller than the frame.
                .frame(width: 820, height: 1000, alignment: .top)
                .background(Color.black)
            let home = ImageRenderer(content: homeView)
            home.scale = 2
            writePNG(home.nsImage, to: dir.appendingPathComponent("home.png"))

            // Space analyzer: survey through the same seam, wait for the
            // report, then render the treemap. The surveyed root is read
            // from the analyze fixture itself, so the capture and the
            // fixture can never disagree about the path; without a
            // fixture the space render is skipped (a real survey needs a
            // real path the caller would have to supply).
            if let i = arguments.firstIndex(of: "--fixture-analyze"), i + 1 < arguments.count,
               let data = try? Data(contentsOf: URL(fileURLWithPath: arguments[i + 1])),
               let obj = try? JSONSerialization.jsonObject(with: data),
               let dict = obj as? [String: Any],
               let rootPath = dict["path"] as? String {
                app.runAnalyze(path: rootPath)
                for _ in 0..<40 {
                    if case .loaded = app.analysis { break }
                    if case .failed = app.analysis { break }
                    try? await Task.sleep(nanoseconds: 250_000_000)
                }
                let spaceView = SpaceAnalyzerView(state: app)
                    .environment(\.colorScheme, .dark)
                    .frame(width: 820, height: 620)
                    .background(Color.black)
                let space = ImageRenderer(content: spaceView)
                space.scale = 2
                writePNG(space.nsImage, to: dir.appendingPathComponent("space.png"))
            }

            // Tutorial window: static content, renders as-is.
            let tutorialView = TutorialView(onDismiss: {})
                .environment(\.colorScheme, .dark)
                .background(Color.black)
            let tutorial = ImageRenderer(content: tutorialView)
            tutorial.scale = 2
            writePNG(tutorial.nsImage, to: dir.appendingPathComponent("tutorial.png"))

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
