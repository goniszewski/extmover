import SwiftUI
import UniformTypeIdentifiers

/// Transfer view: drag-and-drop drop zone for relocating files/folders to
/// an external disk, or restoring tracked items back to this Mac.
/// Mirrors the rival pattern from the research notes (Gap 1, Gap 5).
///
/// Drop zone → pickers → queue with per-item progress.
/// Every drop requires explicit confirmation before the runner is invoked.
///
/// The operations offered here are exactly the ones the CLI implements —
/// no more: `move` (copy, verify, replace with a symlink) to a drive, and
/// `restore` (copy back, verify, replace the symlink) to this Mac, with
/// the CLI's `--keep` variant. Modes the CLI does not implement (a plain
/// move without a link, a copy that leaves the original in place and
/// tracked) are deliberately not offered; see docs/adr/0014.
struct TransferView: View {
    @ObservedObject var state: AppState

    @State private var isDropTargeted = false
    @State private var droppedPaths: [String] = []
    @State private var selectedDiskUUID: String = ""
    @State private var direction: TransferDirection = .toDrive
    /// Maps to the CLI's `restore --keep`: the external copy survives the
    /// restore. The registry entry is removed either way.
    @State private var keepExternalCopy = false
    @State private var showConfirmation = false
    @State private var showFileImporter = false

    private var disks: [DiskVolume] {
        state.disks?.disks ?? []
    }

    private var selectedDisk: DiskVolume? {
        disks.first { $0.uuid == selectedDiskUUID }
    }

    var body: some View {
        VStack(alignment: .leading, spacing: 16) {
            // Header
            HStack {
                Text("Transfer")
                    .font(.title2).fontWeight(.semibold)
                Spacer()
                if direction == .toDrive, let disk = selectedDisk {
                    MonoText("\(disk.name) · \(DiskCard.bytes(disk.freeBytes)) free",
                             size: MonoSize.caption, color: .secondary)
                }
            }

            // Drop zone (Gap 1)
            dropZone

            // Pickers row
            pickersRow

            // Direction-specific options
            directionOptions

            // Queue (Gap 5 — simplified: shows dropped items awaiting confirmation)
            if !droppedPaths.isEmpty {
                queueSection
            }

            Spacer()
        }
        .padding(20)
        .frame(minWidth: 560, minHeight: 400)
        .onAppear {
            if disks.count == 1, selectedDiskUUID.isEmpty {
                selectedDiskUUID = disks[0].uuid
            }
            // Consume any paths dropped onto the panel or menu bar.
            if !state.pendingDropPaths.isEmpty {
                for path in state.pendingDropPaths where !droppedPaths.contains(path) {
                    droppedPaths.append(path)
                }
                state.pendingDropPaths.removeAll()
                // Auto-switch to the Manager's Transfer tab is handled by
                // the ManagerView; here we just pre-load the queue.
            }
        }
        .onChange(of: state.pendingDropPaths) { newPaths in
            guard !newPaths.isEmpty else { return }
            for path in newPaths where !droppedPaths.contains(path) {
                droppedPaths.append(path)
            }
            state.pendingDropPaths.removeAll()
        }
        .sheet(isPresented: $showConfirmation) {
            TransferConfirmationSheet(
                state: state,
                paths: droppedPaths,
                diskUUID: selectedDiskUUID,
                direction: direction,
                keepExternalCopy: keepExternalCopy
            ) {
                droppedPaths.removeAll()
                showConfirmation = false
            }
        }
        .fileImporter(
            isPresented: $showFileImporter,
            allowedContentTypes: [.item, .folder],
            allowsMultipleSelection: true
        ) { result in
            if case let .success(urls) = result {
                droppedPaths.append(contentsOf: urls.map { $0.path })
            }
        }
    }

    // MARK: - Drop zone

    private var dropZoneIcon: some View {
        Image(systemName: isDropTargeted ? "arrow.down.circle.fill" : "externaldrive.badge.plus")
            .font(.system(size: 44))
            .foregroundStyle(isDropTargeted ? DesignSystem.accent : Color.secondary)
    }

    private var dropZoneBackground: some View {
        RoundedRectangle(cornerRadius: 14)
            .fill(isDropTargeted ? AnyShapeStyle(DesignSystem.accent.opacity(0.08)) : AnyShapeStyle(.quinary))
    }

    private var dropZoneBorder: some View {
        RoundedRectangle(cornerRadius: 14)
            .strokeBorder(
                style: StrokeStyle(lineWidth: 2, dash: isDropTargeted ? [] : [6, 4])
            )
            .foregroundStyle(isDropTargeted ? DesignSystem.accent : Color.secondary)
    }

    /// Truthful per-direction description of what confirming will do.
    private var dropZoneDescription: String {
        switch direction {
        case .toDrive:
            return "Each item is copied to the external disk and every byte verified before anything changes here. A symlink is left at the original path."
        case .toMac:
            return "Each item must be a tracked move: its original path is the symlink ExtMover left. The external copy is copied back and verified before the symlink is replaced by the real data."
        }
    }

    private var dropZone: some View {
        VStack(spacing: 12) {
            dropZoneIcon

            Text(isDropTargeted ? "Drop to add" : "Drop files or folders here")
                .font(.headline)

            Text(dropZoneDescription)
                .font(.caption)
                .foregroundStyle(.secondary)
                .multilineTextAlignment(.center)
                .frame(maxWidth: 400)

            Button("Choose files…") { showFileImporter = true }
                .controlSize(.regular)
        }
        .frame(maxWidth: .infinity)
        .padding(.vertical, 32)
        .padding(.horizontal, 20)
        .background(dropZoneBackground)
        .overlay(dropZoneBorder)
        .onDrop(of: [.fileURL], isTargeted: $isDropTargeted) { providers in
            handleDrop(providers)
        }
        .accessibilityLabel("Drop zone for files and folders to transfer")
        .accessibilityHint("Drop files here or use the Choose files button.")
    }

    private func handleDrop(_ providers: [NSItemProvider]) -> Bool {
        var handled = false
        for provider in providers where provider.hasItemConformingToTypeIdentifier(UTType.fileURL.identifier) {
            provider.loadItem(forTypeIdentifier: UTType.fileURL.identifier, options: nil) { item, _ in
                guard let data = item as? Data,
                      let url = URL(dataRepresentation: data, relativeTo: nil) else { return }
                DispatchQueue.main.async {
                    let path = url.path
                    if !self.droppedPaths.contains(path) {
                        self.droppedPaths.append(path)
                    }
                }
            }
            handled = true
        }
        return handled
    }

    // MARK: - Pickers row

    private var pickersRow: some View {
        HStack(spacing: 12) {
            // Direction segmented control
            Picker("Direction", selection: $direction) {
                ForEach(TransferDirection.allCases) { d in
                    Text(d.label).tag(d)
                }
            }
            .pickerStyle(.segmented)
            .controlSize(.small)
            .onChange(of: direction) { _ in
                // Clear dropped paths when direction changes — the operation
                // semantics are different.
                droppedPaths.removeAll()
            }

            // Disk picker — only meaningful when moving TO a drive; a
            // restore returns each item to its own recorded original
            // location, so no destination disk is chosen.
            if direction == .toDrive {
                Picker("Disk", selection: $selectedDiskUUID) {
                    Text("Select disk…").tag("")
                    ForEach(disks, id: \.uuid) { disk in
                        Text("\(disk.name)  ·  \(DiskCard.bytes(disk.freeBytes)) free")
                            .tag(disk.uuid)
                    }
                }
                .pickerStyle(.menu)
                .controlSize(.small)
                .disabled(disks.isEmpty)
            }

            Spacer()
        }
    }

    // MARK: - Direction options

    /// The only knobs the CLI actually implements for each direction,
    /// with copy that matches what the runner will execute.
    private var directionOptions: some View {
        HStack(spacing: 12) {
            switch direction {
            case .toDrive:
                Image(systemName: "link")
                    .foregroundStyle(.secondary)
                Text("Move and leave a link — apps and tools still find the item where it was. Needs the drive plugged in.")
                    .font(.caption)
                    .foregroundStyle(.secondary)
                    .lineLimit(2)
            case .toMac:
                Toggle("Keep the external copy afterwards", isOn: $keepExternalCopy)
                    .controlSize(.small)
                    .help("Maps to restore --keep. The item leaves the registry either way.")
                Text(keepExternalCopy
                     ? "Copies the item back and keeps the external copy. The item leaves the registry either way."
                     : "Copies the item back, then removes the external copy and the registry entry.")
                    .font(.caption)
                    .foregroundStyle(.secondary)
                    .lineLimit(2)
            }

            Spacer()
        }
    }

    // MARK: - Queue section

    private var queueSection: some View {
        VStack(alignment: .leading, spacing: 8) {
            SectionHeader(
                title: "Ready to transfer",
                metadata: "\(droppedPaths.count) item\(droppedPaths.count == 1 ? "" : "s")"
            )

            ForEach(droppedPaths, id: \.self) { path in
                HStack(spacing: 8) {
                    Image(systemName: iconForPath(path))
                        .foregroundStyle(.secondary)
                        .frame(width: 20)
                    Text((path as NSString).lastPathComponent)
                        .lineLimit(1)
                    Spacer()
                    MonoText(path, size: MonoSize.caption2, color: .secondary)
                        .lineLimit(1)
                        .truncationMode(.middle)
                        .frame(maxWidth: 200)
                    Button {
                        droppedPaths.removeAll { $0 == path }
                    } label: {
                        Image(systemName: "xmark.circle.fill")
                            .foregroundStyle(.secondary)
                    }
                    .buttonStyle(.plain)
                    .help("Remove from queue")
                    .accessibilityLabel("Remove \((path as NSString).lastPathComponent) from queue")
                }
                .padding(.vertical, 4)
            }

            HStack {
                Button("Clear all") { droppedPaths.removeAll() }
                    .controlSize(.small)
                Spacer()
                Button("Review & confirm…") {
                    showConfirmation = true
                }
                .buttonStyle(.borderedProminent)
                .controlSize(.small)
                .disabled(!canReview)
            }
            .padding(.top, 4)
        }
        .padding(12)
        .background(.quinary, in: RoundedRectangle(cornerRadius: 10))
    }

    /// A drive transfer needs a chosen disk; a restore targets each
    /// item's own recorded original location, so no disk is required.
    private var canReview: Bool {
        guard state.canRunWrites, !droppedPaths.isEmpty else { return false }
        return direction == .toMac || !selectedDiskUUID.isEmpty
    }

    private func iconForPath(_ path: String) -> String {
        if path.hasSuffix(".app") { return "app.grid" }
        var isDir: ObjCBool = false
        if FileManager.default.fileExists(atPath: path, isDirectory: &isDir), isDir.boolValue {
            return "folder"
        }
        return "doc"
    }
}

// MARK: - Supporting types

enum TransferDirection: String, CaseIterable, Identifiable {
    case toDrive
    case toMac

    var id: String { rawValue }

    var label: String {
        switch self {
        case .toDrive: return "To a drive"
        case .toMac: return "To this Mac"
        }
    }
}

// MARK: - Confirmation sheet

/// Confirmation sheet shown before any transfer executes. Lists every
/// queued item, the destination, and exactly what will happen. The runner
/// is invoked only after explicit confirmation, and only with operations
/// the CLI implements.
struct TransferConfirmationSheet: View {
    @ObservedObject var state: AppState
    let paths: [String]
    let diskUUID: String
    let direction: TransferDirection
    let keepExternalCopy: Bool
    let onDone: () -> Void

    @Environment(\.dismiss) private var dismiss

    private var disk: DiskVolume? {
        state.disks?.disks.first { $0.uuid == diskUUID }
    }

    var body: some View {
        VStack(alignment: .leading, spacing: 16) {
            Text("Confirm Transfer")
                .font(.title2).fontWeight(.semibold)

            // Summary
            VStack(alignment: .leading, spacing: 8) {
                Label("Direction", systemImage: "arrow.right.circle")
                    .font(.headline)
                Text(direction.label)
                    .foregroundStyle(.secondary)

                switch direction {
                case .toDrive:
                    if let disk {
                        Label("Destination", systemImage: "externaldrive")
                            .font(.headline)
                        MonoText("\(disk.name) → \(disk.mountPoint)/extmover/",
                                 size: MonoSize.caption, color: .secondary)
                            .textSelection(.enabled)
                    }
                case .toMac:
                    Label("Destination", systemImage: "arrow.uturn.left.circle")
                        .font(.headline)
                    Text("Each item's original location on this Mac (the path its symlink sits at)")
                        .foregroundStyle(.secondary)
                }

                Label("Operation", systemImage: direction == .toDrive ? "link" : "arrow.uturn.left")
                    .font(.headline)
                Text(operationSummary)
                    .foregroundStyle(.secondary)
            }

            Divider()

            // Item list
            VStack(alignment: .leading, spacing: 4) {
                Text("\(paths.count) item\(paths.count == 1 ? "" : "s")")
                    .font(.headline)
                ScrollView {
                    ForEach(paths, id: \.self) { path in
                        HStack {
                            Image(systemName: path.hasSuffix(".app") ? "app.grid" : "folder")
                                .foregroundStyle(.secondary)
                            MonoText(path, size: MonoSize.caption, color: .primary)
                                .lineLimit(1)
                                .truncationMode(.middle)
                        }
                        .padding(.vertical, 2)
                    }
                }
                .frame(maxHeight: 200)
            }

            // Warning — direction-aware, matching what will actually run.
            Label {
                Text(warningText)
            } icon: {
                Image(systemName: "exclamationmark.triangle.fill")
            }
            .foregroundStyle(DesignSystem.warning)
            .font(.caption)

            Divider()

            // Actions
            HStack {
                Button("Cancel") { dismiss() }
                    .keyboardShortcut(.cancelAction)
                Spacer()
                Button("Start transfer") {
                    startTransfer()
                    dismiss()
                    onDone()
                }
                .keyboardShortcut(.defaultAction)
                .buttonStyle(.borderedProminent)
                .disabled(!state.canRunWrites)
            }
        }
        .padding(24)
        .frame(minWidth: 480)
    }

    /// Exactly what the runner will execute, in the CLI's own terms.
    private var operationSummary: String {
        switch direction {
        case .toDrive:
            return "Move and leave a link: copy to the external disk, verify against a SHA-256 manifest, then replace the original with a symlink."
        case .toMac:
            return keepExternalCopy
                ? "Restore and keep the external copy (restore --keep): copy back, verify, replace the symlink with the real data. The registry entry is removed."
                : "Restore: copy back, verify, replace the symlink with the real data, then remove the external copy and the registry entry."
        }
    }

    private var warningText: String {
        let batch = paths.count > 1
            ? " Items run one at a time; if one fails, the rest are not started."
            : ""
        switch direction {
        case .toDrive:
            return "Each item will be copied, verified against a SHA-256 manifest, then replaced by a symlink. This is not a backup — ensure the external disk is backed up independently.\(batch)"
        case .toMac:
            return "Only tracked moves can be restored: each path must be the symlink ExtMover left at the item's original location. Items that are not tracked are refused by the CLI.\(batch)"
        }
    }

    private func startTransfer() {
        // Execute the confirmed items strictly ONE AT A TIME, chained off
        // each item's settlement. The write seam cancels any in-flight
        // operation when a new one starts (only one write runs at a time),
        // so a naive for-loop would silently cancel every item but the
        // last — a confirmed item must never no-op. The chain stops at the
        // first failure: the failure dialog stays up and the remaining
        // items are never started, which the sheet's copy announces.
        var remaining = paths
        func runNext() {
            guard let path = remaining.first else { return }
            remaining.removeFirst()
            let hasMore = !remaining.isEmpty
            let onSettled: (Bool) -> Void = { succeeded in
                if succeeded, hasMore { runNext() }
            }
            switch direction {
            case .toDrive:
                state.runMove(source: path, diskUUID: diskUUID, onSettled: onSettled)
            case .toMac:
                state.runRestore(source: path, keepCopy: keepExternalCopy, onSettled: onSettled)
            }
        }
        runNext()
    }
}
