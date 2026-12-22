import SwiftUI

/// One registry entry's state as symbol + word + color. The symbol and the
/// word carry the meaning; color only reinforces it (never color-only), and
/// the full VoiceOver sentence names state and disk.
struct StateChip: View {
    let entry: StatusEntry

    var body: some View {
        HStack(spacing: 4) {
            Image(systemName: symbol)
            Text(label).fontWeight(.medium)
        }
        .foregroundStyle(tint)
        .help(tooltip)
        .accessibilityElement(children: .ignore)
        .accessibilityLabel(accessibilitySentence)
    }

    var symbol: String {
        switch entry.status {
        case .ok: return "checkmark.circle.fill"
        case .offline: return "moon.zzz"
        case .brokenSymlink: return "exclamationmark.triangle.fill"
        case .brokenExternal: return "xmark.circle.fill"
        case .brokenBoth: return "xmark.octagon.fill"
        }
    }

    var label: String {
        switch entry.status {
        case .ok: return "Linked"
        case .offline: return "Sleeping"
        case .brokenSymlink: return "Link broken"
        case .brokenExternal: return "Copy missing"
        case .brokenBoth: return "Link and copy broken"
        }
    }

    var tint: Color {
        switch entry.status {
        case .ok: return DesignSystem.success
        case .offline: return .secondary
        case .brokenSymlink: return DesignSystem.warning
        case .brokenExternal, .brokenBoth: return DesignSystem.danger
        }
    }

    var tooltip: String {
        switch entry.status {
        case .ok: return "Symlink points at the external copy and the copy is reachable."
        case .offline: return "Link is intact but the recorded disk is not mounted. Plug the disk in to verify."
        case .brokenSymlink: return "The source is missing or is no longer a correct symlink. The external copy is unaffected."
        case .brokenExternal: return "Disk is mounted and the link is correct, but the external copy is not reachable."
        case .brokenBoth: return "Neither the link nor the external copy is usable. A decision is needed."
        }
    }

    var accessibilitySentence: String {
        "\(entry.sourceName): \(label) — \(tooltip)"
    }
}

/// Static (Reduce Motion-safe) capacity bar with free/total text. There is
/// no animated progress anywhere in this read-only slice.
struct DiskCard: View {
    let volume: DiskVolume
    let trackedLinks: Int

    var body: some View {
        VStack(alignment: .leading, spacing: 4) {
            HStack {
                Image(systemName: "externaldrive")
                Text(volume.name).fontWeight(.medium)
                Spacer()
                Text(freeFraction).foregroundStyle(.secondary)
            }
            ProgressView(value: usedFraction)
                .progressViewStyle(.linear)
                .accessibilityHidden(true) // the text line carries the values
            HStack {
                Text("\(Self.bytes(volume.freeBytes)) free of \(Self.bytes(volume.totalBytes))")
                Spacer()
                Text(pluralizedLinks)
            }
            .font(.caption)
            .foregroundStyle(.secondary)
        }
        .padding(8)
        .background(.quinary, in: RoundedRectangle(cornerRadius: 8))
        .accessibilityElement(children: .combine)
        .accessibilityLabel("\(volume.name): \(freeFraction) free, \(pluralizedLinks)")
    }

    private var usedFraction: Double {
        guard volume.totalBytes > 0 else { return 0 }
        return Double(volume.totalBytes - volume.freeBytes) / Double(volume.totalBytes)
    }

    private var freeFraction: String {
        guard volume.totalBytes > 0 else { return "unknown free" }
        let pct = Int((Double(volume.freeBytes) / Double(volume.totalBytes) * 100).rounded())
        return "\(pct)% free"
    }

    private var pluralizedLinks: String {
        trackedLinks == 1 ? "1 link" : "\(trackedLinks) links"
    }

    static func bytes(_ n: Int64) -> String {
        ByteCountFormatter.string(fromByteCount: n, countStyle: .file)
    }
}

/// The one-sentence verdict at the top of the panel.
struct VerdictHeader: View {
    let summary: StatusSummary

    var body: some View {
        VStack(alignment: .leading, spacing: 2) {
            HStack(spacing: 6) {
                Image(systemName: headlineSymbol)
                Text(headline).font(.headline)
            }
            .foregroundStyle(headlineTint)
            .accessibilityElement(children: .ignore)
            .accessibilityLabel(headline)
            Text(subline).font(.caption).foregroundStyle(.secondary)
        }
    }

    private var headlineSymbol: String {
        summary.brokenCount > 0 ? "exclamationmark.triangle.fill" : "checkmark.circle.fill"
    }

    private var headlineTint: Color {
        summary.brokenCount > 0 ? DesignSystem.warning : DesignSystem.success
    }

    var headline: String {
        if summary.brokenCount == 0 {
            if summary.offline > 0 {
                return plural(summary.total, "link") + " healthy, "
                    + (summary.offline == 1 ? "1 sleeping entry" : "\(summary.offline) sleeping entries")
            }
            return "All " + plural(summary.total, "link") + " healthy"
        }
        return plural(summary.brokenCount, "broken link") + (summary.offline > 0 ? " · \(summary.offline) sleeping" : "")
    }

    var subline: String {
        if summary.brokenCount > 0 {
            return "Broken means a decision is needed. Offline disks only sleep."
        }
        if summary.offline > 0 {
            return "Plug in the offline disk to verify its links."
        }
        return "Every link resolves to a reachable copy."
    }

    private func plural(_ n: Int, _ word: String) -> String {
        n == 1 ? "1 \(word)" : "\(n) \(word)s"
    }
}

/// Relative "checked" stamp with a static placeholder while refreshing
/// (Reduce Motion-safe: no spinner when Reduce Motion is on).
struct LastCheckedLabel: View {
    let date: Date?
    let isRefreshing: Bool
    @Environment(\.accessibilityReduceMotion) private var reduceMotion
    @State private var relative = ""

    var body: some View {
        HStack(spacing: 6) {
            if isRefreshing {
                if reduceMotion {
                    Text("Checking…").foregroundStyle(.secondary)
                } else {
                    ProgressView().controlSize(.small)
                }
            }
            if let date {
                Text("Checked \(relative)").foregroundStyle(.secondary)
            }
        }
        .font(.caption)
        .onAppear(perform: update)
        .accessibilityElement(children: .ignore)
        .accessibilityLabel(accessibilityText)
    }

    private var accessibilityText: String {
        guard let date else { return isRefreshing ? "Checking now" : "Not checked yet" }
        return "Checked " + date.formatted(.relative(presentation: .named)) + (isRefreshing ? ", refreshing" : "")
    }

    private func update() {
        guard let date else { return }
        relative = date.formatted(.relative(presentation: .named))
    }
}
