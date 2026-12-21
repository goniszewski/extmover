import SwiftUI

/// Home view of the Manager window: a proactive summary of what could be
/// moved and what happened lately. All data comes from read-only CLI
/// commands through AppState's bounded seams — presets with measured
/// sizes, the global journal feed, and the status/disk snapshots the
/// app already refreshes.
///
/// The headline number is only shown when sizes were actually measured;
/// an unloaded or empty measurement renders as "not measured", never as
/// a fake zero.
struct DashboardView: View {
    @ObservedObject var state: AppState
    /// ManagerView owns the top-level tab selection; the dashboard asks
    /// it to switch when a suggestion is reviewed.
    var onReviewPath: (String) -> Void

    var body: some View {
        ScrollView {
            VStack(alignment: .leading, spacing: 16) {
                headlineSection
                suggestionsSection
                activitySection
                diskHealthSection
            }
            .padding(14)
            .frame(maxWidth: .infinity, alignment: .leading)
        }
        .onAppear {
            state.loadPresetSizes()
            state.loadActivityFeed()
        }
    }

    // MARK: - Headline

    private var headlineSection: some View {
        HStack(alignment: .center, spacing: 16) {
            ZStack {
                Circle()
                    .fill(DesignSystem.accentLight)
                    .frame(width: 64, height: 64)
                Image(systemName: "externaldrive.badge.plus")
                    .font(.system(size: 28))
                    .foregroundStyle(DesignSystem.accent)
            }
            VStack(alignment: .leading, spacing: 4) {
                if let bytes = state.potentialFreeBytes {
                    Text("You could free \(DiskCard.bytes(bytes))")
                        .font(DesignSystem.display(24))
                    Text("in known safe-to-relocate locations detected on this Mac")
                        .font(.caption)
                        .foregroundStyle(.secondary)
                } else {
                    Text("Relocation candidates not measured yet")
                        .font(DesignSystem.display(18))
                    Text("Measure detected presets to see what moving them would free.")
                        .font(.caption)
                        .foregroundStyle(.secondary)
                    Button("Measure now") { state.loadPresetSizes() }
                        .controlSize(.small)
                }
            }
            Spacer()
        }
        .padding(16)
        .extTintedCard(color: DesignSystem.accent)
    }

    // MARK: - Suggestions

    private var suggestionsSection: some View {
        VStack(alignment: .leading, spacing: 8) {
            SectionHeader(
                title: "Suggestions",
                metadata: state.suggestions.isEmpty ? nil : "\(state.suggestions.count) detected"
            )
            if state.suggestions.isEmpty {
                Text(state.presetSizes == nil
                     ? "Loading detected relocation candidates…"
                     : "No known relocation candidates detected on this Mac.")
                    .font(.caption)
                    .foregroundStyle(.secondary)
            } else {
                ForEach(state.suggestions) { suggestion in
                    suggestionRow(suggestion)
                }
            }
        }
    }

    private func suggestionRow(_ suggestion: AppState.SpaceSuggestion) -> some View {
        HStack(spacing: 10) {
            Image(systemName: suggestion.regenerable ? "arrow.clockwise.circle" : "folder.circle")
                .foregroundStyle(suggestion.regenerable ? DesignSystem.success : .secondary)
                .frame(width: 20)
            VStack(alignment: .leading, spacing: 2) {
                HStack(spacing: 6) {
                    Text(suggestion.name)
                        .font(.subheadline)
                        .lineLimit(1)
                    if suggestion.regenerable {
                        Text("regenerable")
                            .font(.caption2)
                            .padding(.horizontal, 5)
                            .padding(.vertical, 1)
                            .background(DesignSystem.successLight, in: Capsule())
                            .foregroundStyle(DesignSystem.success)
                    }
                }
                MonoText(suggestion.path, size: MonoSize.caption2, color: .secondary)
                    .lineLimit(1)
                    .truncationMode(.middle)
            }
            Spacer()
            MonoText(DiskCard.bytes(suggestion.sizeBytes), size: MonoSize.caption)
            Button("Review") {
                onReviewPath(suggestion.path)
            }
            .controlSize(.small)
        }
        .padding(10)
        .extCard()
    }

    // MARK: - Activity feed

    private var activitySection: some View {
        VStack(alignment: .leading, spacing: 8) {
            SectionHeader(title: "Recent activity", metadata: "from the journal")
            if let feed = state.activityFeed {
                let recent = feed.suffix(8).reversed()
                if recent.isEmpty {
                    Text("No operations recorded yet.")
                        .font(.caption)
                        .foregroundStyle(.secondary)
                } else {
                    ForEach(Array(recent.enumerated()), id: \.offset) { _, record in
                        HStack(spacing: 8) {
                            Image(systemName: icon(for: record.event))
                                .foregroundStyle(.secondary)
                                .frame(width: 18)
                            Text(record.event.capitalized)
                                .font(.caption)
                                .frame(width: 60, alignment: .leading)
                            MonoText((record.source as NSString).lastPathComponent,
                                     size: MonoSize.caption, color: .primary)
                                .lineLimit(1)
                                .truncationMode(.middle)
                            Spacer()
                            Text(record.at, style: .relative)
                                .font(.caption2)
                                .foregroundStyle(.tertiary)
                        }
                        .padding(.vertical, 3)
                    }
                }
            } else {
                Text("Loading activity…")
                    .font(.caption)
                    .foregroundStyle(.secondary)
            }
        }
    }

    private func icon(for event: String) -> String {
        switch event {
        case "move": return "arrow.right.circle"
        case "undo": return "arrow.uturn.left.circle"
        case "restore": return "arrow.down.circle"
        case "repair": return "wrench.and.screwdriver"
        case "import": return "tray.and.arrow.down"
        default: return "circle"
        }
    }

    // MARK: - Disk health

    private var diskHealthSection: some View {
        VStack(alignment: .leading, spacing: 8) {
            SectionHeader(title: "Disk health", metadata: "live snapshot")
            if let summary = state.status?.summary {
                HStack(spacing: 14) {
                    healthChip(count: summary.ok, label: "healthy", color: DesignSystem.success)
                    healthChip(count: summary.offline, label: "sleeping", color: .secondary)
                    healthChip(count: summary.brokenCount, label: "broken", color: DesignSystem.danger)
                    Spacer()
                }
            }
            ForEach(state.disks?.disks ?? [], id: \.uuid) { volume in
                VStack(alignment: .leading, spacing: 4) {
                    HStack {
                        Text(volume.name)
                            .font(.caption)
                        Spacer()
                        MonoText("\(DiskCard.bytes(volume.freeBytes)) free of \(DiskCard.bytes(volume.totalBytes))",
                                 size: MonoSize.caption2, color: .secondary)
                    }
                    GeometryReader { geo in
                        let used = volume.totalBytes > 0
                            ? CGFloat(volume.totalBytes - volume.freeBytes) / CGFloat(volume.totalBytes)
                            : 0
                        ZStack(alignment: .leading) {
                            Capsule().fill(Color.primary.opacity(0.08))
                            Capsule()
                                .fill(used > 0.9 ? DesignSystem.danger : DesignSystem.accent)
                                .frame(width: geo.size.width * min(max(used, 0), 1))
                        }
                    }
                    .frame(height: 6)
                }
                .padding(10)
                .extCard()
            }
        }
    }

    private func healthChip(count: Int, label: String, color: Color) -> some View {
        HStack(spacing: 4) {
            Circle().fill(color).frame(width: 8, height: 8)
            MonoText("\(count)", size: MonoSize.caption)
            Text(label)
                .font(.caption2)
                .foregroundStyle(.secondary)
        }
        .padding(.horizontal, 8)
        .padding(.vertical, 4)
        .background(color.opacity(0.10), in: Capsule())
    }
}
