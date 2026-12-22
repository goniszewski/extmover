import Foundation

/// Space analysis and suggestions-dashboard state for AppState. Every
/// command here is read-only and runs through the bounded diagnostic
/// seam (`DiagnosticRunning`), so a survey can never mutate the
/// registry or filesystem, and a slow walk is bounded by the runner's
/// deadline, output cap, and cancellation.
///
/// Identity guards mirror the entry-diagnostics pattern: every start
/// renews a request ID, and a finishing answer applies only while its
/// request is still current — a superseded or cancelled survey's late
/// answer is dropped, never rendered.
extension AppState {

    /// One disk-usage survey's lifecycle.
    enum AnalysisPhase: Equatable {
        case idle
        case running(path: String)
        case loaded(AnalyzeReport)
        case failed(String, path: String)
    }

    /// The suggestions dashboard's measurement lifecycle. `measuring`
    /// carries per-candidate progress streamed from the CLI: `measured`
    /// candidates finished out of `total` (0 while the total is still
    /// unknown), and the name of the candidate being measured.
    enum PresetSizesPhase: Equatable {
        case idle
        case measuring(measured: Int, total: Int, currentName: String)
        case loaded
        case failed(String)
    }

    /// True when the analysis controls can actually run their child.
    var canRunAnalysis: Bool {
        phase == .ready && diagnosticRunner != nil
    }

    /// Starts a read-only disk-usage survey of `path`. Supersedes any
    /// running survey (its late answer is dropped by the request
    /// identity guard). Drill-down is just another call with the tapped
    /// segment's path.
    func runAnalyze(path: String, depth: Int = 3, maxNodes: Int = 20_000) {
        guard canRunAnalysis, let runner = diagnosticRunner else { return }
        analysisTask?.cancel()
        analysisTask = nil
        analysisRequestID = UUID()
        let requestID = analysisRequestID
        analysis = .running(path: path)
        analysisTask = Task { [weak self] in
            let result = await runner.run(.analyze(path: path, depth: depth, maxNodes: maxNodes))
            guard !Task.isCancelled else { return }
            await self?.finishAnalyze(path: path, requestID: requestID, result: result)
        }
    }

    /// Cancels a running survey and records the idle state.
    func cancelAnalysis() {
        analysisTask?.cancel()
        analysisTask = nil
        analysisRequestID = UUID()
        if case .running = analysis {
            analysis = .idle
        }
    }

    /// Applies a survey answer only while it is still current: same
    /// request identity. Anything else is dropped.
    private func finishAnalyze(path: String, requestID: UUID, result: DiagnosticResult) {
        guard analysisRequestID == requestID else { return }
        switch result {
        case let .captured(capture):
            if capture.exitStatus == 0, let report = try? Contract.decodeAnalyze(capture.stdout) {
                analysis = .loaded(report)
            } else {
                let stderr = String(decoding: capture.stderr, as: UTF8.self)
                    .trimmingCharacters(in: .whitespacesAndNewlines)
                analysis = .failed(stderr.isEmpty ? "The survey produced no readable answer (exit \(capture.exitStatus))." : stderr,
                                   path: path)
            }
        case let .unavailable(failure):
            analysis = .failed(describeUnavailable(failure), path: path)
        }
        analysisTask = nil
    }

    /// Loads detected relocation candidates with measured sizes for the
    /// suggestions dashboard. Publishes a truthful lifecycle: `measuring`
    /// with streamed per-candidate progress while the CLI walks the
    /// caches, then `loaded` or `failed` with a readable reason. Failure
    /// leaves any previously measured value untouched — the dashboard
    /// keeps showing it and surfaces the error beside it, never as a
    /// fake zero.
    func loadPresetSizes() {
        guard canRunAnalysis, let runner = diagnosticRunner else {
            // A click that cannot run must say so, never no-op silently.
            presetSizesTask?.cancel()
            presetSizesTask = nil
            presetSizesRequestID = UUID()
            presetSizesPhase = .failed(
                "Measurement is unavailable: the read-only diagnostic channel is not ready.")
            return
        }
        presetSizesTask?.cancel()
        presetSizesTask = nil
        presetSizesRequestID = UUID()
        let requestID = presetSizesRequestID
        presetSizesPhase = .measuring(measured: 0, total: 0, currentName: "")
        presetSizesTask = Task { [weak self] in
            let result = await runner.run(.presetsWithSizes, onProgress: { [weak self] event in
                // The runner invokes this from its pipe-reading queue;
                // hop to the main actor before touching published state.
                Task { @MainActor [weak self] in
                    self?.applyPresetProgress(event, requestID: requestID)
                }
            })
            guard !Task.isCancelled else { return }
            await self?.finishPresetSizes(requestID: requestID, result: result)
        }
    }

    /// Applies one streamed progress event only while its request is
    /// still current and a measurement is actually running — a late
    /// event from a superseded run is dropped, never rendered.
    func applyPresetProgress(_ event: ProgressEvent, requestID: UUID) {
        guard presetSizesRequestID == requestID else { return }
        guard case .measuring = presetSizesPhase else { return }
        let name = event.message ?? event.currentFile.map { ($0 as NSString).lastPathComponent } ?? ""
        presetSizesPhase = .measuring(measured: Int(event.filesDone),
                                      total: Int(event.filesTotal),
                                      currentName: name)
    }

    private func finishPresetSizes(requestID: UUID, result: DiagnosticResult) {
        guard presetSizesRequestID == requestID else { return }
        switch result {
        case let .captured(capture):
            if capture.exitStatus == 0, let report = try? Contract.decodePresets(capture.stdout) {
                presetSizes = report.detected
                presetSizesPhase = .loaded
            } else {
                let stderr = String(decoding: capture.stderr, as: UTF8.self)
                    .trimmingCharacters(in: .whitespacesAndNewlines)
                presetSizesPhase = .failed(stderr.isEmpty
                    ? "The measurement produced no readable answer (exit \(capture.exitStatus))."
                    : stderr)
            }
        case let .unavailable(failure):
            presetSizesPhase = .failed(describeUnavailable(failure))
        }
        presetSizesTask = nil
    }

    /// Re-measures the suggestions dashboard after a write changed what
    /// is local: a move reclaims a preset path (it becomes a symlink,
    /// which detection no longer offers), a restore brings it back. Runs
    /// only when sizes were already loaded — the dashboard is showing
    /// them — so a write never starts a slow scan the user never asked
    /// for. The measurement is async with its own truthful progress
    /// state, and a late answer from a superseded run is dropped by the
    /// request identity guard.
    func remeasurePresetSizesIfLoaded() {
        guard presetSizes != nil else { return }
        loadPresetSizes()
    }

    /// Loads the global journal feed for the dashboard's activity list.
    func loadActivityFeed() {
        guard canRunAnalysis, let runner = diagnosticRunner else { return }
        activityFeedTask?.cancel()
        activityFeedRequestID = UUID()
        let requestID = activityFeedRequestID
        activityFeedTask = Task { [weak self] in
            let result = await runner.run(.historyAll)
            guard !Task.isCancelled else { return }
            await self?.finishActivityFeed(requestID: requestID, result: result)
        }
    }

    private func finishActivityFeed(requestID: UUID, result: DiagnosticResult) {
        guard activityFeedRequestID == requestID else { return }
        if case let .captured(capture) = result,
           capture.exitStatus == 0,
           let report = try? Contract.decodeHistory(capture.stdout) {
            activityFeed = report.events
        }
        activityFeedTask = nil
    }

    /// Renders a bounded-runner non-answer as user-readable text.
    private func describeUnavailable(_ failure: DiagnosticUnavailable) -> String {
        switch failure {
        case let .launchFailed(path, _): return "CLI not found at \(path)"
        case let .refusedSource(source): return "Refused argument: \(source)"
        case .timedOut: return "The survey timed out."
        case let .outputOverflow(limit): return "Survey output exceeded \(limit) bytes."
        case .cancelled: return "The survey was cancelled."
        }
    }

    // MARK: - Suggestions (pure derivation from loaded state)

    /// One ranked relocation suggestion for the dashboard.
    struct SpaceSuggestion: Equatable, Identifiable {
        let id: String
        let name: String
        let path: String
        let sizeBytes: Int64
        let category: String
        let regenerable: Bool
        let method: String
        /// The preset's own caution text, when it carries one (e.g.
        /// "LM Studio may not follow symlinks for model loading").
        let warning: String?

        /// The hover tooltip for the row's icon and regenerable badge:
        /// what the icon means, plus the preset's own warning when it
        /// carries one. Kept on the model so tests can pin the copy.
        var iconHelpText: String {
            let meaning = regenerable
                ? "Regenerable — the tool that owns this data recreates it on its own after a move (re-download, rebuild, or prune)."
                : "Not regenerable — moving this data will not bring it back automatically."
            if let warning, !warning.isEmpty {
                return "\(meaning) Warning: \(warning)"
            }
            return meaning
        }
    }

    /// Detected candidates ranked by measured size, largest first.
    /// Candidates without a measured size sort last (their size is
    /// unknown, never assumed zero).
    var suggestions: [SpaceSuggestion] {
        guard let detected = presetSizes else { return [] }
        return detected
            .map { SpaceSuggestion(id: $0.id, name: $0.name, path: $0.foundPath,
                                   sizeBytes: $0.sizeBytes ?? 0,
                                   category: $0.category,
                                   regenerable: $0.regenerable,
                                   method: $0.method,
                                   warning: $0.warning) }
            .sorted { a, b in
                if a.sizeBytes != b.sizeBytes { return a.sizeBytes > b.sizeBytes }
                return a.name < b.name
            }
    }

    /// The dashboard's headline number: bytes in known safe-to-relocate
    /// locations detected on this Mac. Nil when sizes were never
    /// loaded — the dashboard must show "not measured", not "0 GB".
    var potentialFreeBytes: Int64? {
        guard let detected = presetSizes else { return nil }
        let total = detected.reduce(Int64(0)) { $0 + ($1.sizeBytes ?? 0) }
        return total > 0 ? total : nil
    }
}
