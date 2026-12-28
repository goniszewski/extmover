import SwiftUI

/// The regular manager window (⌘O): the same read-only truth as the panel,
/// laid out with categorized browsing, sort controls, disk capacity cards,
/// conflict banners, and a filter bar. Selecting an entry toggles a compact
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
    /// Dismissed error banners (by identifier).
    @State private var dismissedErrors: Set<String> = []
    /// Which top-level view is shown: the links list, the transfer view,
    /// the home dashboard, or the space analyzer. The links list stays
    /// the default: existing flows (and their tests) open on it, and the
    /// dashboard is one tab away.
    @State private var selectedView: ManagerTopLevelView = .links
    /// Disk pending eject confirmation. Nil means no dialog is shown.
    @State private var pendingEject: DiskVolume? = nil

    var body: some View {
        VStack(alignment: .leading, spacing: 0) {
            toolbar
            Divider()
            if app.phase == .ready, let status = app.status {
                switch selectedView {
                case .dashboard:
                    DashboardView(state: app) { path in
                        // Review from the dashboard: switch to the Space
                        // tab and survey that path there.
                        selectedView = .analyze
                        app.runAnalyze(path: path)
                    }
                case .links:
                    conflictBanner(status)
                    filterBar
                    Divider()
                    content(status)
                        .modifier(ScrollIfRequested(wrap: wrapsInScrollView))
                case .transfer:
                    ScrollView {
                        TransferView(state: app)
                    }
                case .analyze:
                    SpaceAnalyzerView(state: app)
                }
            } else {
                gate
            }
        }
        .frame(minWidth: 680, minHeight: 420)
        .onChange(of: app.status) { status in
            guard let status else { return }
            filter = filter.reconciled(to: status)
        }
        .onChange(of: app.pendingDropPaths) { paths in
            // When files are dropped onto the panel, switch to the
            // Transfer view so the user sees them ready to confirm.
            if !paths.isEmpty {
                selectedView = .transfer
            }
        }
        .sheet(item: $pendingEject) { volume in
            EjectConfirmationDialog(volume: volume) {
                app.ejectDisk(mountPoint: volume.mountPoint, name: volume.name)
                pendingEject = nil
            } onCancel: {
                pendingEject = nil
            }
        }
    }

    // MARK: - Conflict banner (Gap 7)

    @ViewBuilder
    private func conflictBanner(_ status: StatusReport) -> some View {
        if status.summary.brokenCount > 0 {
            ConflictBanner(
                brokenCount: status.summary.brokenCount,
                offlineCount: status.summary.offline,
                actionTitle: "Show broken"
            ) {
                filter.scope = .needsAttention
            }
            .padding(.horizontal, 14)
            .padding(.top, 10)
        }
        if case let .failed(failure) = app.writePhase {
            let id = String(describing: failure)
            if !dismissedErrors.contains(id) {
                ErrorBanner(
                    title: "Operation failed",
                    detail: describeFailure(failure),
                    onDismiss: { dismissedErrors.insert(id) }
                )
                .padding(.horizontal, 14)
                .padding(.top, 10)
            }
        }
        if let refusal = app.ejectRefusal {
            ErrorBanner(
                title: "Eject refused",
                detail: refusal,
                onDismiss: { app.clearEjectRefusal() }
            )
            .padding(.horizontal, 14)
            .padding(.top, 10)
        }
    }

    private func describeFailure(_ failure: WriteFailure) -> String {
        switch failure {
        case let .refused(reason): return reason
        case let .noEnvelope(_, stderr):
            return stderr.isEmpty ? "The CLI produced no readable response." : stderr
        case let .unavailable(reason):
            switch reason {
            case let .launchFailed(path, _): return "CLI not found at \(path)"
            case let .refusedSource(source): return "Refused argument: \(source)"
            case .timedOut: return "The operation timed out."
            case let .outputOverflow(limit): return "Output exceeded \(limit) bytes."
            case .cancelled: return "The operation was cancelled."
            }
        }
    }

    // MARK: - Content

    private func content(_ status: StatusReport) -> some View {
        let visible = filter.apply(to: status)
        return VStack(alignment: .leading, spacing: 14) {
            // Category tabs (Gap 4)
            categoryTabs(status)

            // Native-config guidance cards (Gap 9)
            if let presets = app.presets?.detected {
                GuidanceSection(presets: presets)
            }

            // Entry list
            VStack(alignment: .leading, spacing: 8) {
                SectionHeader(
                    title: filter.category == .all ? "Links" : filter.category.label,
                    metadata: "\(visible.count) of \(status.entries.count) · \(totalBytes(visible))"
                )

                if visible.isEmpty {
                    emptyState
                } else {
                    ForEach(visible, id: \.id) { entry in
                        VStack(alignment: .leading, spacing: 4) {
                            entryRow(entry)
                            if app.selectedEntryID == entry.id {
                                ManagerDiagnosticsView(entry: entry)
                            }
                        }
                    }
                }
            }

            // Disk capacity cards (Gap 3)
            if let disks = app.disks, !disks.disks.isEmpty {
                VStack(alignment: .leading, spacing: 8) {
                    SectionHeader(title: "Disks", metadata: "snapshot totals")
                    ForEach(disks.disks, id: \.uuid) { volume in
                        DiskCapacityCard(
                            volume: volume,
                            trackedLinks: diskProjection.linkCount(forDiskUUID: volume.uuid),
                            movedBytes: movedBytes(on: volume.uuid),
                            onEject: { pendingEject = volume }
                        )
                    }
                }
            }
        }
        .padding(14)
        .frame(maxWidth: .infinity, alignment: .leading)
    }

    private func totalBytes(_ entries: [StatusEntry]) -> String {
        let total = entries.reduce(0) { $0 + $1.recordedSizeBytes }
        return DiskCard.bytes(total)
    }

    private func movedBytes(on diskUUID: String) -> Int64? {
        guard let status = app.status else { return nil }
        let entries = status.entries.filter { $0.diskUUID == diskUUID }
        guard !entries.isEmpty else { return nil }
        return entries.reduce(0) { $0 + $1.recordedSizeBytes }
    }

    // MARK: - Category tabs (Gap 4)

    private func categoryTabs(_ status: StatusReport) -> some View {
        let counts = categoryCounts(status)
        return ScrollView(.horizontal, showsIndicators: false) {
            HStack(spacing: 6) {
                ForEach(ManagerCategory.allCases) { category in
                    let count = counts[category] ?? 0
                    Button {
                        filter.category = category
                    } label: {
                        HStack(spacing: 4) {
                            Image(systemName: category.icon)
                            Text(category.label)
                            if count > 0 {
                                MonoText("\(count)", size: MonoSize.caption2, color: .secondary)
                            }
                        }
                        .padding(.horizontal, 10)
                        .padding(.vertical, 5)
                        .background(
                            filter.category == category
                                ? DesignSystem.accent.opacity(0.15)
                                : Color.clear,
                            in: RoundedRectangle(cornerRadius: 7)
                        )
                        .overlay {
                            RoundedRectangle(cornerRadius: 7)
                                .stroke(
                                    filter.category == category
                                        ? DesignSystem.accent.opacity(0.4)
                                        : Color.primary.opacity(0.1),
                                    lineWidth: 1
                                )
                        }
                        // Without an explicit content shape, a plain-style
                        // button on macOS hit-tests only the drawn glyphs,
                        // not the padded pill — clicks on the pill's padding
                        // fell through. The whole pill must be clickable.
                        .contentShape(Rectangle())
                    }
                    .buttonStyle(.plain)
                    .foregroundStyle(filter.category == category ? .primary : .secondary)
                    .accessibilityLabel("\(category.label), \(count) entries")
                    .accessibilityAddTraits(filter.category == category ? [.isSelected] : [])
                }
            }
        }
        .accessibilityElement(children: .contain)
        .accessibilityLabel("Filter by category")
    }

    private func categoryCounts(_ status: StatusReport) -> [ManagerCategory: Int] {
        var counts: [ManagerCategory: Int] = [:]
        for category in ManagerCategory.allCases {
            counts[category] = status.entries.filter { category.includes($0) }.count
        }
        return counts
    }

    // MARK: - Entry row (monospaced numbers, Gap 6)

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
            HStack(spacing: 8) {
                StateChip(entry: entry)
                Text(entry.source)
                    .font(.system(.body, design: .monospaced))
                    .lineLimit(1)
                    .truncationMode(.middle)
                Spacer()
                MonoText(DiskCard.bytes(entry.recordedSizeBytes), size: MonoSize.caption, color: .secondary)
            }
            HStack(spacing: 4) {
                MonoText("→ \(entry.externalPath)", size: MonoSize.caption2, color: .secondary)
                    .lineLimit(1)
                    .truncationMode(.middle)
                Text("· disk \(entry.diskName)\(entry.diskMounted ? "" : " (not mounted)") · moved \(entry.movedAt.formatted(date: .abbreviated, time: .omitted))")
                    .font(.caption2)
                    .foregroundStyle(.tertiary)
            }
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

    // MARK: - Filter bar (sort + category + scope + disk + search)

    private var filterBar: some View {
        ViewThatFits(in: .horizontal) {
            // One compact row at the default window width: filters on the
            // left, path search on the right. Picker labels are hidden —
            // the segmented values are self-describing and each picker
            // keeps an explicit accessibility label — and the fixed
            // min/ideal widths are gone: they totalled ~900pt, wider than
            // the window, which is what forced the stacked fallback.
            HStack(spacing: 8) {
                sortPicker
                scopePicker
                diskPicker
                Spacer(minLength: 0)
                searchField
                resetButton
            }
            // Narrow windows: two compact rows, still label-free.
            VStack(alignment: .leading, spacing: 6) {
                HStack(spacing: 8) {
                    sortPicker
                    scopePicker
                    diskPicker
                }
                HStack(spacing: 8) {
                    searchField
                    resetButton
                }
            }
        }
        .padding(.horizontal, 12)
        .padding(.vertical, 6)
    }

    private var sortPicker: some View {
        Picker("Sort", selection: $filter.sort) {
            ForEach(ManagerSort.allCases) { sort in
                Text(sort.label).tag(sort)
            }
        }
        .pickerStyle(.segmented)
        .controlSize(.small)
        .labelsHidden()
        .accessibilityLabel("Sort order")
        .accessibilityValue(filter.sort.label)
    }

    private var scopePicker: some View {
        Picker("Show", selection: $filter.scope) {
            ForEach(ManagerScope.allCases) { scope in
                Text(scope.label).tag(scope)
            }
        }
        .pickerStyle(.segmented)
        .controlSize(.small)
        .labelsHidden()
        .accessibilityLabel("Show")
        .accessibilityValue(filter.scope.label)
    }

    @ViewBuilder
    private var resetButton: some View {
        if filter.isActive {
            Button("Reset") { filter = ManagerFilter() }
                .controlSize(.small)
                .help("Clear scope, disk, category and path filters")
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
        .labelsHidden()
        .accessibilityLabel("Disk")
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
        .frame(minWidth: 160, idealWidth: 240, maxWidth: 320)
    }

    // MARK: - Empty state (Gap 11)

    private var emptyState: some View {
        if filter.isActive {
            EmptyStateView(
                icon: "magnifyingglass",
                title: "No links match",
                detail: "No entries match the current filters. Try a different category, disk, or search term.",
                actionTitle: "Reset filters"
            ) {
                filter = ManagerFilter()
            }
        } else {
            EmptyStateView(
                icon: "externaldrive.badge.plus",
                title: "No tracked links yet",
                detail: "Move a file or folder to an external disk to free up space. A symlink is left behind so everything keeps working."
            )
        }
    }

    // MARK: - Toolbar

    private var toolbar: some View {
        // The view switcher carries four segments, so at the minimum window
        // width the full toolbar cannot fit: ViewThatFits drops the
        // last-checked label first rather than clipping any control.
        ViewThatFits(in: .horizontal) {
            HStack(spacing: 10) {
                viewPicker
                LastCheckedLabel(date: app.lastChecked, isRefreshing: app.isRefreshing)
                Spacer()
                toolbarActions
            }
            HStack(spacing: 10) {
                viewPicker
                Spacer()
                toolbarActions
            }
        }
        .padding(.horizontal, 12)
        .padding(.vertical, 8)
    }

    private var toolbarActions: some View {
        HStack(spacing: 8) {
            WriteOperationButtons(
                state: app,
                selectedEntry: app.status?.entries.first { $0.id == app.selectedEntryID }
            )
            Button("Refresh") { Task { await app.refresh() } }
                .keyboardShortcut("r", modifiers: .command)
                .disabled(app.phase != .ready)
        }
    }

    /// Top-level view switcher (Links / Transfer), carried by the toolbar
    /// so it costs no dedicated row. The native title bar already shows
    /// the window title, so the content no longer repeats it; the picker
    /// label is hidden (its values are self-describing) while the
    /// accessibility label is kept explicit.
    private var viewPicker: some View {
        Picker("View", selection: $selectedView) {
            ForEach(ManagerTopLevelView.allCases) { view in
                Label(view.label, systemImage: view.icon).tag(view)
            }
        }
        .pickerStyle(.segmented)
        .controlSize(.small)
        .labelsHidden()
        .disabled(app.phase != .ready)
        .accessibilityLabel("View")
    }

    // MARK: - Gate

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
                         actionTitle: "Retry handshake") { Task { await app.retryHandshake() } }
            }
            .padding()
        case let .failed(message):
            VStack(alignment: .leading, spacing: 8) {
                GateCard(icon: "xmark.shield.fill", tint: .red,
                         title: "Bundled CLI unavailable",
                         detail: message,
                         actionTitle: "Retry handshake") { Task { await app.retryHandshake() } }
            }
            .padding()
        case .ready:
            EmptyView()
        }
    }

    // MARK: - Helpers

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

    private var diskProjection: ManagerDiskProjection {
        guard let status = app.status else { return .empty }
        return ManagerFilter.diskProjection(in: status)
    }
}
