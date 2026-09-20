import SwiftUI

/// Compact MenuBarExtra summary. Full per-entry and per-disk detail belongs
/// in Manager so a large registry never turns the panel into a tall window.
/// Fail-closed: without a passed handshake only the gate card is shown.
struct PanelView: View {
    @EnvironmentObject private var app: AppState
    @Environment(\.openWindow) private var openWindow

    var body: some View {
        VStack(alignment: .leading, spacing: 10) {
            header
            Divider()
            gate
            if app.phase == .ready {
                verdict
                statusSummary
                diskSummary
                Divider()
                footer
            }
        }
        .padding(12)
        .frame(width: 372)
        .accessibilityElement(children: .contain)
    }

    private var header: some View {
        HStack(spacing: 6) {
            Image(systemName: "externaldrive").font(.headline)
            Text("Extmover").font(.headline)
            Spacer()
            LastCheckedLabel(date: app.lastChecked, isRefreshing: app.isRefreshing)
            Button {
                app.refresh()
            } label: {
                Image(systemName: "arrow.clockwise")
            }
            .keyboardShortcut("r", modifiers: .command)
            .disabled(app.phase != .ready)
            .help("Refresh status (⌘R)")
            .accessibilityLabel("Refresh status")
        }
    }

    @ViewBuilder
    private var gate: some View {
        switch app.phase {
        case .handshaking:
            Label("Checking bundled CLI…", systemImage: "hourglass").foregroundStyle(.secondary)
        case let .contractMismatch(expected, received):
            GateCard(
                icon: "exclamationmark.shield.fill",
                tint: .red,
                title: "Contract version mismatch",
                detail: "This app expects contract v\(expected); the bundled CLI reports v\(received). Status and disks are disabled until they match.",
                actionTitle: "Retry handshake"
            ) {
                app.retryHandshake()
            }
        case let .failed(message):
            GateCard(
                icon: "xmark.shield.fill",
                tint: .red,
                title: "Bundled CLI unavailable",
                detail: message,
                actionTitle: "Retry handshake"
            ) {
                app.retryHandshake()
            }
        case .ready:
            EmptyView()
        }
    }

    @ViewBuilder
    private var verdict: some View {
        if let summary = app.status?.summary {
            VerdictHeader(summary: summary)
        }
    }

    @ViewBuilder
    private var statusSummary: some View {
        if let summary = app.status?.summary {
            VStack(alignment: .leading, spacing: 6) {
                StatusDistributionBar(summary: summary)
                    .frame(height: 7)
                HStack(spacing: 12) {
                    SummaryCount(label: "Linked", count: summary.ok, tint: .green)
                    SummaryCount(label: "Sleeping", count: summary.offline, tint: .secondary)
                    SummaryCount(label: "Broken", count: summary.brokenCount,
                                 tint: summary.brokenCount > 0 ? .orange : .secondary)
                }
            }
        }
    }

    @ViewBuilder
    private var diskSummary: some View {
        if let volumes = app.disks?.disks, !volumes.isEmpty {
            HStack {
                Label(volumes.count == 1 ? "1 disk" : "\(volumes.count) disks",
                      systemImage: "externaldrive")
                Spacer()
                Text("\(volumes.reduce(0) { $0 + trackedLinks(on: $1) }) tracked links")
            }
            .font(.caption)
            .foregroundStyle(.secondary)
        }
    }

    private var footer: some View {
        HStack {
            Button("Open Manager") { SystemScenes.openManager(openWindow: openWindow) }
                .keyboardShortcut("o", modifiers: .command)
            Button("Settings…") { SystemScenes.openSettings() }
                .keyboardShortcut(",", modifiers: .command)
            Spacer()
            Button("Quit") { NSApplication.shared.terminate(nil) }
                .keyboardShortcut("q", modifiers: .command)
        }
    }

    private func trackedLinks(on volume: DiskVolume) -> Int {
        app.status?.entries.filter { $0.diskUUID == volume.uuid }.count ?? 0
    }
}

private struct SummaryCount: View {
    let label: String
    let count: Int
    let tint: Color

    var body: some View {
        HStack(spacing: 4) {
            Circle().fill(tint).frame(width: 7, height: 7)
            Text("\(count) \(label.lowercased())")
        }
        .font(.caption)
        .foregroundStyle(count == 0 ? .secondary : .primary)
    }
}

private struct StatusDistributionBar: View {
    let summary: StatusSummary

    var body: some View {
        GeometryReader { proxy in
            HStack(spacing: 1) {
                segment(summary.ok, color: .green, width: proxy.size.width)
                segment(summary.offline, color: .gray, width: proxy.size.width)
                segment(summary.brokenCount, color: .orange, width: proxy.size.width)
            }
        }
        .clipShape(Capsule())
        .accessibilityHidden(true)
    }

    private func segment(_ count: Int, color: Color, width: CGFloat) -> some View {
        color.frame(width: summary.total > 0 ? width * CGFloat(count) / CGFloat(summary.total) : 0)
    }
}

/// The fail-closed card shown on contract mismatch or CLI failure.
struct GateCard: View {
    let icon: String
    let tint: Color
    let title: String
    let detail: String
    let actionTitle: String
    let action: () -> Void

    var body: some View {
        VStack(alignment: .leading, spacing: 6) {
            Label(title, systemImage: icon)
                .font(.headline)
                .foregroundStyle(tint)
            Text(detail).font(.caption).foregroundStyle(.secondary)
            Button(actionTitle, action: action)
        }
        .padding(10)
        .frame(maxWidth: .infinity, alignment: .leading)
        .background(tint.opacity(0.08), in: RoundedRectangle(cornerRadius: 8))
        .accessibilityElement(children: .combine)
    }
}
