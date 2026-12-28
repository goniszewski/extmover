import SwiftUI
import UniformTypeIdentifiers

/// Write-operation views for the Manager window. Every mutating operation
/// requires explicit user confirmation before the runner is invoked — the
/// app never runs write commands implicitly. The views bind to AppState's
/// writePhase and call its run* methods only after confirmation.

// MARK: - Move Sheet

/// Sheet for relocating a file or directory to an external disk. The user
/// picks a source (file or folder), chooses a destination disk, reviews a
/// summary, and explicitly confirms. The runner is invoked only after
/// confirmation.
struct MoveSheet: View {
    @ObservedObject var state: AppState
    @Environment(\.dismiss) private var dismiss

    @State private var sourcePath: String = ""
    @State private var selectedDiskUUID: String = ""
    @State private var showFilePicker = false
    @State private var pickerAllowsDirectories = true

    private var disks: [DiskVolume] {
        state.disks?.disks ?? []
    }

    private var selectedDisk: DiskVolume? {
        disks.first { $0.uuid == selectedDiskUUID }
    }

    private var canConfirm: Bool {
        !sourcePath.isEmpty && !selectedDiskUUID.isEmpty && state.canRunWrites
    }

    private var destinationPreview: String {
        guard let disk = selectedDisk, !sourcePath.isEmpty else { return "" }
        let base = (sourcePath as NSString).lastPathComponent
        return "\(disk.mountPoint)/extmover/\(base)"
    }

    var body: some View {
        VStack(alignment: .leading, spacing: 16) {
            Text("Move to External Disk")
                .font(.title2).fontWeight(.semibold)

            // Source picker
            VStack(alignment: .leading, spacing: 4) {
                Text("Source").font(.headline)
                HStack {
                    TextField("Path to file or folder", text: $sourcePath)
                        .textFieldStyle(.roundedBorder)
                    Button("Choose…") { showFilePicker = true }
                    Button("Choose Folder…") {
                        pickerAllowsDirectories = true
                        showFilePicker = true
                    }
                }
                if !sourcePath.isEmpty {
                    Text("A symlink will be left at the source path.")
                        .font(.caption).foregroundStyle(.secondary)
                }
            }

            // Disk picker
            VStack(alignment: .leading, spacing: 4) {
                Text("Destination Disk").font(.headline)
                if disks.isEmpty {
                    Text("No external disks mounted.")
                        .foregroundStyle(.secondary)
                } else {
                    Picker("Disk", selection: $selectedDiskUUID) {
                        Text("Select a disk…").tag("")
                        ForEach(disks, id: \.uuid) { disk in
                            Text("\(disk.name)  (\(formatBytes(disk.freeBytes)) free)")
                                .tag(disk.uuid)
                        }
                    }
                    .pickerStyle(.menu)
                }
            }

            // Destination preview
            if !destinationPreview.isEmpty {
                VStack(alignment: .leading, spacing: 4) {
                    Text("Destination").font(.headline)
                    Text(destinationPreview)
                        .font(.system(.body, design: .monospaced))
                        .foregroundStyle(.secondary)
                        .textSelection(.enabled)
                }
            }

            // Warning
            if canConfirm {
                Label {
                    Text("The original data will be copied to the external disk, verified against a SHA-256 manifest, then replaced by a symlink. This is not a backup — ensure the external disk is backed up independently.")
                } icon: {
                    Image(systemName: "exclamationmark.triangle.fill")
                }
                .foregroundStyle(DesignSystem.warning)
                .font(.caption)
            }

            Divider()

            // Actions
            HStack {
                Button("Cancel") { dismiss() }
                    .keyboardShortcut(.cancelAction)
                Spacer()
                Button("Move") {
                    state.runMove(source: sourcePath, diskUUID: selectedDiskUUID)
                    dismiss()
                }
                .keyboardShortcut(.defaultAction)
                .disabled(!canConfirm)
            }
        }
        .padding(24)
        .frame(minWidth: 480)
        .fileImporter(
            isPresented: $showFilePicker,
            allowedContentTypes: pickerAllowsDirectories ? [.folder, .item] : [.item],
            allowsMultipleSelection: false
        ) { result in
            if case let .success(urls) = result, let url = urls.first {
                sourcePath = url.path
            }
        }
        .onAppear {
            // Pre-select the first disk if only one is available.
            if disks.count == 1, selectedDiskUUID.isEmpty {
                selectedDiskUUID = disks[0].uuid
            }
        }
    }

    private func formatBytes(_ bytes: Int64) -> String {
        let gb = Double(bytes) / 1_000_000_000
        return String(format: "%.1f GB", gb)
    }
}

// MARK: - Restore Confirmation

/// Confirmation dialog for restoring a moved item. Shows what will happen
/// and offers a "keep external copy" toggle.
struct RestoreConfirmationDialog: View {
    @ObservedObject var state: AppState
    let entry: StatusEntry
    @Environment(\.dismiss) private var dismiss
    @State private var keepCopy = false

    var body: some View {
        VStack(alignment: .leading, spacing: 16) {
            Text("Restore Item")
                .font(.title2).fontWeight(.semibold)

            VStack(alignment: .leading, spacing: 8) {
                Label("Source", systemImage: "arrow.uturn.left.circle")
                    .font(.headline)
                Text(entry.source)
                    .font(.system(.body, design: .monospaced))
                    .textSelection(.enabled)
                Text("External copy: \(entry.externalPath)")
                    .font(.caption).foregroundStyle(.secondary)
                    .textSelection(.enabled)
            }

            Toggle("Keep external copy after restore", isOn: $keepCopy)

            Text("The external copy will be copied back to the original location, verified against the manifest, and the registry entry removed. The symlink will be replaced by the real data.")
                .font(.caption).foregroundStyle(.secondary)

            Divider()

            HStack {
                Button("Cancel") { dismiss() }
                    .keyboardShortcut(.cancelAction)
                Spacer()
                Button("Restore") {
                    state.runRestore(source: entry.source, keepCopy: keepCopy)
                    dismiss()
                }
                .keyboardShortcut(.defaultAction)
                .disabled(!state.canRunWrites)
            }
        }
        .padding(24)
        .frame(minWidth: 440)
    }
}

// MARK: - Repair Confirmation

/// Confirmation dialog for repairing a broken symlink. Shows the current
/// state and what the relink will do.
struct RepairConfirmationDialog: View {
    @ObservedObject var state: AppState
    let entry: StatusEntry
    @Environment(\.dismiss) private var dismiss

    var body: some View {
        VStack(alignment: .leading, spacing: 16) {
            Text("Repair Link")
                .font(.title2).fontWeight(.semibold)

            VStack(alignment: .leading, spacing: 8) {
                Label("Broken link at", systemImage: "link.badge.plus")
                    .font(.headline)
                Text(entry.source)
                    .font(.system(.body, design: .monospaced))
                    .textSelection(.enabled)
                Text("Will point to: \(entry.externalPath)")
                    .font(.caption).foregroundStyle(.secondary)
                    .textSelection(.enabled)
            }

            if !entry.diskMounted {
                Label {
                    Text("The disk \(entry.diskName) is not mounted. The repair will fail unless the disk is reconnected.")
                } icon: {
                    Image(systemName: "externaldrive.badge.exclamationmark")
                }
                .foregroundStyle(DesignSystem.warning)
                .font(.caption)
            }

            Text("The symlink will be recreated to point at the external copy. If the disk was remounted at a different path, the link will be updated to the new mount point.")
                .font(.caption).foregroundStyle(.secondary)

            Divider()

            HStack {
                Button("Cancel") { dismiss() }
                    .keyboardShortcut(.cancelAction)
                Spacer()
                Button("Repair") {
                    state.runRepair(source: entry.source)
                    dismiss()
                }
                .keyboardShortcut(.defaultAction)
                .disabled(!state.canRunWrites)
            }
        }
        .padding(24)
        .frame(minWidth: 440)
    }
}

// MARK: - Undo Confirmation

/// Confirmation dialog for undoing the most recent move.
struct UndoConfirmationDialog: View {
    @ObservedObject var state: AppState
    @Environment(\.dismiss) private var dismiss

    /// The entry the CLI's undo will actually reverse (the registry's
    /// `Latest()`), if any — never the first entry in append order.
    private var latestEntry: StatusEntry? {
        state.status?.latestEntry
    }

    var body: some View {
        VStack(alignment: .leading, spacing: 16) {
            Text("Undo Last Move")
                .font(.title2).fontWeight(.semibold)

            if let entry = latestEntry {
                VStack(alignment: .leading, spacing: 8) {
                    Text("This will reverse the move of:")
                    Text(entry.source)
                        .font(.system(.body, design: .monospaced))
                        .textSelection(.enabled)
                    Text("The external copy at \(entry.externalPath) will be copied back and the registry entry removed.")
                        .font(.caption).foregroundStyle(.secondary)
                }
            } else {
                Text("No moves to undo.")
                    .foregroundStyle(.secondary)
            }

            Divider()

            HStack {
                Button("Cancel") { dismiss() }
                    .keyboardShortcut(.cancelAction)
                Spacer()
                Button("Undo") {
                    state.runUndo()
                    dismiss()
                }
                .keyboardShortcut(.defaultAction)
                .disabled(!state.canRunWrites || latestEntry == nil)
            }
        }
        .padding(24)
        .frame(minWidth: 440)
    }
}

// MARK: - Write Result Dialog

/// Shows the result of a completed or failed write operation. Dismissing
/// clears the write phase back to idle.
struct WriteResultDialog: View {
    @ObservedObject var state: AppState
    @Environment(\.dismiss) private var dismiss

    var body: some View {
        VStack(alignment: .leading, spacing: 16) {
            switch state.writePhase {
            case .idle, .confirming, .running:
                // Should not appear in these phases; the dialog is only
                // presented for completed/failed.
                EmptyView()

            case let .completed(result):
                resultView(result)

            case let .failed(failure):
                failureView(failure)
            }

            Divider()

            HStack {
                Spacer()
                Button("OK") {
                    state.clearWritePhase()
                    dismiss()
                }
                .keyboardShortcut(.defaultAction)
            }
        }
        .padding(24)
        .frame(minWidth: 440)
    }

    @ViewBuilder
    private func resultView(_ result: WriteResult) -> some View {
        VStack(alignment: .leading, spacing: 12) {
            Label("Operation completed", systemImage: "checkmark.circle.fill")
                .font(.title2).fontWeight(.semibold)
                .foregroundStyle(DesignSystem.success)

            switch result.report {
            case let .move(report):
                resultRow("Source", report.source ?? "—")
                resultRow("Destination", report.destination ?? "—")
                if let warning = report.reclaimWarning {
                    Label(warning, systemImage: "exclamationmark.triangle.fill")
                        .foregroundStyle(DesignSystem.warning).font(.caption)
                }
            case let .restore(report):
                resultRow("Restored", report.source ?? "—")
                if report.keptCopy {
                    resultRow("External copy", "kept at \(report.externalPath ?? "—")")
                }
                warningLabels(report.warnings)
            case let .repair(report):
                resultRow("Repaired", report.source ?? "—")
                resultRow("Now points to", report.externalPath ?? "—")
            case let .undo(report):
                resultRow("Undone", report.source ?? "—")
                if report.keptCopy {
                    resultRow("External copy", "kept at \(report.destination ?? "—")")
                }
                warningLabels(report.warnings)
            }
        }
    }

    @ViewBuilder
    private func failureView(_ failure: WriteFailure) -> some View {
        VStack(alignment: .leading, spacing: 12) {
            Label("Operation failed", systemImage: "xmark.circle.fill")
                .font(.title2).fontWeight(.semibold)
                .foregroundStyle(DesignSystem.danger)

            switch failure {
            case let .refused(reason):
                Text(reason)
                    .textSelection(.enabled)
            case let .noEnvelope(_, stderr):
                Text("The CLI produced no readable response.")
                    .foregroundStyle(.secondary)
                if !stderr.isEmpty {
                    Text(stderr)
                        .font(.system(.caption, design: .monospaced))
                        .foregroundStyle(.secondary)
                        .textSelection(.enabled)
                }
            case let .unavailable(reason):
                Text("The operation could not complete: \(describeUnavailable(reason))")
                    .textSelection(.enabled)
            }
        }
    }

    private func resultRow(_ label: String, _ value: String) -> some View {
        HStack(alignment: .top) {
            Text(label + ":").foregroundStyle(.secondary)
            Text(value)
                .font(.system(.body, design: .monospaced))
                .textSelection(.enabled)
        }
    }

    /// Engine warnings carried by a completed write's envelope (a retained
    /// external copy, a skipped cleanup) — rendered like the move
    /// reclaim warning. A ForEach rather than a for loop: ViewBuilder
    /// switch cases cannot contain control-flow statements.
    @ViewBuilder
    private func warningLabels(_ warnings: [String]) -> some View {
        ForEach(Array(warnings.enumerated()), id: \.offset) { _, warning in
            Label(warning, systemImage: "exclamationmark.triangle.fill")
                .foregroundStyle(DesignSystem.warning).font(.caption)
        }
    }

    private func describeUnavailable(_ reason: DiagnosticUnavailable) -> String {
        switch reason {
        case let .launchFailed(path, _): return "CLI not found at \(path)"
        case let .refusedSource(source): return "refused argument: \(source)"
        case .timedOut: return "timed out"
        case let .outputOverflow(limit): return "output exceeded \(limit) bytes"
        case .cancelled: return "cancelled"
        }
    }
}

// MARK: - Write Operation Buttons

/// Action buttons for the Manager window toolbar. Each button opens a
/// confirmation dialog; the runner is invoked only after confirmation.
struct WriteOperationButtons: View {
    @ObservedObject var state: AppState
    @State private var showMoveSheet = false
    @State private var showUndoConfirmation = false

    let selectedEntry: StatusEntry?
    @State private var showRestoreConfirmation = false
    @State private var showRepairConfirmation = false

    var body: some View {
        HStack(spacing: 8) {
            Button {
                showMoveSheet = true
            } label: {
                Label("Move…", systemImage: "arrow.right.circle")
            }
            .disabled(!state.canRunWrites || (state.disks?.disks.isEmpty ?? true))
            .help("Move a file or folder to an external disk")
            .sheet(isPresented: $showMoveSheet) {
                MoveSheet(state: state)
            }

            Button {
                // Refresh before the sheet reads state.status: the dialog
                // names the entry the CLI's undo will reverse, and the
                // snapshot may predate a move completed elsewhere (another
                // CLI session). The sheet observes AppState, so it updates
                // live when the refresh lands. The residual window between
                // the refresh and the confirm click remains — the CLI's
                // undo re-validates Latest() inside its commit transaction
                // and refuses rather than reverse a stale entry, but it
                // cannot know which entry the dialog named; pinning the
                // expected entry id end to end is the thorough follow-up.
                Task { await state.refresh() }
                showUndoConfirmation = true
            } label: {
                Label("Undo", systemImage: "arrow.uturn.left.circle")
            }
            .disabled(!state.canRunWrites || (state.status?.entries.isEmpty ?? true))
            .help("Undo the most recent move")
            .sheet(isPresented: $showUndoConfirmation) {
                UndoConfirmationDialog(state: state)
            }

            if let entry = selectedEntry {
                Divider()

                Button {
                    showRestoreConfirmation = true
                } label: {
                    Label("Restore", systemImage: "arrow.uturn.left")
                }
                .disabled(!state.canRunWrites || !entry.restoreSafe)
                .help(entry.restoreSafe ? "Restore this item to its original location"
                                        : "Restore is not safe for this entry")
                .sheet(isPresented: $showRestoreConfirmation) {
                    RestoreConfirmationDialog(state: state, entry: entry)
                }

                Button {
                    showRepairConfirmation = true
                } label: {
                    Label("Repair", systemImage: "wrench")
                }
                .disabled(!state.canRunWrites || !entry.repairSafe)
                .help(entry.repairSafe ? "Repair the broken symlink"
                                        : "Repair is not safe for this entry")
                .sheet(isPresented: $showRepairConfirmation) {
                    RepairConfirmationDialog(state: state, entry: entry)
                }
            }
        }
        // Present the result dialog when a write completes or fails.
        .sheet(isPresented: writeResultBinding) {
            WriteResultDialog(state: state)
        }
        // Show live progress while a write runs (Gap 5/13).
        .overlay {
            if case .running = state.writePhase {
                WriteProgressView(
                    progress: state.writeProgress,
                    command: state.activeWriteCommand,
                    onCancel: { state.cancelWrite() }
                )
                .padding()
                .frame(maxWidth: 420)
            }
        }
    }

    /// Binding that presents the result dialog when the write phase is
    /// completed or failed, and dismisses when it returns to idle.
    private var writeResultBinding: Binding<Bool> {
        Binding(
            get: {
                if case .completed = state.writePhase { return true }
                if case .failed = state.writePhase { return true }
                return false
            },
            set: { newValue in
                if !newValue { state.clearWritePhase() }
            }
        )
    }
}
