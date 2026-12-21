import SwiftUI

/// "What's taking space?" view: an interactive treemap of a directory
/// tree's disk usage, fed by the read-only `analyze` CLI command through
/// AppState's bounded diagnostic seam.
///
/// Interaction model:
/// - tap a segment to select it (details bar shows name, size, path,
///   preset badge, and actions);
/// - "Drill down" (or double-click a directory segment) re-runs the
///   survey rooted at that path — the CLI always returns exact sizes,
///   so each level is a fresh, truthful read;
/// - "Move…" pre-fills the Transfer view via `pendingDropPaths`, the
///   same seam file drops use — the move itself still requires the
///   Transfer view's explicit confirmation.
///
/// Preset overlay: segments whose path matches a detected preset's
/// found path are tinted and badged ("safe to move" when regenerable),
/// using the presets the app already loaded for the guidance cards.
struct SpaceAnalyzerView: View {
    @ObservedObject var state: AppState

    /// Navigation stack of surveyed root paths; the last entry is the
    /// current root. View-local: it is navigation, not app truth.
    @State private var pathStack: [String] = []
    @State private var selectedPath: String?
    @State private var showFolderPicker = false

    private var currentPath: String? { pathStack.last }

    private var report: AnalyzeReport? {
        if case let .loaded(r) = state.analysis { return r }
        return nil
    }

    /// Detected presets keyed by found path, for the overlay badges.
    private var presetByPath: [String: DetectedPreset] {
        var map: [String: DetectedPreset] = [:]
        for p in state.presets?.detected ?? [] {
            map[p.foundPath] = p
        }
        return map
    }

    var body: some View {
        VStack(alignment: .leading, spacing: 12) {
            header
            Divider()
            content
        }
        .padding(14)
        .frame(minWidth: 560, minHeight: 380)
        .onAppear {
            adoptExternalAnalysis()
        }
        .onChange(of: state.analysis) { _ in
            // A survey started from outside this view (the dashboard's
            // Review buttons) becomes this view's root.
            adoptExternalAnalysis()
        }
        .fileImporter(
            isPresented: $showFolderPicker,
            allowedContentTypes: [.folder],
            allowsMultipleSelection: false
        ) { result in
            if case let .success(urls) = result, let url = urls.first {
                analyzeRoot(url.path)
            }
        }
    }

    // MARK: - Header

    private var header: some View {
        HStack(spacing: 8) {
            Text("Space Analyzer")
                .font(.headline)
            if let report {
                MonoText(DiskCard.bytes(report.logicalBytes), size: MonoSize.caption, color: .secondary)
                if report.truncated {
                    Text("· partial (raise depth)")
                        .font(.caption2)
                        .foregroundStyle(.tertiary)
                }
            }
            Spacer()
            if pathStack.count > 1 {
                Button {
                    goUp()
                } label: {
                    Label("Up", systemImage: "arrow.up")
                }
                .controlSize(.small)
            }
            Button("Choose folder…") { showFolderPicker = true }
                .controlSize(.small)
        }
    }

    // MARK: - Content

    @ViewBuilder
    private var content: some View {
        switch state.analysis {
        case .idle:
            emptyState
        case let .running(path):
            VStack(spacing: 10) {
                ProgressView()
                MonoText("Surveying \(path)…", size: MonoSize.caption, color: .secondary)
                    .lineLimit(1)
                    .truncationMode(.middle)
                Button("Cancel") { state.cancelAnalysis() }
                    .controlSize(.small)
            }
            .frame(maxWidth: .infinity, maxHeight: .infinity)
        case let .failed(message, path):
            EmptyStateView(
                icon: "exclamationmark.triangle",
                title: "Survey failed",
                detail: message,
                actionTitle: "Retry"
            ) {
                state.runAnalyze(path: path)
            }
            .frame(maxWidth: .infinity, maxHeight: .infinity)
        case let .loaded(report):
            VStack(alignment: .leading, spacing: 10) {
                breadcrumb(report)
                treemap(report)
                detailsBar(report)
            }
        }
    }

    private var emptyState: some View {
        EmptyStateView(
            icon: "chart.pie",
            title: "What's taking space?",
            detail: "Survey a folder to see its disk usage as an interactive treemap. Sizes are exact; symlinks are never followed. Nothing is modified.",
            actionTitle: "Choose folder…"
        ) {
            showFolderPicker = true
        }
        .frame(maxWidth: .infinity, maxHeight: .infinity)
        .overlay(alignment: .bottom) {
            HStack(spacing: 8) {
                quickPick("Home", path: NSHomeDirectory())
                quickPick("Downloads", path: (NSHomeDirectory() as NSString).appendingPathComponent("Downloads"))
                quickPick("Library", path: (NSHomeDirectory() as NSString).appendingPathComponent("Library"))
            }
            .padding(.bottom, 8)
        }
    }

    private func quickPick(_ label: String, path: String) -> some View {
        Button(label) { analyzeRoot(path) }
            .controlSize(.small)
    }

    // MARK: - Breadcrumb

    private func breadcrumb(_ report: AnalyzeReport) -> some View {
        ScrollView(.horizontal, showsIndicators: false) {
            HStack(spacing: 4) {
                ForEach(Array(pathStack.enumerated()), id: \.offset) { index, path in
                    let isLast = index == pathStack.count - 1
                    Button {
                        guard !isLast else { return }
                        pathStack.removeLast(pathStack.count - index)
                        selectedPath = nil
                        state.runAnalyze(path: path)
                    } label: {
                        Text((path as NSString).lastPathComponent)
                            .font(.caption)
                            .foregroundStyle(isLast ? .primary : DesignSystem.accent)
                    }
                    .buttonStyle(.plain)
                    .disabled(isLast)
                    if !isLast {
                        Image(systemName: "chevron.right")
                            .font(.caption2)
                            .foregroundStyle(.tertiary)
                    }
                }
            }
        }
        .frame(height: 20)
    }

    // MARK: - Treemap

    private func treemap(_ report: AnalyzeReport) -> some View {
        GeometryReader { geo in
            let segments = report.tree.segments
                .filter { $0.sizeBytes > 0 }
                .sorted { $0.sizeBytes > $1.sizeBytes }
            let items = segments.map {
                TreemapItem(id: $0.path, weight: Double($0.sizeBytes))
            }
            let rects = TreemapLayout.layout(items: items, in: CGRect(origin: .zero, size: geo.size))
            let byID = Dictionary(uniqueKeysWithValues: segments.map { ($0.path, $0) })

            ZStack(alignment: .topLeading) {
                ForEach(rects, id: \.id) { trect in
                    if let node = byID[trect.id] {
                        let preset = presetByPath[node.path]
                        let isSelected = selectedPath == node.path
                        let index = rects.firstIndex(where: { $0.id == trect.id }) ?? 0
                        SegmentView(
                            node: node,
                            rect: trect.rect,
                            tint: tint(for: node, preset: preset, index: index),
                            isSelected: isSelected,
                            showsLabel: trect.rect.width > 60 && trect.rect.height > 28
                        )
                        .onTapGesture {
                            selectedPath = node.path
                        }
                        .onTapGesture(count: 2) {
                            drillDown(into: node)
                        }
                        .accessibilityLabel("\(node.name), \(DiskCard.bytes(node.sizeBytes))")
                        .accessibilityHint(node.isDirectory ? "Double-tap to drill down" : "")
                    }
                }
            }
        }
        .frame(minHeight: 220)
        .clipShape(RoundedRectangle(cornerRadius: DesignSystem.radiusMedium))
        .overlay {
            RoundedRectangle(cornerRadius: DesignSystem.radiusMedium)
                .stroke(DesignSystem.cardBorder, lineWidth: 1)
        }
    }

    /// Segment tint: preset-matched segments get the success tint,
    /// everything else cycles through calm accent-derived hues so
    /// neighbors stay distinguishable without rainbow noise.
    private func tint(for node: AnalyzeNode, preset: DetectedPreset?, index: Int) -> Color {
        if preset != nil { return DesignSystem.success.opacity(0.55) }
        let hues: [Color] = [
            DesignSystem.accent.opacity(0.55),
            DesignSystem.accentDeep.opacity(0.55),
            Color.teal.opacity(0.45),
            Color.blue.opacity(0.40),
            Color.indigo.opacity(0.35),
            Color.gray.opacity(0.35),
        ]
        return hues[index % hues.count]
    }

    // MARK: - Details bar

    /// The selected segment within the current report, if any.
    private var selectedNode: AnalyzeNode? {
        guard let selectedPath, let report else { return nil }
        return findNode(report.tree, path: selectedPath)
    }

    @ViewBuilder
    private func detailsBar(_ report: AnalyzeReport) -> some View {
        if let node = selectedNode {
            let preset = presetByPath[node.path]
            HStack(spacing: 10) {
                VStack(alignment: .leading, spacing: 2) {
                    HStack(spacing: 6) {
                        Text(node.name)
                            .font(.subheadline)
                            .fontWeight(.semibold)
                            .lineLimit(1)
                        if let preset {
                            Text(preset.regenerable ? "safe to move" : "relocatable")
                                .font(.caption2)
                                .padding(.horizontal, 6)
                                .padding(.vertical, 2)
                                .background(DesignSystem.successLight, in: Capsule())
                                .foregroundStyle(DesignSystem.success)
                        }
                    }
                    MonoText(node.path, size: MonoSize.caption2, color: .secondary)
                        .lineLimit(1)
                        .truncationMode(.middle)
                }
                Spacer()
                MonoText(DiskCard.bytes(node.sizeBytes), size: MonoSize.caption)
                if node.isDirectory {
                    Button("Drill down") { drillDown(into: node) }
                        .controlSize(.small)
                }
                Button("Move…") {
                    // The same seam file drops use: ManagerView switches
                    // to the Transfer tab, which still requires its own
                    // explicit confirmation before anything runs.
                    state.pendingDropPaths = [node.path]
                }
                .controlSize(.small)
                .buttonStyle(.borderedProminent)
                Button {
                    selectedPath = nil
                } label: {
                    Image(systemName: "xmark.circle.fill")
                        .foregroundStyle(.secondary)
                }
                .buttonStyle(.plain)
            }
            .padding(10)
            .extCard()
        } else {
            Text("Tap a segment for details · double-tap a folder to drill down")
                .font(.caption)
                .foregroundStyle(.tertiary)
        }
    }

    // MARK: - Navigation

    /// Adopts a survey started outside this view (dashboard Review) as
    /// the navigation root, unless the user is already browsing.
    private func adoptExternalAnalysis() {
        guard pathStack.isEmpty, case let .loaded(report) = state.analysis else { return }
        pathStack = [report.path]
    }

    private func analyzeRoot(_ path: String) {
        pathStack = [path]
        selectedPath = nil
        state.runAnalyze(path: path)
    }

    private func drillDown(into node: AnalyzeNode) {
        guard node.isDirectory, node.sizeBytes > 0 else { return }
        pathStack.append(node.path)
        selectedPath = nil
        state.runAnalyze(path: node.path)
    }

    private func goUp() {
        guard pathStack.count > 1 else { return }
        pathStack.removeLast()
        selectedPath = nil
        if let parent = pathStack.last {
            state.runAnalyze(path: parent)
        }
    }

    private func findNode(_ node: AnalyzeNode, path: String) -> AnalyzeNode? {
        if node.path == path { return node }
        for child in node.children {
            if let found = findNode(child, path: path) { return found }
        }
        return nil
    }
}

// MARK: - Segment

/// One treemap segment: a tinted rectangle with an optional label.
private struct SegmentView: View {
    let node: AnalyzeNode
    let rect: CGRect
    let tint: Color
    let isSelected: Bool
    let showsLabel: Bool

    var body: some View {
        ZStack(alignment: .topLeading) {
            Rectangle()
                .fill(tint)
            Rectangle()
                .strokeBorder(isSelected ? DesignSystem.accent : Color.white.opacity(0.6),
                              lineWidth: isSelected ? 2.5 : 1)
            if showsLabel {
                VStack(alignment: .leading, spacing: 1) {
                    Text(node.name)
                        .font(.caption)
                        .fontWeight(.medium)
                        .lineLimit(1)
                    MonoText(DiskCard.bytes(node.sizeBytes), size: MonoSize.caption2,
                             color: .primary.opacity(0.75))
                }
                .padding(5)
            }
        }
        .frame(width: rect.width, height: rect.height)
        .offset(x: rect.minX, y: rect.minY)
        .contentShape(Rectangle())
    }
}
