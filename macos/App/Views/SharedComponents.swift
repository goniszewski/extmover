import SwiftUI

/// Shared UI building blocks. All colors, spacing, and corner radii reference
/// DesignSystem tokens so the visual identity stays consistent.

// MARK: - Monospaced number text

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
            .font(DesignSystem.mono(size.pointSize, weight: weight))
            .foregroundStyle(color)
    }
}

func monoBytes(_ bytes: Int64, color: Color = .secondary) -> some View {
    MonoText(DiskCard.bytes(bytes), size: MonoSize.caption, color: color)
}

// MARK: - Conflict alert banner

struct ConflictBanner: View {
    let brokenCount: Int
    let offlineCount: Int
    let actionTitle: String
    let action: () -> Void

    var body: some View {
        HStack(spacing: DesignSystem.space2) {
            Image(systemName: "exclamationmark.triangle.fill")
                .foregroundStyle(DesignSystem.warning)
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
                .tint(DesignSystem.warning)
        }
        .padding(DesignSystem.space2 + 2)
        .frame(maxWidth: .infinity, alignment: .leading)
        .extTintedCard(color: DesignSystem.warning, cornerRadius: DesignSystem.radiusMedium)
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

// MARK: - Error banner

struct ErrorBanner: View {
    let title: String
    let detail: String
    var recoveryTitle: String? = nil
    var recovery: (() -> Void)? = nil
    var onDismiss: () -> Void

    var body: some View {
        HStack(spacing: DesignSystem.space2) {
            Circle().fill(DesignSystem.danger).frame(width: 8, height: 8)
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
                    .tint(DesignSystem.danger)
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
        .padding(DesignSystem.space2 + 2)
        .frame(maxWidth: .infinity, alignment: .leading)
        .extTintedCard(color: DesignSystem.danger, cornerRadius: DesignSystem.radiusMedium)
        .accessibilityElement(children: .combine)
    }
}

// MARK: - Empty state

struct EmptyStateView: View {
    let icon: String
    let title: String
    let detail: String
    var actionTitle: String? = nil
    var action: (() -> Void)? = nil

    var body: some View {
        VStack(spacing: DesignSystem.space3) {
            ZStack {
                Circle()
                    .fill(DesignSystem.accentLight)
                    .frame(width: 72, height: 72)
                Image(systemName: icon)
                    .font(.system(size: 32))
                    .foregroundStyle(DesignSystem.accent)
            }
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
                    .tint(DesignSystem.accent)
            }
        }
        .frame(maxWidth: .infinity)
        .padding(.vertical, DesignSystem.space8)
        .padding(.horizontal, DesignSystem.space5)
        .extCard(cornerRadius: DesignSystem.radiusLarge)
        .accessibilityElement(children: .combine)
    }
}

// MARK: - Big-number stat

struct BigStat: View {
    let value: String
    let label: String
    var tint: Color = DesignSystem.accent

    var body: some View {
        HStack(alignment: .firstTextBaseline, spacing: 6) {
            Text(value)
                .font(DesignSystem.display(32))
                .foregroundStyle(tint)
            Text(label)
                .font(.subheadline)
                .foregroundStyle(.secondary)
        }
        .accessibilityElement(children: .combine)
        .accessibilityLabel("\(value) \(label)")
    }
}

// MARK: - Disk capacity card

struct DiskCapacityCard: View {
    let volume: DiskVolume
    let trackedLinks: Int
    let movedBytes: Int64?
    var onEject: (() -> Void)? = nil

    var body: some View {
        VStack(alignment: .leading, spacing: 6) {
            HStack(spacing: 6) {
                Image(systemName: "externaldrive")
                    .foregroundStyle(DesignSystem.accent)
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
            // Capacity bar: teal fill, warning color when >90% used.
            GeometryReader { proxy in
                ZStack(alignment: .leading) {
                    Capsule().fill(Color.primary.opacity(0.08))
                    Capsule()
                        .fill(usedFraction > 0.9 ? DesignSystem.warning : DesignSystem.accent)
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
                    MonoText("\(DiskCard.bytes(movedBytes)) moved", size: MonoSize.caption2, color: DesignSystem.accent)
                }
                Text(pluralizedLinks)
                    .font(.caption2)
                    .foregroundStyle(.secondary)
            }
        }
        .padding(DesignSystem.space2 + 2)
        .extCard(cornerRadius: DesignSystem.radiusMedium)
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

// MARK: - Recently moved row

struct RecentlyMovedRow: View {
    let item: StatusEntry

    var body: some View {
        HStack(spacing: DesignSystem.space2) {
            Image(systemName: iconForKind)
                .foregroundStyle(DesignSystem.accent)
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
