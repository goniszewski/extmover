import SwiftUI

/// Content of the MenuBarExtra `.window` panel: verdict, per-entry state
/// rows, disk capacity, and the four actions (Refresh, Open Manager,
/// Settings, Quit). Fail-closed: without a passed handshake only the gate
/// card is shown — never stale or unverified status.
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
                entryRows
                diskSection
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

    private var entryRows: some View {
        VStack(alignment: .leading, spacing: 6) {
            ForEach(Array((app.status?.entries ?? []).enumerated()), id: \.element.id) { _, entry in
                HStack(alignment: .top, spacing: 8) {
                    StateChip(entry: entry)
                    VStack(alignment: .leading, spacing: 1) {
                        Text(entry.sourceName).fontWeight(.medium)
                        Text(entry.diskName).font(.caption).foregroundStyle(.secondary)
                        ForEach(entry.warningTexts, id: \.self) { warning in
                            Text(warning).font(.caption2).foregroundStyle(.secondary)
                        }
                    }
                    Spacer()
                    Text(DiskCard.bytes(entry.recordedSizeBytes))
                        .font(.caption)
                        .foregroundStyle(.secondary)
                }
                .padding(.vertical, 2)
                .accessibilityElement(children: .combine)
                .accessibilityLabel("\(entry.sourceName), \(StateChip(entry: entry).label), disk \(entry.diskName), \(DiskCard.bytes(entry.recordedSizeBytes))")
            }
            if (app.status?.entries ?? []).isEmpty {
                Text("No links tracked yet.").foregroundStyle(.secondary)
            }
        }
    }

    @ViewBuilder
    private var diskSection: some View {
        if let disks = app.disks, !disks.disks.isEmpty {
            VStack(alignment: .leading, spacing: 6) {
                Text("Disks").font(.caption).fontWeight(.semibold).foregroundStyle(.secondary)
                ForEach(disks.disks, id: \.uuid) { volume in
                    DiskCard(volume: volume, trackedLinks: trackedLinks(on: volume))
                }
            }
        }
    }

    private var footer: some View {
        HStack {
            Button("Open Manager") { openWindow(id: "manager") }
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
