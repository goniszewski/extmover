import SwiftUI

/// Shared UI building blocks added for the rival-UI gap closure.
/// Design language matches the research notes: monospaced numerals for
/// sizes/speeds/paths, orange accent for progress/warnings, card-based
/// layout with continuous corner radius, three button tiers.

// MARK: - Monospaced number text

/// Font size tier for monospaced numeric text.
enum MonoSize {
    case caption2
    case caption
    case body

    var pointSize: CGFloat {
        switch self {
        case .caption2: return 10
        case .caption: return 11
        case .body: return 13
        }
    }
}

/// Sizes, speeds, paths, percentages, and file counts always render in a
/// monospaced design so columns of numbers align and scan cleanly.
/// Mirrors the rival pattern: `50.3 MB/s · 28 sec left`, `843 KB of 2 MB`.
struct MonoText: View {
    let text: String
    var size: MonoSize = .body
    var color: Color = .primary
    var weight: Font.Weight = .regular

    init(_ text: String, size: MonoSize = .body, color: Color = .primary, weight: Font.Weight = .regular) {
        self.text = text
        self.size = size
        self.color = color
        self.weight = weight
    }

    var body: some View {
        Text(text)
            .font(.system(size: size.pointSize, design: .monospaced))
            .fontWeight(weight)
            .foregroundStyle(color)
    }
}

/// Convenience: format a byte count as a monospaced text view.
func monoBytes(_ bytes: Int64, color: Color = .secondary) -> some View {
    MonoText(DiskCard.bytes(bytes), size: MonoSize.caption, color: color)
}

// MARK: - Conflict alert banner (Gap 7)

/// Full-width alert card shown at the top of the popover and manager when
/// any entry needs a decision. Mirrors the rival pattern: description text
/// + inline action button. Tapping the action opens the Manager filtered
/// to the broken entries.
struct ConflictBanner: View {
    let brokenCount: Int
    let offlineCount: Int
    let actionTitle: String
    let action: () -> Void

    var body: some View {
        HStack(spacing: 10) {
            Image(systemName: "exclamationmark.triangle.fill")
                .foregroundStyle(.orange)
                .font(.title3)
            VStack(alignment: .leading, spacing: 2) {
                Text(headline)
                    .font(.subheadline)
                    .fontWeight(.semibold)
                Text(subline)
                    .font(.caption)
                    .foregroundStyle(.secondary)
            }
            Spacer()
            Button(actionTitle, action: action)
                .controlSize(.small)
        }
        .padding(10)
        .frame(maxWidth: .infinity, alignment: .leading)
        .background(.orange.opacity(0.10), in: RoundedRectangle(cornerRadius: 10))
        .overlay {
            RoundedRectangle(cornerRadius: 10)
                .stroke(.orange.opacity(0.30), lineWidth: 1)
        }
        .accessibilityElement(children: .combine)
        .accessibilityLabel("\(headline). \(subline)")
    }

    private var headline: String {
        brokenCount == 1 ? "1 link needs attention" : "\(brokenCount) links need attention"
    }

    private var subline: String {
        if offlineCount > 0 {
            return "Broken links need a decision. \(offlineCount) sleeping on offline disks."
        }
        return "Broken links need a decision. Open Manager to review."
    }
}

// MARK: - Error banner (Gap 14)

/// Dismissible error card with an optional recovery action. Mirrors the
/// rival pattern: red dot + title + explanation + `[Try again]` + `✕`.
struct ErrorBanner: View {
    let title: String
    let detail: String
    var recoveryTitle: String? = nil
    var recovery: (() -> Void)? = nil
    var onDismiss: () -> Void

    var body: some View {
        HStack(spacing: 10) {
            Circle().fill(.red).frame(width: 8, height: 8)
            VStack(alignment: .leading, spacing: 2) {
                Text(title)
                    .font(.subheadline)
                    .fontWeight(.semibold)
                Text(detail)
                    .font(.caption)
                    .foregroundStyle(.secondary)
                    .lineLimit(3)
            }
            Spacer()
            if let recoveryTitle, let recovery {
                Button(recoveryTitle, action: recovery)
                    .controlSize(.small)
            }
            Button {
                onDismiss()
            } label: {
                Image(systemName: "xmark")
                    .foregroundStyle(.secondary)
            }
            .buttonStyle(.plain)
            .help("Dismiss")
            .accessibilityLabel("Dismiss error")
        }
        .padding(10)
        .frame(maxWidth: .infinity, alignment: .leading)
        .background(.red.opacity(0.08), in: RoundedRectangle(cornerRadius: 10))
        .overlay {
            RoundedRectangle(cornerRadius: 10)
                .stroke(.red.opacity(0.25), lineWidth: 1)
        }
        .accessibilityElement(children: .combine)
    }
}

// MARK: - Empty state (Gap 11)

/// Icon + title + explanation + optional action. Replaces text-only empty
/// states across the app.
struct EmptyStateView: View {
    let icon: String
    let title: String
    let detail: String
    var actionTitle: String? = nil
    var action: (() -> Void)? = nil

    var body: some View {
        VStack(spacing: 12) {
            Image(systemName: icon)
                .font(.system(size: 36))
                .foregroundStyle(.tertiary)
            Text(title)
                .font(.headline)
            Text(detail)
                .font(.caption)
                .foregroundStyle(.secondary)
                .multilineTextAlignment(.center)
                .frame(maxWidth: 320)
            if let actionTitle, let action {
                Button(actionTitle, action: action)
                    .controlSize(.regular)
            }
        }
        .frame(maxWidth: .infinity)
        .padding(.vertical, 28)
        .padding(.horizontal, 20)
        .background(.quinary, in: RoundedRectangle(cornerRadius: 12))
        .accessibilityElement(children: .combine)
    }
}

// MARK: - Big-number stat (Gap 10)

/// Large orange numeral + label, mirroring the rival pattern:
/// `1.4 GB` (large) `you could free` (caption).
struct BigStat: View {
    let value: String
    let label: String
    var tint: Color = .orange

    var body: some View {
        HStack(alignment: .firstTextBaseline, spacing: 6) {
            Text(value)
                .font(.system(size: 32, weight: .bold, design: .rounded))
                .foregroundStyle(tint)
            Text(label)
                .font(.subheadline)
                .foregroundStyle(.secondary)
        }
        .accessibilityElement(children: .combine)
        .accessibilityLabel("\(value) \(label)")
    }
}

// MARK: - Improved DiskCard with capacity bar + eject (Gaps 3, 15)

/// Disk capacity card with a prominent capacity bar, free-space text in
/// monospaced numerals, tracked-link count, and an optional eject button.
/// Used in both the popover and the manager sidebar.
struct DiskCapacityCard: View {
    let volume: DiskVolume
    let trackedLinks: Int
    let movedBytes: Int64?
    var onEject: (() -> Void)? = nil

    var body: some View {
        VStack(alignment: .leading, spacing: 6) {
            HStack(spacing: 6) {
                Image(systemName: "externaldrive")
                    .foregroundStyle(.secondary)
                Text(volume.name)
                    .fontWeight(.medium)
                Spacer()
                MonoText(freeLabel, size: MonoSize.caption, color: .secondary)
                if let onEject {
                    Button {
                        onEject()
                    } label: {
                        Image(systemName: "eject")
                            .foregroundStyle(.secondary)
                    }
                    .buttonStyle(.plain)
                    .help("Eject \(volume.name)")
                    .accessibilityLabel("Eject \(volume.name)")
                }
            }
            // Capacity bar: filled portion = used, tinted orange when >90%.
            GeometryReader { proxy in
                ZStack(alignment: .leading) {
                    Capsule().fill(.quaternary)
                    Capsule()
                        .fill(usedFraction > 0.9 ? .orange : .accentColor)
                        .frame(width: proxy.size.width * CGFloat(min(usedFraction, 1.0)))
                }
            }
            .frame(height: 6)
            .accessibilityHidden(true)
            HStack {
                MonoText("\(DiskCard.bytes(volume.freeBytes)) free of \(DiskCard.bytes(volume.totalBytes))",
                         size: MonoSize.caption2, color: .secondary)
                Spacer()
                if let movedBytes, movedBytes > 0 {
                    MonoText("\(DiskCard.bytes(movedBytes)) moved", size: MonoSize.caption2, color: .secondary)
                }
                Text(pluralizedLinks)
                    .font(.caption2)
                    .foregroundStyle(.secondary)
            }
        }
        .padding(10)
        .background(.quinary, in: RoundedRectangle(cornerRadius: 10))
        .accessibilityElement(children: .combine)
        .accessibilityLabel("\(volume.name): \(freeLabel), \(pluralizedLinks)")
    }

    private var usedFraction: Double {
        guard volume.totalBytes > 0 else { return 0 }
        return Double(volume.totalBytes - volume.freeBytes) / Double(volume.totalBytes)
    }

    private var freeLabel: String {
        guard volume.totalBytes > 0 else { return "unknown free" }
        let pct = Int((Double(volume.freeBytes) / Double(volume.totalBytes) * 100).rounded())
        return "\(pct)% free"
    }

    private var pluralizedLinks: String {
        trackedLinks == 1 ? "1 link" : "\(trackedLinks) links"
    }
}

// MARK: - Recently moved row (Gap 8)

/// Compact row for the "Recently moved" list in the popover.
/// Icon + name + `to <disk> · <size>` in monospaced numerals.
struct RecentlyMovedRow: View {
    let item: StatusEntry

    var body: some View {
        HStack(spacing: 8) {
            Image(systemName: iconForKind)
                .foregroundStyle(.secondary)
                .frame(width: 20)
            Text(item.sourceName)
                .lineLimit(1)
            Spacer()
            MonoText("to \(item.diskName) · \(DiskCard.bytes(item.recordedSizeBytes))",
                     size: MonoSize.caption2, color: .secondary)
        }
        .padding(.vertical, 4)
        .accessibilityElement(children: .combine)
        .accessibilityLabel("\(item.sourceName), moved to \(item.diskName), \(DiskCard.bytes(item.recordedSizeBytes))")
    }

    private var iconForKind: String {
        switch item.sourceKind {
        case "app": return "app.grid"
        case "directory": return "folder"
        default: return "doc"
        }
    }
}

// MARK: - Section header

/// Section header with trailing metadata, matching the rival pattern:
/// `On Dev` (semibold caption) ... `6 · 66.1 MB` (monospaced caption).
struct SectionHeader: View {
    let title: String
    var metadata: String? = nil

    var body: some View {
        HStack {
            Text(title)
                .font(.caption)
                .fontWeight(.semibold)
                .foregroundStyle(.secondary)
            Spacer()
            if let metadata {
                MonoText(metadata, size: MonoSize.caption2, color: .secondary)
            }
        }
        .accessibilityElement(children: .ignore)
        .accessibilityLabel(metadata.map { "\(title): \($0)" } ?? title)
    }
}
