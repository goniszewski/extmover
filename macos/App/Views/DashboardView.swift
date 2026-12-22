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
    /// Off-screen renderers (ImageRenderer) draw ScrollView content
    /// blank; the debug capture sets this false to render the same
    /// content directly and drives the data loading explicitly.
    var wrapsInScrollView = true
    /// The suggestion whose Quick move popover is presented, if any.
    @State private var quickMoveSuggestion: AppState.SpaceSuggestion?

    private var writeInFlight: Bool {
        if case .running = state.writePhase { return true }
        return false
    }

    /// Why Quick move is disabled right now, nil when it can run. The
    /// button stays visible but disabled with this as its tooltip —
    /// never a silent no-op.
    private var quickMoveDisabledReason: String? {
        if writeInFlight { return "A write operation is already running — wait for it to finish." }
        if state.disks?.disks.isEmpty ?? true { return "No external disk is mounted." }
        if !state.canRunWrites { return "Write operations are unavailable (CLI not ready)." }
        return nil
    }

    var body: some View {
        if wrapsInScrollView {
            ScrollViewReader { proxy in
                ScrollView {
                    contentStack {
                        withAnimation(.easeInOut(duration: 0.25)) {
                            proxy.scrollTo("suggestions", anchor: .top)
                        }
                    }
                }
                .onAppear { loadOnAppear() }
            }
        } else {
            contentStack(scrollToSuggestions: {})
        }
    }

    private func contentStack(scrollToSuggestions: @escaping () -> Void) -> some View {
        VStack(alignment: .leading, spacing: 16) {
            headlineSection(scrollToSuggestions: scrollToSuggestions)
            suggestionsSection.id("suggestions")
            activitySection
            diskHealthSection
        }
        .padding(14)
        .frame(maxWidth: .infinity, alignment: .leading)
    }

    private func loadOnAppear() {
        // Auto-measure only when nothing was ever measured: a fresh
        // survey walks multi-GB caches, so re-running it on every
        // appearance would hammer the disk. Re-measuring is an
        // explicit action (Measure again / Try again).
        if state.presetSizes == nil, case .idle = state.presetSizesPhase {
            state.loadPresetSizes()
        }
        state.loadActivityFeed()
    }

    // MARK: - Headline

    private var headlineColor: Color {
        switch state.presetSizesPhase {
        case .failed: return DesignSystem.warning
        default: return DesignSystem.accent
        }
    }

    private var headlineSymbol: String {
        switch state.presetSizesPhase {
        case .measuring: return "magnifyingglass"
        case .failed: return "exclamationmark.triangle"
        default: return "externaldrive.badge.plus"
        }
    }

    private func headlineSection(scrollToSuggestions: @escaping () -> Void) -> some View {
        HStack(alignment: .center, spacing: 16) {
            ZStack {
                Circle()
                    .fill(headlineColor.opacity(0.12))
                    .frame(width: 64, height: 64)
                Image(systemName: headlineSymbol)
                    .font(.system(size: 28))
                    .foregroundStyle(headlineColor)
            }
            VStack(alignment: .leading, spacing: 4) {
                headlineContent
            }
            Spacer()
            // The donut only exists when both numbers are real: a
            // measured reclaimable total and the internal volume's used
            // bytes. Otherwise the right side stays empty.
            if let bytes = state.potentialFreeBytes,
               let internalVolume = state.disks?.internalVolume,
               let slices = DonutSplit.slices(reclaimable: bytes,
                                              used: internalVolume.usedBytes) {
                ReclaimDonutChart(slices: slices,
                                  onSelectReclaimable: scrollToSuggestions)
            }
        }
        .padding(16)
        .extTintedCard(color: headlineColor)
    }

    @ViewBuilder
    private var headlineContent: some View {
        switch state.presetSizesPhase {
        case let .measuring(measured, total, currentName):
            Text("Measuring relocation candidates…")
                .font(DesignSystem.display(18))
            if total > 0 {
                ProgressView(value: Double(measured), total: Double(total))
                    .progressViewStyle(.linear)
                    .tint(DesignSystem.accent)
                    .frame(width: 260)
                Text(progressCaption(measured: measured, total: total, currentName: currentName))
                    .font(.caption)
                    .foregroundStyle(.secondary)
                    .lineLimit(1)
            } else {
                HStack(spacing: 8) {
                    ProgressView()
                        .controlSize(.small)
                    Text("Scanning this Mac for known caches and data…")
                        .font(.caption)
                        .foregroundStyle(.secondary)
                }
            }
        case let .failed(message):
            Text("Measurement didn't finish")
                .font(DesignSystem.display(18))
            Text(message)
                .font(.caption)
                .foregroundStyle(.secondary)
                .lineLimit(3)
                .frame(maxWidth: 420, alignment: .leading)
            Button("Try again") { state.loadPresetSizes() }
                .controlSize(.small)
        case .idle, .loaded:
            if let bytes = state.potentialFreeBytes {
                Text("You could free \(DiskCard.bytes(bytes))")
                    .font(DesignSystem.display(24))
                if let internalVolume = state.disks?.internalVolume {
                    Text("out of \(DiskCard.bytes(internalVolume.usedBytes)) used on this Mac")
                        .font(.caption)
                        .foregroundStyle(.secondary)
                } else {
                    Text("in known safe-to-relocate locations detected on this Mac")
                        .font(.caption)
                        .foregroundStyle(.secondary)
                }
            } else if state.presetSizesPhase == .loaded {
                Text("No reclaimable space measured")
                    .font(DesignSystem.display(18))
                Text("No known safe-to-relocate data with measurable size was found on this Mac.")
                    .font(.caption)
                    .foregroundStyle(.secondary)
                Button("Measure again") { state.loadPresetSizes() }
                    .controlSize(.small)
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
    }

    /// Candidate-granularity progress caption: the only honest
    /// percentage here — a candidate's byte total is unknown until its
    /// walk finishes, so the fraction counts measured candidates.
    private func progressCaption(measured: Int, total: Int, currentName: String) -> String {
        let percent = Int((Double(measured) / Double(total) * 100).rounded())
        var caption = "\(measured) of \(total) measured (\(percent)%)"
        if !currentName.isEmpty {
            caption += " — \(currentName)"
        }
        return caption
    }

    // MARK: - Suggestions

    private var suggestionsMetadata: String? {
        switch state.presetSizesPhase {
        case let .measuring(measured, total, _):
            guard state.presetSizes != nil else { return nil }
            return total > 0 ? "re-measuring \(measured)/\(total)" : "re-measuring…"
        case .failed:
            return state.presetSizes == nil ? nil : "last measurement failed"
        case .idle, .loaded:
            return state.suggestions.isEmpty ? nil : "\(state.suggestions.count) detected"
        }
    }

    private var suggestionsSection: some View {
        VStack(alignment: .leading, spacing: 8) {
            SectionHeader(title: "Suggestions", metadata: suggestionsMetadata)
            switch state.presetSizesPhase {
            case let .measuring(measured, total, _):
                if state.presetSizes == nil {
                    measuringPlaceholder(measured: measured, total: total)
                } else {
                    suggestionList
                }
            case let .failed(message):
                if state.presetSizes == nil {
                    failurePlaceholder(message)
                } else {
                    suggestionList
                }
            case .idle, .loaded:
                if state.suggestions.isEmpty {
                    Text(state.presetSizes == nil
                         ? "Not measured yet — use Measure now above."
                         : "No known relocation candidates detected on this Mac.")
                        .font(.caption)
                        .foregroundStyle(.secondary)
                } else {
                    suggestionList
                }
            }
        }
    }

    /// The icon legend, shown above the rows whenever suggestions are
    /// listed. The icons encode regenerability; each row's icon and
    /// badge also carry a hover tooltip with the full explanation
    /// (SpaceSuggestion.iconHelpText).
    private var legendRow: some View {
        HStack(spacing: 16) {
            Label {
                Text("regenerable — comes back on its own")
            } icon: {
                Image(systemName: "arrow.clockwise.circle")
                    .foregroundStyle(DesignSystem.success)
            }
            Label {
                Text("not regenerable — won't come back automatically")
            } icon: {
                Image(systemName: "folder.circle")
                    .foregroundStyle(.secondary)
            }
            Spacer()
        }
        .font(.caption2)
        .foregroundStyle(.secondary)
    }

    private var suggestionList: some View {
        VStack(alignment: .leading, spacing: 8) {
            legendRow
            suggestionRows
        }
        .popover(item: $quickMoveSuggestion) { suggestion in
            QuickMovePopover(state: state, suggestion: suggestion)
        }
    }

    private var suggestionRows: some View {
        ForEach(state.suggestions) { suggestion in
            suggestionRow(suggestion)
        }
    }

    /// Skeleton placeholder rows while the first measurement runs:
    /// the area never sits blank and never implies fresh data.
    private func measuringPlaceholder(measured: Int, total: Int) -> some View {
        VStack(alignment: .leading, spacing: 8) {
            HStack(spacing: 8) {
                ProgressView()
                    .controlSize(.small)
                Text(total > 0
                     ? "Measuring candidates — \(measured) of \(total) done…"
                     : "Scanning this Mac for known relocation candidates…")
                    .font(.caption)
                    .foregroundStyle(.secondary)
            }
            ForEach(0..<3, id: \.self) { _ in
                skeletonRow
            }
        }
    }

    private var skeletonRow: some View {
        HStack(spacing: 10) {
            Image(systemName: "folder.circle")
                .frame(width: 20)
            VStack(alignment: .leading, spacing: 2) {
                Text("Relocation candidate placeholder")
                    .font(.subheadline)
                    .lineLimit(1)
                Text("/Users/placeholder/Library/Caches")
                    .font(.caption2)
                    .lineLimit(1)
            }
            Spacer()
            Text("00.0 GB")
                .font(.caption)
        }
        .padding(10)
        .extCard()
        .redacted(reason: .placeholder)
    }

    private func failurePlaceholder(_ message: String) -> some View {
        HStack(spacing: 10) {
            Image(systemName: "exclamationmark.triangle")
                .foregroundStyle(DesignSystem.warning)
            VStack(alignment: .leading, spacing: 2) {
                Text("Measurement failed")
                    .font(.subheadline)
                Text(message)
                    .font(.caption)
                    .foregroundStyle(.secondary)
                    .lineLimit(3)
            }
            Spacer()
            Button("Retry") { state.loadPresetSizes() }
                .controlSize(.small)
        }
        .padding(10)
        .extTintedCard(color: DesignSystem.warning)
    }

    private func suggestionRow(_ suggestion: AppState.SpaceSuggestion) -> some View {
        HStack(spacing: 10) {
            Image(systemName: suggestion.regenerable ? "arrow.clockwise.circle" : "folder.circle")
                .foregroundStyle(suggestion.regenerable ? DesignSystem.success : .secondary)
                .frame(width: 20)
                .help(suggestion.iconHelpText)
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
                            .help(suggestion.iconHelpText)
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
            Button("Move…") {
                quickMoveSuggestion = suggestion
            }
            .controlSize(.small)
            .disabled(quickMoveDisabledReason != nil)
            .help(quickMoveDisabledReason
                  ?? "Quick move: pick a destination and confirm — the data is copied and verified, and a symlink is left at the original path.")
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
            // Internal storage first: it is the capacity the headline
            // fraction refers to, and unlike the volumes below it is
            // never a move target.
            if let internalVolume = state.disks?.internalVolume {
                volumeCard(name: internalVolume.name, freeBytes: internalVolume.freeBytes,
                           totalBytes: internalVolume.totalBytes, badge: "Internal")
            }
            ForEach(state.disks?.disks ?? [], id: \.uuid) { volume in
                volumeCard(name: volume.name, freeBytes: volume.freeBytes,
                           totalBytes: volume.totalBytes, badge: nil)
            }
        }
    }

    private func volumeCard(name: String, freeBytes: Int64, totalBytes: Int64,
                            badge: String?) -> some View {
        VStack(alignment: .leading, spacing: 4) {
            HStack {
                Text(name)
                    .font(.caption)
                if let badge {
                    Text(badge)
                        .font(.caption2)
                        .padding(.horizontal, 5)
                        .padding(.vertical, 1)
                        .background(DesignSystem.accentLight, in: Capsule())
                        .foregroundStyle(DesignSystem.accent)
                }
                Spacer()
                MonoText("\(DiskCard.bytes(freeBytes)) free of \(DiskCard.bytes(totalBytes))",
                         size: MonoSize.caption2, color: .secondary)
            }
            GeometryReader { geo in
                let used = totalBytes > 0
                    ? CGFloat(totalBytes - freeBytes) / CGFloat(totalBytes)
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
