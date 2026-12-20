import SwiftUI

/// The regular manager window (⌘O): the same read-only truth as the panel,
/// laid out as a table with disk capacity and warnings, plus a filter bar
/// (All / Needs attention, disk, source-or-target path) that narrows the
/// view of the current snapshot only. Selecting an entry toggles a compact
/// diagnostics detail — an explicit Verify action and the entry's lifecycle
/// history — whose state and race guards live in AppState.
struct ManagerView: View {
    @EnvironmentObject private var app: AppState
    /// Off-screen renderers (ImageRenderer) draw ScrollView content blank;
    /// the debug capture sets this false to render the same content directly.
    var wrapsInScrollView = true
    /// Local view state only: filtering is a pure lens over the published
    /// snapshot and never touches AppState, the CLI or the registry.
    @State private var filter = ManagerFilter()

    var body: some View {
        VStack(alignment: .leading, spacing: 0) {
            toolbar
            Divider()
            if app.phase == .ready, let status = app.status {
                filterBar
                Divider()
                content(status)
                    .modifier(ScrollIfRequested(wrap: wrapsInScrollView))
            } else {
                gate
            }
        }
        .frame(minWidth: 620, minHeight: 380)
        .onChange(of: app.status) { status in
            // Refresh/remount/removal: clear a disk selection the new
            // snapshot no longer knows, so the list cannot hide empty.
            guard let status else { return }
            filter = filter.reconciled(to: status)
        }
    }

    private func content(_ status: StatusReport) -> some View {
        let visible = filter.apply(to: status)
        return VStack(alignment: .leading, spacing: 14) {
            VStack(alignment: .leading, spacing: 8) {
                HStack {
                    Text("Links").font(.caption).fontWeight(.semibold).foregroundStyle(.secondary)
                    Spacer()
                    Text("\(visible.count) of \(status.entries.count) shown")
                        .font(.caption)
                        .foregroundStyle(.secondary)
                }
                .accessibilityElement(children: .ignore)
                .accessibilityLabel("Links: showing \(visible.count) of \(status.entries.count) entries")

                if visible.isEmpty {
                    emptyState
                } else {
                    ForEach(visible, id: \.id) { entry in
                        VStack(alignment: .leading, spacing: 4) {
                            entryRow(entry)
                            // The compact diagnostics detail rides directly
                            // under its entry; only one can exist.
                            if app.selectedEntryID == entry.id {
                                ManagerDiagnosticsView(entry: entry)
                            }
                        }
                    }
                }
            }
            if let disks = app.disks, !disks.disks.isEmpty {
                VStack(alignment: .leading, spacing: 8) {
                    HStack {
                        Text("Disks").font(.caption).fontWeight(.semibold).foregroundStyle(.secondary)
                        Text("snapshot totals").font(.caption).foregroundStyle(.tertiary)
                    }
                    .accessibilityElement(children: .ignore)
                    .accessibilityLabel("Disks: snapshot totals, unaffected by filters")
                    ForEach(disks.disks, id: \.uuid) { volume in
                        DiskCard(volume: volume,
                                 trackedLinks: diskProjection.linkCount(forDiskUUID: volume.uuid))
                    }
                }
            }
        }
        .padding(14)
        .frame(maxWidth: .infinity, alignment: .leading)
    }

    private struct ScrollIfRequested: ViewModifier {
        let wrap: Bool
        func body(content: Content) -> some View {
            if wrap {
                ScrollView { content }
            } else {
                content
            }
        }
    }

    /// The whole card is one keyboard-reachable toggle for the diagnostics
    /// detail. Selection lives in AppState (never view state), so refresh
    /// reconciliation and the race guards see it.
    private func entryRow(_ entry: StatusEntry) -> some View {
        Button {
            app.selectEntry(app.selectedEntryID == entry.id ? nil : entry)
        } label: {
            entryCard(entry)
                .contentShape(Rectangle())
        }
        .buttonStyle(.plain)
        .accessibilityHint("Shows the entry's verification and lifecycle history.")
        .accessibilityAddTraits(app.selectedEntryID == entry.id ? [.isSelected] : [])
    }

    private func entryCard(_ entry: StatusEntry) -> some View {
        VStack(alignment: .leading, spacing: 3) {
            HStack {
                StateChip(entry: entry)
                // One bounded line, compacted in the middle: the head and
                // the distinguishing file name stay visible, and a deeply
                // nested path can never wrap the row taller. The combined
                // element below keeps the full path for VoiceOver, and the
                // detail surface holds the selectable copy.
                Text(entry.source)
                    .font(.system(.body, design: .monospaced))
                    .lineLimit(1)
                    .truncationMode(.middle)
                Spacer()
                Text(DiskCard.bytes(entry.recordedSizeBytes)).foregroundStyle(.secondary)
            }
            // Middle truncation keeps the caption's tail — the disk name and
            // moved date — visible instead of spending both lines on a long
            // target path.
            Text("→ \(entry.externalPath) · disk \(entry.diskName)\(entry.diskMounted ? "" : " (not mounted)") · moved \(entry.movedAt.formatted(date: .abbreviated, time: .omitted))")
                .font(.caption)
                .foregroundStyle(.secondary)
                .lineLimit(2)
                .truncationMode(.middle)
            ForEach(entry.warningTexts, id: \.self) { warning in
                Label(warning, systemImage: "info.circle")
                    .font(.caption2)
                    .foregroundStyle(.secondary)
            }
        }
        .padding(8)
        .background(.quinary, in: RoundedRectangle(cornerRadius: 8))
        .accessibilityElement(children: .combine)
    }

    /// One row when the window is wide, stacked rows when it is narrow —
    /// ViewThatFits picks whichever fits instead of truncating controls.
    private var filterBar: some View {
        ViewThatFits(in: .horizontal) {
            HStack(spacing: 10) { filterControls }
            VStack(alignment: .leading, spacing: 8) { filterControls }
        }
        .padding(.horizontal, 10)
        .padding(.vertical, 8)
    }

    @ViewBuilder
    private var filterControls: some View {
        Picker("Show", selection: $filter.scope) {
            ForEach(ManagerScope.allCases) { scope in
                Text(scope.label).tag(scope)
            }
        }
        .pickerStyle(.segmented)
        .controlSize(.small)
        .frame(minWidth: 190, idealWidth: 210)
        .accessibilityLabel("Show")
        .accessibilityValue(filter.scope.label)
        .accessibilityHint("Needs attention lists only broken links. Sleeping entries from offline disks stay under All.")

        diskPicker

        searchField

        if filter.isActive {
            Button("Reset filters") { filter = ManagerFilter() }
                .controlSize(.small)
                .help("Clear scope, disk and path filters")
        }
    }

    private var diskPicker: some View {
        let disks = diskProjection.disks
        return Picker("Disk", selection: $filter.diskUUID) {
            Text("All disks").tag(String?.none)
            ForEach(disks) { disk in
                Text(disk.isMounted ? disk.name : "\(disk.name) (not mounted)")
                    .tag(String?.some(disk.uuid))
            }
        }
        .pickerStyle(.menu)
        .controlSize(.small)
        .frame(minWidth: 140, idealWidth: 180)
        .accessibilityLabel("Disk")
        .accessibilityHint("Show only links recorded on the chosen disk.")
        .disabled(disks.isEmpty)
    }

    private var searchField: some View {
        HStack(spacing: 4) {
            Image(systemName: "magnifyingglass")
                .foregroundStyle(.secondary)
                .accessibilityHidden(true)
            TextField("Source or target path", text: $filter.query)
                .textFieldStyle(.plain)
                .controlSize(.small)
                .accessibilityLabel("Filter by source or target path")
            if !filter.query.isEmpty {
                Button {
                    filter.query = ""
                } label: {
                    Image(systemName: "xmark.circle.fill").foregroundStyle(.secondary)
                }
                .buttonStyle(.plain)
                .help("Clear the path filter")
                .accessibilityLabel("Clear path filter")
            }
        }
        .padding(.horizontal, 6)
        .padding(.vertical, 3)
        .background(.quinary, in: RoundedRectangle(cornerRadius: 6))
        .frame(minWidth: 170, idealWidth: 230, maxWidth: 300)
    }

    /// Shown when the filters hide every row: a truthful count already sits
    /// in the section header, and Reset is one click away.
    private var emptyState: some View {
        VStack(alignment: .leading, spacing: 8) {
            Text(filter.isActive
                 ? "No links match the current filters."
                 : "No tracked links yet. Use Move… above to relocate a file or folder to an external disk.")
                .foregroundStyle(.secondary)
            if filter.isActive {
                Button("Reset filters") { filter = ManagerFilter() }
                    .controlSize(.small)
                    .help("Clear scope, disk and path filters")
            }
        }
        .padding(12)
        .frame(maxWidth: .infinity, alignment: .leading)
        .background(.quinary, in: RoundedRectangle(cornerRadius: 8))
    }

    private var toolbar: some View {
        HStack {
            Text("Extmover Manager").font(.headline)
            LastCheckedLabel(date: app.lastChecked, isRefreshing: app.isRefreshing)
            Spacer()
            WriteOperationButtons(
                state: app,
                selectedEntry: app.status?.entries.first { $0.id == app.selectedEntryID }
            )
            Button("Refresh") { app.refresh() }
                .keyboardShortcut("r", modifiers: .command)
                .disabled(app.phase != .ready)
        }
        .padding(10)
    }

    @ViewBuilder
    private var gate: some View {
        switch app.phase {
        case .handshaking:
            Text("Checking bundled CLI…").foregroundStyle(.secondary).padding()
        case let .contractMismatch(expected, received):
            VStack(alignment: .leading, spacing: 8) {
                GateCard(icon: "exclamationmark.shield.fill", tint: .red,
                         title: "Contract version mismatch",
                         detail: "This app expects contract v\(expected); the bundled CLI reports v\(received). Operation surfaces are disabled until they match.",
                         actionTitle: "Retry handshake") { app.retryHandshake() }
            }
            .padding()
        case let .failed(message):
            VStack(alignment: .leading, spacing: 8) {
                GateCard(icon: "xmark.shield.fill", tint: .red,
                         title: "Bundled CLI unavailable",
                         detail: message,
                         actionTitle: "Retry handshake") { app.retryHandshake() }
            }
            .padding()
        case .ready:
            EmptyView()
        }
    }

    /// Both disk surfaces in one projection: the picker's rows and the disk
    /// cards' snapshot-total link counts (deliberately not narrowed by the
    /// filter bar).
    private var diskProjection: ManagerDiskProjection {
        guard let status = app.status else { return .empty }
        return ManagerFilter.diskProjection(in: status)
    }
}
