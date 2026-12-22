import SwiftUI

/// Quick move from a Home suggestion: one popover that picks the
/// destination (the default preselected, any mounted disk selectable),
/// confirms explicitly, then shows live progress and the result inline.
///
/// Safety invariants, same as the Transfer flow:
/// - the runner is invoked ONLY after the explicit "Move & leave link"
///   confirmation in this popover — never on appear or selection;
/// - the only mode offered is move-and-link, the one semantics the CLI
///   actually implements (no promised-but-unimplemented copy/move
///   modes);
/// - dismissing the popover never cancels a running write — cancellation
///   is the explicit Cancel button in the progress view.
struct QuickMovePopover: View {
    @ObservedObject var state: AppState
    let suggestion: AppState.SpaceSuggestion

    @AppStorage(DefaultDestination.defaultsKey) private var storedDefaultUUID = ""
    @Environment(\.dismiss) private var dismiss

    @State private var selectedDiskUUID = ""
    @State private var useAsDefault = false
    /// Set only by this popover's own confirm button, so someone else's
    /// in-flight write can never render inside this popover.
    @State private var moveStarted = false

    private var disks: [DiskVolume] {
        state.disks?.disks ?? []
    }

    private var selectedDisk: DiskVolume? {
        disks.first { $0.uuid == selectedDiskUUID }
    }

    /// The CLI's preflight is the authoritative capacity gate (it warns,
    /// then refuses truthfully); the popover only surfaces the heuristic.
    private var insufficientSpace: Bool {
        guard let disk = selectedDisk else { return false }
        return disk.freeBytes < suggestion.sizeBytes
    }

    var body: some View {
        VStack(alignment: .leading, spacing: 12) {
            // Source
            HStack(spacing: 8) {
                Image(systemName: suggestion.regenerable ? "arrow.clockwise.circle" : "folder.circle")
                    .foregroundStyle(suggestion.regenerable ? DesignSystem.success : .secondary)
                VStack(alignment: .leading, spacing: 2) {
                    Text(suggestion.name)
                        .font(.subheadline)
                        .fontWeight(.semibold)
                    MonoText(suggestion.path, size: MonoSize.caption2, color: .secondary)
                        .lineLimit(1)
                        .truncationMode(.middle)
                }
                Spacer()
                MonoText(DiskCard.bytes(suggestion.sizeBytes), size: MonoSize.caption)
            }

            Divider()

            if moveStarted {
                startedContent
            } else {
                confirmingContent
            }
        }
        .padding(16)
        .frame(width: 400)
        .onAppear {
            selectedDiskUUID = DefaultDestination.pick(
                storedUUID: storedDefaultUUID, disks: disks)?.uuid ?? ""
        }
    }

    // MARK: - Confirming

    private var confirmingContent: some View {
        VStack(alignment: .leading, spacing: 12) {
            Picker("Destination", selection: $selectedDiskUUID) {
                if disks.isEmpty {
                    Text("No external disk mounted").tag("")
                }
                ForEach(disks, id: \.uuid) { disk in
                    Text("\(disk.name) · \(DiskCard.bytes(disk.freeBytes)) free").tag(disk.uuid)
                }
            }
            .pickerStyle(.menu)
            .labelsHidden()
            .accessibilityLabel("Destination disk")

            if let disk = selectedDisk {
                MonoText("→ \(disk.mountPoint)/extmover/\((suggestion.path as NSString).lastPathComponent)",
                         size: MonoSize.caption2, color: .secondary)
                    .lineLimit(1)
                    .truncationMode(.middle)
                    .textSelection(.enabled)

                if insufficientSpace {
                    Label {
                        Text("Only \(DiskCard.bytes(disk.freeBytes)) free — the CLI checks capacity before copying and will refuse if it truly does not fit.")
                    } icon: {
                        Image(systemName: "exclamationmark.triangle.fill")
                    }
                    .foregroundStyle(DesignSystem.warning)
                    .font(.caption2)
                }
            }

            Toggle("Use as default destination", isOn: $useAsDefault)
                .font(.caption)
                .toggleStyle(.checkbox)
                .disabled(selectedDisk == nil)

            Text("The item is copied to the external disk and every byte verified before anything changes here. A symlink is left at the original path.")
                .font(.caption2)
                .foregroundStyle(.secondary)
                .fixedSize(horizontal: false, vertical: true)

            HStack {
                Button("Cancel") { dismiss() }
                    .keyboardShortcut(.cancelAction)
                Spacer()
                Button("Move & leave link") { confirm() }
                    .keyboardShortcut(.defaultAction)
                    .buttonStyle(.borderedProminent)
                    .controlSize(.small)
                    .disabled(selectedDisk == nil || !state.canRunWrites)
            }
        }
    }

    private func confirm() {
        guard let disk = selectedDisk, state.canRunWrites else { return }
        if useAsDefault { storedDefaultUUID = disk.uuid }
        moveStarted = true
        state.runMove(source: suggestion.path, diskUUID: disk.uuid)
    }

    // MARK: - Running / result

    @ViewBuilder
    private var startedContent: some View {
        switch state.writePhase {
        case .running:
            WriteProgressView(
                progress: state.writeProgress,
                command: state.activeWriteCommand,
                onCancel: { state.cancelWrite() }
            )
        case .completed:
            VStack(alignment: .leading, spacing: 8) {
                Label("Move complete", systemImage: "checkmark.circle.fill")
                    .foregroundStyle(DesignSystem.success)
                    .font(.subheadline)
                    .fontWeight(.semibold)
                if let disk = selectedDisk {
                    Text("Data now lives at")
                        .font(.caption)
                        .foregroundStyle(.secondary)
                    MonoText("\(disk.mountPoint)/extmover/\((suggestion.path as NSString).lastPathComponent)",
                             size: MonoSize.caption2, color: .primary)
                        .lineLimit(2)
                        .textSelection(.enabled)
                    Text("A symlink sits at the original path, so apps still find it there while the disk is mounted.")
                        .font(.caption2)
                        .foregroundStyle(.secondary)
                        .fixedSize(horizontal: false, vertical: true)
                }
                HStack {
                    Spacer()
                    Button("Done") { finishAndDismiss() }
                        .keyboardShortcut(.defaultAction)
                        .buttonStyle(.borderedProminent)
                        .controlSize(.small)
                }
            }
        case let .failed(failure):
            VStack(alignment: .leading, spacing: 8) {
                Label("Move failed", systemImage: "exclamationmark.triangle.fill")
                    .foregroundStyle(DesignSystem.warning)
                    .font(.subheadline)
                    .fontWeight(.semibold)
                Text(describe(failure))
                    .font(.caption)
                    .foregroundStyle(.secondary)
                    .fixedSize(horizontal: false, vertical: true)
                Text("Nothing was changed at the original path unless the CLI reported otherwise; you can retry or pick another disk.")
                    .font(.caption2)
                    .foregroundStyle(.tertiary)
                    .fixedSize(horizontal: false, vertical: true)
                HStack {
                    Spacer()
                    Button("Done") { finishAndDismiss() }
                        .keyboardShortcut(.defaultAction)
                        .buttonStyle(.borderedProminent)
                        .controlSize(.small)
                }
            }
        case .idle, .confirming:
            // runMove refused to start (writes became unavailable between
            // appear and confirm) — say so, never spin forever.
            VStack(alignment: .leading, spacing: 8) {
                Text("The move could not be started: write operations are unavailable right now.")
                    .font(.caption)
                    .foregroundStyle(.secondary)
                HStack {
                    Spacer()
                    Button("Done") { finishAndDismiss() }
                        .buttonStyle(.borderedProminent)
                        .controlSize(.small)
                }
            }
        }
    }

    private func finishAndDismiss() {
        state.clearWritePhase()
        dismiss()
    }

    private func describe(_ failure: WriteFailure) -> String {
        switch failure {
        case let .refused(reason):
            return reason
        case let .noEnvelope(exitCode, stderr):
            let trimmed = stderr.trimmingCharacters(in: .whitespacesAndNewlines)
            return trimmed.isEmpty
                ? "The move produced no readable answer (exit \(exitCode))."
                : trimmed
        case let .unavailable(reason):
            switch reason {
            case .timedOut: return "The move timed out."
            case .cancelled: return "The move was cancelled."
            case let .launchFailed(path, _): return "CLI not found at \(path)."
            case let .refusedSource(source): return "Refused argument: \(source)."
            case let .outputOverflow(limit): return "Move output exceeded \(limit) bytes."
            }
        }
    }
}
