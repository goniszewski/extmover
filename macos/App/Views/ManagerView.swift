import SwiftUI

/// The regular manager window (⌘O): the same read-only truth as the panel,
/// laid out as a table with disk capacity and warnings. Reachable even when
/// the menu bar extra is hidden, so nothing lives only behind the icon.
struct ManagerView: View {
    @EnvironmentObject private var app: AppState
    /// Off-screen renderers (ImageRenderer) draw ScrollView content blank;
    /// the debug capture sets this false to render the same content directly.
    var wrapsInScrollView = true

    var body: some View {
        VStack(alignment: .leading, spacing: 0) {
            toolbar
            Divider()
            if app.phase == .ready, let status = app.status {
                content(status)
                    .modifier(ScrollIfRequested(wrap: wrapsInScrollView))
            } else {
                gate
            }
        }
        .frame(minWidth: 620, minHeight: 380)
    }

    private func content(_ status: StatusReport) -> some View {
        VStack(alignment: .leading, spacing: 14) {
            VStack(alignment: .leading, spacing: 8) {
                Text("Links").font(.caption).fontWeight(.semibold).foregroundStyle(.secondary)
                ForEach(status.entries, id: \.id) { entry in
                    entryCard(entry)
                }
            }
            if let disks = app.disks, !disks.disks.isEmpty {
                VStack(alignment: .leading, spacing: 8) {
                    Text("Disks").font(.caption).fontWeight(.semibold).foregroundStyle(.secondary)
                    ForEach(disks.disks, id: \.uuid) { volume in
                        DiskCard(volume: volume, trackedLinks: trackedLinks(on: volume))
                    }
                }
            }
        }
        .padding(14)
        .frame(maxWidth: .infinity, alignment: .leading)
    }

    private struct ScrollIfRequested: ViewModifier {
        let wrap: Bool
        func body(content: Content) -> some View {
            if wrap {
                ScrollView { content }
            } else {
                content
            }
        }
    }

    private func entryCard(_ entry: StatusEntry) -> some View {
        VStack(alignment: .leading, spacing: 3) {
            HStack {
                StateChip(entry: entry)
                Text(entry.source).font(.system(.body, design: .monospaced)).textSelection(.enabled)
                Spacer()
                Text(DiskCard.bytes(entry.recordedSizeBytes)).foregroundStyle(.secondary)
            }
            Text("→ \(entry.externalPath) · disk \(entry.diskName)\(entry.diskMounted ? "" : " (not mounted)") · moved \(entry.movedAt.formatted(date: .abbreviated, time: .omitted))")
                .font(.caption)
                .foregroundStyle(.secondary)
                .lineLimit(2)
            ForEach(entry.warningTexts, id: \.self) { warning in
                Label(warning, systemImage: "info.circle")
                    .font(.caption2)
                    .foregroundStyle(.secondary)
            }
        }
        .padding(8)
        .background(.quinary, in: RoundedRectangle(cornerRadius: 8))
        .accessibilityElement(children: .combine)
    }

    private var toolbar: some View {
        HStack {
            Text("Extmover Manager").font(.headline)
            LastCheckedLabel(date: app.lastChecked, isRefreshing: app.isRefreshing)
            Spacer()
            Button("Refresh") { app.refresh() }
                .keyboardShortcut("r", modifiers: .command)
                .disabled(app.phase != .ready)
        }
        .padding(10)
    }

    @ViewBuilder
    private var gate: some View {
        switch app.phase {
        case .handshaking:
            Text("Checking bundled CLI…").foregroundStyle(.secondary).padding()
        case let .contractMismatch(expected, received):
            VStack(alignment: .leading, spacing: 8) {
                GateCard(icon: "exclamationmark.shield.fill", tint: .red,
                         title: "Contract version mismatch",
                         detail: "This app expects contract v\(expected); the bundled CLI reports v\(received). Operation surfaces are disabled until they match.",
                         actionTitle: "Retry handshake") { app.retryHandshake() }
            }
            .padding()
        case let .failed(message):
            VStack(alignment: .leading, spacing: 8) {
                GateCard(icon: "xmark.shield.fill", tint: .red,
                         title: "Bundled CLI unavailable",
                         detail: message,
                         actionTitle: "Retry handshake") { app.retryHandshake() }
            }
            .padding()
        case .ready:
            EmptyView()
        }
    }

    private func trackedLinks(on volume: DiskVolume) -> Int {
        app.status?.entries.filter { $0.diskUUID == volume.uuid }.count ?? 0
    }
}
