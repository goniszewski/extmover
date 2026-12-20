import SwiftUI

/// Native-config guidance card (Gap 9). When a preset with
/// `method: "native-config"` is detected on the system, this card explains
/// how to relocate the data via the tool's own settings rather than via
/// symlink — mirroring the rival pattern of educational cards like
/// "Move Docker in Docker's own settings."
struct GuidanceCard: View {
    let preset: DetectedPreset
    @State private var isExpanded = false

    var body: some View {
        VStack(alignment: .leading, spacing: 8) {
            headerButton
            if isExpanded {
                Divider()
                expandedContent
            }
        }
        .padding(12)
        .background(.quinary, in: RoundedRectangle(cornerRadius: 10))
        .overlay {
            RoundedRectangle(cornerRadius: 10)
                .stroke(DesignSystem.accent.opacity(0.15), lineWidth: 1)
        }
        .accessibilityElement(children: .combine)
        .accessibilityLabel("\(preset.name). \(preset.description)")
        .accessibilityHint(isExpanded ? "Collapse details" : "Expand for relocation guidance")
    }

    // MARK: - Header

    private var headerButton: some View {
        Button {
            withAnimation(.easeInOut(duration: 0.2)) {
                isExpanded.toggle()
            }
        } label: {
            HStack(spacing: 10) {
                categoryIcon
                titleStack
                Spacer()
                sizeLabel
                chevronIcon
            }
            .contentShape(Rectangle())
        }
        .buttonStyle(.plain)
    }

    private var categoryIcon: some View {
        Image(systemName: iconForCategory)
            .font(.title2)
            .foregroundStyle(DesignSystem.accent)
            .frame(width: 32)
    }

    private var titleStack: some View {
        VStack(alignment: .leading, spacing: 2) {
            HStack(spacing: 6) {
                Text(preset.name)
                    .font(.subheadline)
                    .fontWeight(.semibold)
                badges
            }
            Text(preset.description)
                .font(.caption)
                .foregroundStyle(.secondary)
                .lineLimit(isExpanded ? nil : 2)
        }
    }

    @ViewBuilder
    private var badges: some View {
        if preset.regenerable {
            Text("Regenerable")
                .font(.caption2)
                .foregroundStyle(DesignSystem.success)
                .padding(.horizontal, 6)
                .padding(.vertical, 2)
                .background(DesignSystem.success.opacity(0.12), in: Capsule())
        }
        if preset.isNativeConfig {
            Text("Native config")
                .font(.caption2)
                .foregroundStyle(DesignSystem.accent)
                .padding(.horizontal, 6)
                .padding(.vertical, 2)
                .background(DesignSystem.accent.opacity(0.12), in: Capsule())
        }
    }

    @ViewBuilder
    private var sizeLabel: some View {
        if let size = preset.sizeBytes, size > 0 {
            MonoText(DiskCard.bytes(size), size: MonoSize.caption, color: .secondary)
        }
    }

    private var chevronIcon: some View {
        Image(systemName: isExpanded ? "chevron.up" : "chevron.down")
            .font(.caption)
            .foregroundStyle(.tertiary)
    }

    // MARK: - Expanded content

    private var expandedContent: some View {
        VStack(alignment: .leading, spacing: 6) {
            MonoText(preset.foundPath, size: MonoSize.caption2, color: .secondary)
                .textSelection(.enabled)
                .lineLimit(2)
                .truncationMode(.middle)

            if let hint = preset.nativeConfigHint {
                infoBox(icon: "lightbulb", text: hint)
            }
            if let warning = preset.warning {
                infoBox(icon: "exclamationmark.triangle", text: warning)
            }
        }
    }

    private func infoBox(icon: String, text: String) -> some View {
        HStack(alignment: .top, spacing: 6) {
            Image(systemName: icon)
                .foregroundStyle(DesignSystem.warning)
                .font(.caption)
            Text(text)
                .font(.caption)
                .foregroundStyle(.secondary)
        }
        .padding(8)
        .background(DesignSystem.warning.opacity(0.08), in: RoundedRectangle(cornerRadius: 6))
    }

    // MARK: - Helpers

    private var iconForCategory: String {
        switch preset.category {
        case "build-cache": return "hammer"
        case "build-output": return "archivebox"
        case "package-manager": return "shippingbox"
        case "ai-models": return "brain"
        case "container": return "shippingbox.fill"
        case "mobile-dev": return "iphone"
        case "game": return "gamecontroller"
        default: return "folder"
        }
    }
}

/// Section showing all detected native-config guidance cards.
struct GuidanceSection: View {
    let presets: [DetectedPreset]

    /// Only show native-config presets — symlink-method presets are
    /// handled by the normal move flow.
    private var nativeConfigPresets: [DetectedPreset] {
        presets.filter { $0.isNativeConfig }
    }

    var body: some View {
        if !nativeConfigPresets.isEmpty {
            VStack(alignment: .leading, spacing: 8) {
                SectionHeader(
                    title: "Recommended: use native settings",
                    metadata: "\(nativeConfigPresets.count) detected"
                )
                Text("These tools support relocating data through their own configuration — more reliable than symlinks.")
                    .font(.caption)
                    .foregroundStyle(.secondary)

                ForEach(nativeConfigPresets, id: \.id) { preset in
                    GuidanceCard(preset: preset)
                }
            }
        }
    }
}
