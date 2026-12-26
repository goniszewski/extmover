import SwiftUI
import UniformTypeIdentifiers

/// Compact status-item summary. Full per-entry and per-disk detail belongs
/// in Manager so a large registry never turns the panel into a tall window.
/// Fail-closed: without a passed handshake only the gate card is shown.
///
/// Layout follows the rival research patterns: conflict banner at top,
/// disk capacity bars, big-number stats, categorized groups, recently
/// moved, and a footer with Open Manager / Eject / Quit.
///
/// The panel also accepts drag-and-drop of files/folders (Gap 2): dropping
/// items onto the panel opens the Manager's Transfer view with those paths
/// pre-loaded for confirmation.
struct PanelView: View {
    @EnvironmentObject private var app: AppState
    var openManager: () -> Void = { AppDelegate.openManagerWindow() }

    /// Dismissed error banners (by identifier) so a transient failure
    /// does not reappear on every render.
    @State private var dismissedErrors: Set<String> = []
    /// Whether a drag is currently hovering over the panel.
    @State private var isDropTargeted = false
    /// Disk pending eject confirmation. Nil means no dialog is shown.
    @State private var pendingEject: DiskVolume? = nil

    var body: some View {
        VStack(alignment: .leading, spacing: 10) {
            header
            Divider()
            gate
            if app.phase == .ready {
                ScrollView {
                    VStack(alignment: .leading, spacing: 12) {
                        errorBanners
                        conflictBanner
                        verdict
                        diskCards
                        statusSummary
                        recentlyMoved
                        Divider()
                        footer
                    }
                }
            }
        }
        .padding(12)
        .frame(width: 372)
        .background(
            isDropTargeted
                ? DesignSystem.accent.opacity(0.06)
                : Color.clear
        )
        .overlay {
            if isDropTargeted {
                RoundedRectangle(cornerRadius: 10)
                    .strokeBorder(style: StrokeStyle(lineWidth: 2, dash: [6, 4]))
                    .foregroundStyle(DesignSystem.accent)
            }
        }
        .onDrop(of: [.fileURL], isTargeted: $isDropTargeted) { providers in
            handleDrop(providers)
        }
        .sheet(item: $pendingEject) { volume in
            EjectConfirmationDialog(volume: volume) {
                app.ejectDisk(mountPoint: volume.mountPoint, name: volume.name)
                pendingEject = nil
            } onCancel: {
                pendingEject = nil
            }
        }
        .accessibilityElement(children: .contain)
    }

    /// Handles dropped file URLs: stores paths in AppState and opens the
    /// Manager so the Transfer view can show them for confirmation.
    private func handleDrop(_ providers: [NSItemProvider]) -> Bool {
        var handled = false
        for provider in providers where provider.hasItemConformingToTypeIdentifier(UTType.fileURL.identifier) {
            provider.loadItem(forTypeIdentifier: UTType.fileURL.identifier, options: nil) { item, _ in
                guard let data = item as? Data,
                      let url = URL(dataRepresentation: data, relativeTo: nil) else { return }
                DispatchQueue.main.async {
                    app.pendingDropPaths.append(url.path)
                    openManager()
                }
            }
            handled = true
        }
        return handled
    }

    // MARK: - Header

    private var header: some View {
        HStack(spacing: 6) {
            Image(systemName: "externaldrive").font(.headline)
            Text("Extmover").font(.headline)
            // Target disk + free space, mirroring the rival header pattern.
            if let disk = primaryDisk {
                Circle().fill(DesignSystem.success).frame(width: 6, height: 6)
                MonoText("\(disk.name) · \(DiskCard.bytes(disk.freeBytes)) free",
                         size: MonoSize.caption2, color: .secondary)
            }
            Spacer()
            LastCheckedLabel(date: app.lastChecked, isRefreshing: app.isRefreshing)
            Button {
                Task { await app.refresh() }
            } label: {
                Image(systemName: "arrow.clockwise")
            }
            .keyboardShortcut("r", modifiers: .command)
            .disabled(app.phase != .ready)
            .help("Refresh status (⌘R)")
            .accessibilityLabel("Refresh status")
        }
    }

    private var primaryDisk: DiskVolume? {
        app.disks?.disks.first
    }

    // MARK: - Gate (fail-closed)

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
                Task { await app.retryHandshake() }
            }
        case let .failed(message):
            GateCard(
                icon: "xmark.shield.fill",
                tint: .red,
                title: "Bundled CLI unavailable",
                detail: message,
                actionTitle: "Retry handshake"
            ) {
                Task { await app.retryHandshake() }
            }
        case .ready:
            EmptyView()
        }
    }

    // MARK: - Error banners (Gap 14)

    @ViewBuilder
    private var errorBanners: some View {
        if case let .failed(failure) = app.writePhase {
            let id = String(describing: failure)
            if !dismissedErrors.contains(id) {
                ErrorBanner(
                    title: "Operation failed",
                    detail: describeFailure(failure),
                    recoveryTitle: "Try again",
                    recovery: {
                        dismissedErrors.insert(id)
                        app.clearWritePhase()
                        openManager()
                    },
                    onDismiss: { dismissedErrors.insert(id) }
                )
            }
        }
        if let refusal = app.ejectRefusal {
            ErrorBanner(
                title: "Eject refused",
                detail: refusal,
                onDismiss: { app.clearEjectRefusal() }
            )
        }
    }

    private func describeFailure(_ failure: WriteFailure) -> String {
        switch failure {
        case let .refused(reason): return reason
        case let .noEnvelope(_, stderr):
            return stderr.isEmpty ? "The CLI produced no readable response." : stderr
        case let .unavailable(reason):
            switch reason {
            case let .launchFailed(path, _): return "CLI not found at \(path)"
            case let .refusedSource(source): return "Refused argument: \(source)"
            case .timedOut: return "The operation timed out."
            case let .outputOverflow(limit): return "Output exceeded \(limit) bytes."
            case .cancelled: return "The operation was cancelled."
            }
        }
    }

    // MARK: - Conflict banner (Gap 7)

    @ViewBuilder
    private var conflictBanner: some View {
        if let summary = app.status?.summary, summary.brokenCount > 0 {
            ConflictBanner(
                brokenCount: summary.brokenCount,
                offlineCount: summary.offline,
                actionTitle: "Review…"
            ) {
                openManager()
            }
        }
    }

    // MARK: - Verdict

    @ViewBuilder
    private var verdict: some View {
        if let summary = app.status?.summary {
            VerdictHeader(summary: summary)
        }
    }

    // MARK: - Disk capacity cards (Gap 3)

    @ViewBuilder
    private var diskCards: some View {
        if let volumes = app.disks?.disks {
            if volumes.isEmpty {
                noDiskLine
            } else {
                VStack(alignment: .leading, spacing: 8) {
                    ForEach(volumes, id: \.uuid) { volume in
                        DiskCapacityCard(
                            volume: volume,
                            trackedLinks: trackedLinks(on: volume),
                            movedBytes: movedBytes(on: volume),
                            onEject: { pendingEject = volume }
                        )
                    }
                }
            }
        }
    }

    /// The no-disk state keeps its volume slot: when the CLI reports no
    /// external disks (none attached or every disk asleep) the panel still
    /// says so in one concise line, followed by the tracked-link count
    /// that survives on asleep disks. An empty registry adds no link
    /// count. This line was a deliberate fix (1c8e26c) that the disk-card
    /// redesign accidentally dropped; the cards above cover the
    /// with-disks state, this covers the no-disk state.
    private var noDiskLine: some View {
        let headline = "No external disks mounted"
        let links = app.status?.entries.count ?? 0
        let detail: String? = {
            guard links > 0 else { return nil }
            return links == 1 ? "1 tracked link" : "\(links) tracked links"
        }()
        return HStack {
            Label(headline, systemImage: "externaldrive")
            Spacer()
            if let detail {
                Text(detail)
            }
        }
        .font(.caption)
        .foregroundStyle(.secondary)
        .accessibilityElement(children: .ignore)
        .accessibilityLabel(detail.map { "\(headline), \($0)" } ?? headline)
    }

    private func trackedLinks(on volume: DiskVolume) -> Int {
        app.status?.entries.filter { $0.diskUUID == volume.uuid }.count ?? 0
    }

    private func movedBytes(on volume: DiskVolume) -> Int64? {
        let entries = app.status?.entries.filter { $0.diskUUID == volume.uuid } ?? []
        guard !entries.isEmpty else { return nil }
        return entries.reduce(0) { $0 + $1.recordedSizeBytes }
    }

    // MARK: - Status summary with big-stat (Gap 10)

    @ViewBuilder
    private var statusSummary: some View {
        if let summary = app.status?.summary {
            VStack(alignment: .leading, spacing: 8) {
                // Big-number stat: total moved to external disks.
                let totalMoved = app.status?.entries.reduce(0) { $0 + $1.recordedSizeBytes } ?? 0
                if totalMoved > 0 {
                    BigStat(value: DiskCard.bytes(totalMoved), label: "moved to external disks")
                }
                StatusDistributionBar(summary: summary)
                    .frame(height: 7)
                HStack(spacing: 12) {
                    SummaryCount(label: "Linked", count: summary.ok, tint: .green)
                    SummaryCount(label: "Sleeping", count: summary.offline, tint: .secondary)
                    SummaryCount(label: "Broken", count: summary.brokenCount,
                                 tint: summary.brokenCount > 0 ? DesignSystem.warning : .secondary)
                }
            }
        }
    }

    // MARK: - Recently moved (Gap 8)

    @ViewBuilder
    private var recentlyMoved: some View {
        if let entries = app.status?.entries, !entries.isEmpty {
            let recent = entries
                .sorted { $0.movedAt > $1.movedAt }
                .prefix(5)
            if !recent.isEmpty {
                VStack(alignment: .leading, spacing: 4) {
                    SectionHeader(title: "Recently moved",
                                  metadata: "\(entries.count) total")
                    ForEach(recent, id: \.id) { entry in
                        RecentlyMovedRow(item: entry)
                    }
                }
            }
        }
    }

    // MARK: - Footer

    private var footer: some View {
        HStack {
            Button("Open Manager", action: openManager)
                .keyboardShortcut("o", modifiers: .command)
                .buttonStyle(.borderedProminent)
                .controlSize(.small)
            Spacer()
            Button("Settings…") { SystemScenes.openSettings() }
                .keyboardShortcut(",", modifiers: .command)
                .controlSize(.small)
            Button("Quit") { NSApplication.shared.terminate(nil) }
                .keyboardShortcut("q", modifiers: .command)
                .controlSize(.small)
        }
    }
}

// MARK: - Supporting types (moved from private in original)

private struct SummaryCount: View {
    let label: String
    let count: Int
    let tint: Color

    var body: some View {
        HStack(spacing: 4) {
            Circle().fill(tint).frame(width: 7, height: 7)
            MonoText("\(count)", size: MonoSize.caption, color: count == 0 ? .secondary : .primary)
            Text(label.lowercased())
                .font(.caption)
                .foregroundStyle(count == 0 ? .secondary : .primary)
        }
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
