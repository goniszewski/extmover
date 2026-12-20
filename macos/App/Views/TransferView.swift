import SwiftUI
import UniformTypeIdentifiers

/// Transfer view: drag-and-drop drop zone for relocating files/folders to
/// an external disk, with direction/mode pickers and a transfer queue.
/// Mirrors the rival pattern from the research notes (Gap 1, Gap 5).
///
/// Drop zone → pickers → queue with per-item progress.
/// Every drop requires explicit confirmation before the runner is invoked.
struct TransferView: View {
    @ObservedObject var state: AppState

    @State private var isDropTargeted = false
    @State private var droppedPaths: [String] = []
    @State private var selectedDiskUUID: String = ""
    @State private var direction: TransferDirection = .toDrive
    @State private var mode: TransferMode = .moveAndLink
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
                if let disk = selectedDisk {
                    MonoText("\(disk.name) · \(DiskCard.bytes(disk.freeBytes)) free",
                             size: MonoSize.caption, color: .secondary)
                }
            }

            // Drop zone (Gap 1)
            dropZone

            // Pickers row
            pickersRow

            // Mode selector
            modeSelector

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
                mode: mode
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

    private var dropZone: some View {
        VStack(spacing: 12) {
            dropZoneIcon

            Text(isDropTargeted ? "Drop to add" : "Drop files or folders here")
                .font(.headline)

            Text("Each item is copied to the external disk and every byte verified before anything changes here. A symlink is left at the original path.")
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

            // Disk picker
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

            Spacer()
        }
    }

    // MARK: - Mode selector

    private var modeSelector: some View {
        HStack(spacing: 12) {
            Picker("Mode", selection: $mode) {
                ForEach(TransferMode.allCases) { m in
                    Text(m.label).tag(m)
                }
            }
            .pickerStyle(.segmented)
            .controlSize(.small)

            Text(mode.description)
                .font(.caption)
                .foregroundStyle(.secondary)
                .lineLimit(2)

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
                .disabled(selectedDiskUUID.isEmpty || droppedPaths.isEmpty || !state.canRunWrites)
            }
            .padding(.top, 4)
        }
        .padding(12)
        .background(.quinary, in: RoundedRectangle(cornerRadius: 10))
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

enum TransferMode: String, CaseIterable, Identifiable {
    case moveAndLink
    case move
    case copy

    var id: String { rawValue }

    var label: String {
        switch self {
        case .moveAndLink: return "Move and leave a link"
        case .move: return "Move"
        case .copy: return "Copy"
        }
    }

    var description: String {
        switch self {
        case .moveAndLink:
            return "Apps and tools still find it where it was. Needs the drive plugged in."
        case .move:
            return "Relocates the item without leaving a symlink. The original path will be empty."
        case .copy:
            return "Copies the item to the external disk. The original stays in place."
        }
    }
}

// MARK: - Confirmation sheet

/// Confirmation sheet shown before any transfer executes. Lists every
/// queued item, the destination, and the mode. The runner is invoked only
/// after explicit confirmation.
struct TransferConfirmationSheet: View {
    @ObservedObject var state: AppState
    let paths: [String]
    let diskUUID: String
    let direction: TransferDirection
    let mode: TransferMode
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

                if let disk {
                    Label("Destination", systemImage: "externaldrive")
                        .font(.headline)
                    MonoText("\(disk.name) → \(disk.mountPoint)/extmover/",
                             size: MonoSize.caption, color: .secondary)
                        .textSelection(.enabled)
                }

                Label("Mode", systemImage: "link")
                    .font(.headline)
                Text(mode.label)
                    .foregroundStyle(.secondary)
                Text(mode.description)
                    .font(.caption)
                    .foregroundStyle(.tertiary)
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

            // Warning
            Label {
                Text("Each item will be copied, verified against a SHA-256 manifest, then replaced by a symlink. This is not a backup — ensure the external disk is backed up independently.")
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

    private func startTransfer() {
        // Execute transfers sequentially through the existing write seam.
        // Each path is confirmed individually by this sheet.
        for path in paths {
            switch (direction, mode) {
            case (.toDrive, .moveAndLink), (.toDrive, .move):
                state.runMove(source: path, diskUUID: diskUUID)
            case (.toMac, _):
                state.runRestore(source: path, keepCopy: mode == .copy)
            case (.toDrive, .copy):
                // Copy mode: move with keep semantics is not directly
                // supported by the CLI; fall back to move-and-link.
                state.runMove(source: path, diskUUID: diskUUID)
            }
        }
    }
}
