import SwiftUI

/// Live progress display for a running write operation. Mirrors the rival
/// pattern: phase label + orange progress bar + monospaced detail line
/// (`843 KB of 2 MB · 50.3 MB/s`). Shows the current file being copied.
struct WriteProgressView: View {
    let progress: ProgressEvent?
    let command: WriteCommand?
    let onCancel: () -> Void

    var body: some View {
        VStack(alignment: .leading, spacing: 8) {
            HStack(spacing: 8) {
                // Phase icon
                Image(systemName: phaseIcon)
                    .foregroundStyle(DesignSystem.warning)
                    .font(.title3)

                VStack(alignment: .leading, spacing: 2) {
                    Text(title)
                        .font(.subheadline)
                        .fontWeight(.semibold)
                    if let progress {
                        Text(progress.phaseLabel)
                            .font(.caption)
                            .foregroundStyle(.secondary)
                    }
                }

                Spacer()

                Button("Cancel", action: onCancel)
                    .controlSize(.small)
            }

            // Progress bar
            if let progress, let fraction = progress.fraction {
                GeometryReader { proxy in
                    ZStack(alignment: .leading) {
                        Capsule().fill(.quaternary)
                        Capsule()
                            .fill(DesignSystem.warning)
                            .frame(width: proxy.size.width * CGFloat(fraction))
                    }
                }
                .frame(height: 6)
                .accessibilityHidden(true)

                // Detail line: monospaced bytes + percentage
                HStack {
                    MonoText(progress.detailLine, size: MonoSize.caption2, color: .secondary)
                    Spacer()
                    MonoText("\(Int(fraction * 100))%", size: MonoSize.caption2, color: .secondary)
                }
            } else if let progress {
                // Indeterminate: show phase + message without a bar
                MonoText(progress.detailLine, size: MonoSize.caption2, color: .secondary)
                ProgressView()
                    .controlSize(.small)
            } else {
                ProgressView("Starting…")
                    .controlSize(.small)
            }

            // Current file being copied
            if let progress, let file = progress.currentFile, !file.isEmpty {
                MonoText(file, size: MonoSize.caption2, color: .secondary)
                    .lineLimit(1)
                    .truncationMode(.middle)
            }
        }
        .padding(12)
        .background(.regularMaterial, in: RoundedRectangle(cornerRadius: 10))
        .overlay {
            RoundedRectangle(cornerRadius: 10)
                .stroke(DesignSystem.warning.opacity(0.2), lineWidth: 1)
        }
        .accessibilityElement(children: .combine)
        .accessibilityLabel(accessibilityLabel)
    }

    private var title: String {
        guard let command else { return "Working…" }
        switch command {
        case .move: return "Moving to external disk"
        case .restore: return "Restoring to this Mac"
        case .repair: return "Repairing link"
        case .undo: return "Undoing last move"
        }
    }

    private var phaseIcon: String {
        guard let progress else { return "hourglass" }
        switch progress.phase {
        case "preflight": return "magnifyingglass"
        case "manifest": return "doc.text.magnifyingglass"
        case "copy": return "arrow.right.circle"
        case "verify": return "checkmark.shield"
        case "publish": return "link"
        case "register": return "externaldrive"
        case "reclaim": return "trash"
        case "completed": return "checkmark.circle.fill"
        default: return "hourglass"
        }
    }

    private var accessibilityLabel: String {
        var parts = [title]
        if let progress {
            parts.append(progress.phaseLabel)
            if let fraction = progress.fraction {
                parts.append("\(Int(fraction * 100)) percent complete")
            }
            parts.append(progress.detailLine)
        }
        return parts.joined(separator: ", ")
    }
}
