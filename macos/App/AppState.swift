import Foundation
import SwiftUI

/// Single source of UI truth: runs the launch handshake (`version --json`,
/// fail closed on contract mismatch), refreshes the read-only status and
/// disk read models, and coalesces mount-event storms into one debounced
/// refresh. Only the CLI child ever touches the registry — this store
/// renders its JSON and nothing else.
@MainActor
final class AppState: ObservableObject {
    enum Phase: Equatable {
        case handshaking
        case ready
        /// The bundled CLI speaks a different contract version. Both numbers
        /// are surfaced to the user; every operation surface stays disabled.
        case contractMismatch(expected: Int, received: Int)
        case failed(String)
    }

    @Published private(set) var phase: Phase = .handshaking
    @Published private(set) var status: StatusReport?
    @Published private(set) var disks: DiskReport?
    @Published private(set) var presets: PresetReport?
    @Published private(set) var lastChecked: Date?
    /// File paths dropped onto the menu bar icon. The TransferView
    /// consumes these when it appears. Cleared after consumption.
    @Published var pendingDropPaths: [String] = []
    @Published private(set) var isRefreshing = false
    @Published private(set) var cliVersion: VersionInfo?
    /// Test/observability counter of completed status refreshes.
    @Published private(set) var refreshCount = 0

    /// The entry whose diagnostics detail is shown, if any. Selection is
    /// app state (not view state) so refresh reconciliation and the race
    /// guards live in exactly one place.
    @Published private(set) var selectedEntryID: String?
    /// Read-only diagnostic results keyed by entry ID, bounded by the
    /// latest snapshot (pruned on every refresh).
    @Published private(set) var diagnostics: [String: EntryDiagnostics] = [:]

    let runner: CLIRunning
    /// Mount events inside this window coalesce into a single refresh.
    let debounceInterval: TimeInterval

    private var didStart = false
    private var debounceTask: Task<Void, Never>?
    /// Injectable clock so tests can pin "checked" times.
    var now: () -> Date

    /// The bounded read-only diagnostics child (verify/history/analyze).
    /// `nil` disables every diagnostics control truthfully. Internal
    /// (like `writeRunner`) so same-module extensions can reach it.
    let diagnosticRunner: DiagnosticRunning?
    /// The bounded write-operations child (move/restore/repair/undo).
    /// `nil` disables every write control truthfully.
    let writeRunner: WriteRunning?
    /// The bounded eject child (`diskutil eject` through the same
    /// machinery as writes). `nil` disables eject truthfully.
    let ejectRunner: EjectRunning?
    /// One in-flight task per entry and operation, for cancellation.
    private var verifyTasks: [String: Task<Void, Never>] = [:]
    private var historyTasks: [String: Task<Void, Never>] = [:]
    private var planTasks: [String: Task<Void, Never>] = [:]

    // MARK: - Space analysis + suggestions dashboard state

    /// The current disk-usage survey (Space analyzer view). See
    /// AppState+Analysis.swift for the lifecycle and identity guards.
    /// Setters are internal (like `writePhase`) so the same-module
    /// extension in AppState+Analysis.swift can drive them; views only
    /// read.
    @Published var analysis: AnalysisPhase = .idle
    /// Detected relocation candidates with measured sizes (dashboard).
    @Published var presetSizes: [DetectedPreset]?
    /// The dashboard measurement's lifecycle — drives the headline and
    /// suggestions loading UI. See AppState+Analysis.swift.
    @Published var presetSizesPhase: PresetSizesPhase = .idle
    /// The global journal feed (dashboard activity list), newest last as
    /// the CLI emitted it.
    @Published var activityFeed: [JournalRecord]?
    /// Request identity for the in-flight analysis; renewed on every
    /// start and cancellation so late answers are dropped.
    var analysisRequestID = UUID()
    /// The in-flight analysis task, for cancellation.
    var analysisTask: Task<Void, Never>?
    /// Request identities for the dashboard's one-shot loads.
    var presetSizesRequestID = UUID()
    var activityFeedRequestID = UUID()
    var presetSizesTask: Task<Void, Never>?
    var activityFeedTask: Task<Void, Never>?

    // MARK: - Write operation state

    /// The current write operation's lifecycle phase. Only one write
    /// operation runs at a time. Setter is internal for the AppState+Writes
    /// extension (same module, different file).
    @Published var writePhase: WritePhase = .idle
    /// The command behind the current or most recent write operation.
    @Published var activeWriteCommand: WriteCommand?
    /// The latest structured progress event during a running write.
    /// Nil when idle; updated as NDJSON events arrive from the CLI.
    @Published var writeProgress: ProgressEvent?
    /// Request identity for the in-flight write; renewed on every start
    /// and cancellation so late answers are dropped.
    var writeRequestID = UUID()
    /// The in-flight write task, for cancellation.
    var writeTask: Task<Void, Never>?
    /// The most recent eject refusal (an eject requested while another
    /// operation is in flight, or with no eject runner configured). Kept
    /// separate from `writePhase` so a refusal never clobbers an
    /// in-flight write's phase or request identity.
    @Published private(set) var ejectRefusal: String?

    init(runner: CLIRunning,
         debounceInterval: TimeInterval = 0.5,
         now: @escaping () -> Date = { Date() },
         diagnosticRunner: DiagnosticRunning? = nil,
         writeRunner: WriteRunning? = nil,
         ejectRunner: EjectRunning? = nil) {
        self.runner = runner
        self.debounceInterval = debounceInterval
        self.now = now
        self.diagnosticRunner = diagnosticRunner
        self.writeRunner = writeRunner
        self.ejectRunner = ejectRunner
    }

    /// Builds the production store: bundled CLI runner (or the debug fixture
    /// runner when `--fixture-*` launch arguments are present).
    static func bootstrap() -> AppState {
        #if DEBUG
        let fixtureRunner = FixtureCLIRunner()
        if !fixtureRunner.fixtures.isEmpty {
            // Fixture mode never spawns children: diagnostics come from
            // `--fixture-verify` / `--fixture-history` files, or stay
            // truthfully unavailable.
            return AppState(runner: fixtureRunner,
                            diagnosticRunner: FixtureDiagnosticRunner(),
                            writeRunner: FixtureWriteRunner())
        }
        #endif
        guard let runner = ProcessCLIRunner.bundled() else {
            return AppState(runner: NullCLIRunner())
        }
        // The same bundled binary, through the bounded diagnostic seam.
        let bounded = DiagnosticRunner(executableURL: runner.executableURL)
        return AppState(runner: runner,
                        diagnosticRunner: bounded,
                        writeRunner: bounded,
                        ejectRunner: bounded)
    }

    /// Launch handshake. Must pass before any data surface is populated.
    /// Runs the version child through the bounded read path, so a slow
    /// or wedged CLI can never block the main actor at launch.
    func startIfNeeded() async {
        guard !didStart else { return }
        didStart = true
        do {
            let data = try await runner.runBounded(["version", "--json"]).get()
            cliVersion = try Contract.decodeVersion(data)
            phase = .ready
            await refresh()
            await loadPresets()
        } catch let error as ContractError {
            switch error {
            case let .versionMismatch(expected, received):
                phase = .contractMismatch(expected: expected, received: received)
            default:
                phase = .failed(error.description)
            }
        } catch {
            phase = .failed(String(describing: error))
        }
    }

    /// Fetches detected presets once after the handshake. Presets are
    /// advisory guidance (Gap 9), not part of the refresh cycle — they
    /// change rarely and fetching them on every refresh would add
    /// latency. Failure is non-fatal: the guidance section simply stays
    /// hidden.
    func loadPresets() async {
        guard phase == .ready else { return }
        guard let data = try? await runner.runBounded(["presets", "--json", "--detected"]).get(),
              let report = try? Contract.decodePresets(data) else { return }
        presets = report
    }

    /// Serializes refresh rounds: a request that arrives while a refresh
    /// is in flight queues exactly one trailing round behind it, so a
    /// mount burst mid-refresh collapses into one further status+disks
    /// pass — never a concurrent child and never a dropped request.
    /// The read-modify-write happens without an intervening await on the
    /// main actor, so concurrent callers cannot both read a stale chain.
    private var refreshChain: Task<Void, Never>?

    /// Runs the read-only commands and publishes the decoded read models.
    /// The children run off the main actor under the runner's bounded
    /// deadline; only the @Published updates happen here. Only ever
    /// called after the handshake passed; a failed refresh leaves the
    /// previous snapshot untouched and records the failure in `phase`.
    func refresh() async {
        let previous = refreshChain
        let round = Task { [weak self] in
            await previous?.value
            await self?.performRefresh()
        }
        refreshChain = round
        await round.value
    }

    private func performRefresh() async {
        guard phase == .ready else { return }
        isRefreshing = true
        defer { isRefreshing = false }
        do {
            let statusData = try await runner.runBounded(["status", "--json"]).get()
            let disksData = try await runner.runBounded(["disks", "--json"]).get()
            let status = try Contract.decodeStatus(statusData)
            let disks = try Contract.decodeDisks(disksData)
            self.status = status
            self.disks = disks
            lastChecked = now()
            refreshCount += 1
            // A refresh never runs diagnostics; it only reconciles their
            // store against the new snapshot.
            reconcileDiagnostics(against: status)
        } catch let error as ContractError {
            if case let .versionMismatch(expected, received) = error {
                phase = .contractMismatch(expected: expected, received: received)
            } else {
                phase = .failed(error.description)
            }
        } catch {
            phase = .failed(String(describing: error))
        }
    }

    /// Debounced refresh request: repeated mount events inside the debounce
    /// window collapse into exactly one refresh.
    func requestRefresh() {
        guard phase == .ready else { return }
        debounceTask?.cancel()
        debounceTask = Task { [weak self] in
            guard let self else { return }
            try? await Task.sleep(nanoseconds: UInt64(self.debounceInterval * 1_000_000_000))
            guard !Task.isCancelled else { return }
            await self.refresh()
        }
    }

    /// Recovery path after a contract mismatch or CLI failure: rerun the
    /// handshake (e.g. after the user fixed a CLI path override).
    func retryHandshake() async {
        phase = .handshaking
        didStart = false
        debounceTask?.cancel()
        await startIfNeeded()
    }

    /// Any broken link that deserves the user's attention.
    var needsAttention: Bool {
        (status?.summary.brokenCount ?? 0) > 0
    }

    /// Ejects an external disk via `diskutil eject`, run through the same
    /// bounded, cancellable child machinery as the write operations.
    /// Runs asynchronously and refreshes status afterward. Failures are
    /// surfaced as a write failure so the error banner can show them.
    ///
    /// An eject is REFUSED while another write operation is in flight:
    /// two mutating children must never run concurrently, and starting an
    /// eject must never overwrite the in-flight write's request identity
    /// (its result would be silently dropped by the identity guard). The
    /// refusal is recorded in `ejectRefusal`, leaving the running write
    /// completely untouched.
    func ejectDisk(mountPoint: String, name: String) {
        guard phase == .ready else { return }
        guard writePhase != .running else {
            ejectRefusal = "Cannot eject \(name) while another operation is still running. Wait for it to finish, then eject again."
            return
        }
        guard let ejectRunner else {
            ejectRefusal = "Eject is unavailable: no bounded eject runner is configured."
            return
        }
        ejectRefusal = nil
        writePhase = .running
        activeWriteCommand = nil
        writeProgress = nil
        writeRequestID = UUID()
        let requestID = writeRequestID
        writeTask = Task { [weak self] in
            let result = await ejectRunner.eject(mountPoint: mountPoint)
            guard !Task.isCancelled else { return }
            await MainActor.run { [weak self] in
                guard let self, self.writeRequestID == requestID else { return }
                switch result {
                case let .captured(capture):
                    if capture.exitStatus == 0 {
                        self.writePhase = .idle
                        // The refresh runs off the main actor; fire and
                        // forget — the read models update when it lands.
                        Task { await self.refresh() }
                    } else {
                        let message = String(decoding: capture.stderr, as: UTF8.self)
                            .trimmingCharacters(in: .whitespacesAndNewlines)
                        self.writePhase = .failed(.refused(
                            "Failed to eject \(name): \(message.isEmpty ? "diskutil exited \(capture.exitStatus)" : message)"))
                    }
                case let .unavailable(failure):
                    self.writePhase = .failed(.unavailable(failure))
                }
                self.writeTask = nil
                self.activeWriteCommand = nil
            }
        }
    }

    /// Clears a surfaced eject refusal (dismissed banner). A new eject
    /// attempt also clears it.
    func clearEjectRefusal() {
        ejectRefusal = nil
    }

    /// True when nothing is broken but at least one disk is offline.
    var onlySleeping: Bool {
        guard let s = status?.summary else { return false }
        return s.brokenCount == 0 && s.offline > 0
    }

    /// Menu bar glyph: shape changes with state (attention adds a badge);
    /// the system recolors it, so state never rides on color alone here.
    var menuBarSymbol: String {
        needsAttention ? "externaldrive.badge.exclamationmark" : "externaldrive"
    }

    /// What VoiceOver announces for the menu bar extra without opening it.
    var menuBarAccessibilityLabel: String {
        guard let summary = status?.summary else { return "Extmover, status unknown" }
        if summary.brokenCount > 0 {
            return "Extmover, \(summary.brokenCount) broken \(summary.brokenCount == 1 ? "link" : "links")"
        }
        if summary.offline > 0 {
            return "Extmover, all links healthy, \(summary.offline) sleeping \(summary.offline == 1 ? "entry" : "entries")"
        }
        return "Extmover, all \(summary.total) link\(summary.total == 1 ? "" : "s") healthy"
    }

    // MARK: - Entry diagnostics (Manager detail)

    /// True when the diagnostics controls can actually run their child.
    var canRunDiagnostics: Bool {
        phase == .ready && diagnosticRunner != nil
    }

    /// Selects the entry whose diagnostics detail is shown; `nil` collapses
    /// it. Selecting cancels the previous entry's in-flight diagnostics
    /// (their late results are dropped by the generation guards) and loads
    /// the new entry's lifecycle history — a journal read, so it may load
    /// with the selection. Verification and the repair plan are never
    /// started here: each has exactly one entry point, `runVerify(for:)`
    /// and `runRepairPlan(for:)`. A plan earned under an earlier selection
    /// is invalidated: it is a point-in-time read of live disks, and
    /// moving the selection moves the world it described.
    func selectEntry(_ entry: StatusEntry?) {
        guard let entry else {
            if let previous = selectedEntryID {
                cancelDiagnostics(for: previous)
                invalidatePlan(for: previous)
            }
            selectedEntryID = nil
            return
        }
        guard phase == .ready else { return }
        if let previous = selectedEntryID, previous != entry.id {
            cancelDiagnostics(for: previous)
            invalidatePlan(for: previous)
        }
        invalidatePlan(for: entry.id)
        selectedEntryID = entry.id
        if let slot = diagnostics[entry.id], slot.source != entry.source {
            // Same ID naming a different source: identity drift — no
            // result earned for the old source may show under the new.
            cancelDiagnostics(for: entry.id)
            diagnostics[entry.id] = EntryDiagnostics(source: entry.source)
        } else if diagnostics[entry.id] == nil {
            diagnostics[entry.id] = EntryDiagnostics(source: entry.source)
        }
        if case .idle = diagnostics[entry.id]?.history {
            loadHistory(for: entry)
        }
    }

    /// The explicit Verify action: the only code path that can spawn a
    /// verify child, so verification can never ride a refresh or a mount
    /// event. Superseding a running check cancels it; the late result is
    /// dropped by cancellation and the request identity guard in `finishVerify`.
    func runVerify(for entry: StatusEntry) {
        guard canRunDiagnostics, let runner = diagnosticRunner else { return }
        verifyTasks[entry.id]?.cancel()
        verifyTasks[entry.id] = nil
        var slot = ensureSlot(for: entry)
        slot.verifyRequestID = UUID()
        let requestID = slot.verifyRequestID
        slot.verify = .checking
        diagnostics[entry.id] = slot
        let source = entry.source
        let entryID = entry.id
        verifyTasks[entryID] = Task { [weak self] in
            let result = await runner.run(.verify(source: source))
            guard !Task.isCancelled else { return }
            await self?.finishVerify(entryID: entryID, source: source,
                                     requestID: requestID, result: result)
        }
    }

    /// Cancels a running verification and records the explicit cancelled
    /// state — a truthful answer, distinct from "not checked yet".
    func cancelVerify(for entryID: String) {
        verifyTasks[entryID]?.cancel()
        verifyTasks[entryID] = nil
        guard var slot = diagnostics[entryID] else { return }
        slot.verifyRequestID = UUID()
        if case .checking = slot.verify {
            slot.verify = .failed(.unavailable(.cancelled), checkedAt: now())
        }
        diagnostics[entryID] = slot
    }

    /// Re-reads the journal for this entry's source.
    func reloadHistory(for entry: StatusEntry) {
        loadHistory(for: entry)
    }

    /// Cancels a running journal read and records the cancelled state.
    func cancelHistory(for entryID: String) {
        historyTasks[entryID]?.cancel()
        historyTasks[entryID] = nil
        guard var slot = diagnostics[entryID] else { return }
        slot.historyRequestID = UUID()
        if case .loading = slot.history {
            slot.history = .failed(.unavailable(.cancelled), checkedAt: now())
        }
        diagnostics[entryID] = slot
    }

    /// The explicit repair-plan preview: the only code path that can spawn
    /// a `repair --plan` child, so planning can never ride a selection, a
    /// refresh or a mount event. The command is read-only by argv
    /// (`--plan` precedes the source) and its answer is gated on being
    /// this entry's own dry-run plan in `finishRepairPlan`.
    func runRepairPlan(for entry: StatusEntry) {
        guard canRunDiagnostics, let runner = diagnosticRunner else { return }
        planTasks[entry.id]?.cancel()
        planTasks[entry.id] = nil
        var slot = ensureSlot(for: entry)
        slot.planRequestID = UUID()
        let requestID = slot.planRequestID
        slot.plan = .planning
        diagnostics[entry.id] = slot
        let source = entry.source
        let entryID = entry.id
        planTasks[entryID] = Task { [weak self] in
            let result = await runner.run(.repairPlan(source: source))
            guard !Task.isCancelled else { return }
            await self?.finishRepairPlan(entryID: entryID, source: source,
                                         requestID: requestID, result: result)
        }
    }

    /// Cancels a running plan preview and records the explicit cancelled
    /// state — a truthful answer, distinct from "no plan yet".
    func cancelRepairPlan(for entryID: String) {
        planTasks[entryID]?.cancel()
        planTasks[entryID] = nil
        guard var slot = diagnostics[entryID] else { return }
        slot.planRequestID = UUID()
        if case .planning = slot.plan {
            slot.plan = .failed(.unavailable(.cancelled), checkedAt: now())
        }
        diagnostics[entryID] = slot
    }

    /// Selection/refresh policy: a plan is a point-in-time read of live
    /// disks, so once the selection or the snapshot moves, an earned or
    /// in-flight plan is stale — it reverts to idle and its request
    /// identity is retired, dropping any late answer. (Verify and history
    /// keep their earned answers; the plan's world changes underneath it.)
    /// A slot whose plan is already idle is left untouched, so unrelated
    /// refreshes stay invisible to slot equality.
    private func invalidatePlan(for entryID: String) {
        planTasks[entryID]?.cancel()
        planTasks[entryID] = nil
        guard var slot = diagnostics[entryID] else { return }
        if case .idle = slot.plan { return }
        slot.planRequestID = UUID()
        slot.plan = .idle
        diagnostics[entryID] = slot
    }

    private func ensureSlot(for entry: StatusEntry) -> EntryDiagnostics {
        if let slot = diagnostics[entry.id], slot.source == entry.source { return slot }
        cancelDiagnostics(for: entry.id)
        return EntryDiagnostics(source: entry.source)
    }

    private func loadHistory(for entry: StatusEntry) {
        guard canRunDiagnostics, let runner = diagnosticRunner else { return }
        historyTasks[entry.id]?.cancel()
        historyTasks[entry.id] = nil
        var slot = ensureSlot(for: entry)
        slot.historyRequestID = UUID()
        let requestID = slot.historyRequestID
        slot.history = .loading
        diagnostics[entry.id] = slot
        let source = entry.source
        let entryID = entry.id
        historyTasks[entryID] = Task { [weak self] in
            let result = await runner.run(.history(source: source))
            guard !Task.isCancelled else { return }
            await self?.finishHistory(entryID: entryID, source: source,
                                      requestID: requestID, result: result)
        }
    }

    /// Applies a verify answer only while it is still current: same entry,
    /// same source, same request identity. Anything else — a superseded run, a
    /// cancelled run, an entry that was removed or renamed — is dropped.
    private func finishVerify(entryID: String, source: String, requestID: UUID,
                              result: DiagnosticResult) {
        guard var slot = diagnostics[entryID],
              slot.source == source,
              slot.verifyRequestID == requestID else { return }
        switch result {
        case let .captured(capture):
            if let report = try? Contract.decodeVerify(capture.stdout) {
                slot.verify = .completed(VerifyDiagnosis(entryID: entryID, source: source,
                                                         report: report, checkedAt: now()))
            } else {
                slot.verify = .failed(.noEnvelope(exitCode: capture.exitStatus,
                                                  stderr: String(decoding: capture.stderr, as: UTF8.self)),
                                      checkedAt: now())
            }
        case let .unavailable(failure):
            slot.verify = .failed(.unavailable(failure), checkedAt: now())
        }
        diagnostics[entryID] = slot
        verifyTasks[entryID] = nil
    }

    /// Applies a history answer under the same guards as `finishVerify`.
    /// An unreadable journal is a nonzero exit with no envelope at all
    /// (stderr only); zero records is a successful envelope with an empty
    /// events list — the two never blur.
    private func finishHistory(entryID: String, source: String, requestID: UUID,
                               result: DiagnosticResult) {
        guard var slot = diagnostics[entryID],
              slot.source == source,
              slot.historyRequestID == requestID else { return }
        switch result {
        case let .captured(capture):
            if capture.exitStatus == 0, let report = try? Contract.decodeHistory(capture.stdout) {
                slot.history = .loaded(HistoryDiagnosis(entryID: entryID, source: source,
                                                        records: report.events, checkedAt: now()))
            } else {
                slot.history = .failed(.noEnvelope(exitCode: capture.exitStatus,
                                                   stderr: String(decoding: capture.stderr, as: UTF8.self)),
                                       checkedAt: now())
            }
        case let .unavailable(failure):
            slot.history = .failed(.unavailable(failure), checkedAt: now())
        }
        diagnostics[entryID] = slot
        historyTasks[entryID] = nil
    }

    /// Applies a plan answer under the same identity guards as verify and
    /// history, plus the plan's own strict gate: a success is only ever a
    /// readable v1 `repair` envelope, on exit 0, marked `dry_run`, listing
    /// exactly one entry that is this entry (ID and source). Everything
    /// else — another command's payload, a mutating `repair` answer, an
    /// empty or foreign plan — is an explicit refusal or failure, never a
    /// success.
    private func finishRepairPlan(entryID: String, source: String, requestID: UUID,
                                  result: DiagnosticResult) {
        guard var slot = diagnostics[entryID],
              slot.source == source,
              slot.planRequestID == requestID else { return }
        switch result {
        case let .captured(capture):
            if capture.exitStatus != 0 {
                slot.plan = .failed(.noEnvelope(exitCode: capture.exitStatus,
                                                stderr: String(decoding: capture.stderr, as: UTF8.self)),
                                    checkedAt: now())
            } else if let report = try? Contract.decodeRepairPlan(capture.stdout) {
                if !report.dryRun {
                    slot.plan = .refused("the envelope is not marked dry_run", checkedAt: now())
                } else if report.entries.isEmpty {
                    slot.plan = .refused("the plan lists no entries", checkedAt: now())
                } else if report.entries.count > 1 {
                    slot.plan = .refused("the plan lists \(report.entries.count) entries", checkedAt: now())
                } else if report.entries[0].id != entryID || report.entries[0].source != source {
                    slot.plan = .refused("the plan names a different entry", checkedAt: now())
                } else {
                    slot.plan = .completed(RepairPlanDiagnosis(entryID: entryID, source: source,
                                                               entry: report.entries[0],
                                                               checkedAt: now()))
                }
            } else {
                slot.plan = .failed(.noEnvelope(exitCode: capture.exitStatus,
                                                stderr: String(decoding: capture.stderr, as: UTF8.self)),
                                    checkedAt: now())
            }
        case let .unavailable(failure):
            slot.plan = .failed(.unavailable(failure), checkedAt: now())
        }
        diagnostics[entryID] = slot
        planTasks[entryID] = nil
    }

    /// Cancels all in-flight operations of one entry and reverts any
    /// loading phase to idle. Results already earned stay: they are tied
    /// to the entry identity, so toggling back shows them again. (A plan's
    /// earned answer is retracted separately, by `invalidatePlan`.)
    private func cancelDiagnostics(for entryID: String) {
        verifyTasks[entryID]?.cancel()
        verifyTasks[entryID] = nil
        historyTasks[entryID]?.cancel()
        historyTasks[entryID] = nil
        planTasks[entryID]?.cancel()
        planTasks[entryID] = nil
        guard var slot = diagnostics[entryID] else { return }
        slot.verifyRequestID = UUID()
        slot.historyRequestID = UUID()
        if case .checking = slot.verify { slot.verify = .idle }
        if case .loading = slot.history { slot.history = .idle }
        if case .planning = slot.plan {
            slot.planRequestID = UUID()
            slot.plan = .idle
        }
        diagnostics[entryID] = slot
    }

    /// Snapshot reconciliation after a refresh — never spawns anything. A
    /// selected entry that disappeared clears the selection (cancelling
    /// its in-flight work); slots the snapshot no longer knows are pruned
    /// with their in-flight work cancelled, so the store stays bounded by
    /// the snapshot and a removed entry can never surface a late answer.
    private func reconcileDiagnostics(against report: StatusReport) {
        if let selected = selectedEntryID {
            if let entry = report.entries.first(where: { $0.id == selected }) {
                if let slot = diagnostics[selected], slot.source != entry.source {
                    cancelDiagnostics(for: selected)
                    diagnostics[selected] = EntryDiagnostics(source: entry.source)
                }
            } else {
                selectEntry(nil)
            }
        }
        let live = Set(report.entries.map(\.id))
        for stale in diagnostics.keys where !live.contains(stale) {
            cancelDiagnostics(for: stale)
            diagnostics[stale] = nil
        }
        // The snapshot moved: every plan still in the store is stale.
        for id in Array(diagnostics.keys) {
            invalidatePlan(for: id)
        }
    }
}

// MARK: - Entry diagnostics read models

/// Read-only diagnostics seam for the Manager detail: exactly the two
/// allowlisted commands of the bounded runner, nothing else. AppState is
/// the only consumer in the app.
protocol DiagnosticRunning {
    func run(_ command: DiagnosticCommand) async -> DiagnosticResult
    /// Progress-carrying variant: structured events stream mid-run (the
    /// `presets --sizes` survey reports per-candidate measurement
    /// progress). Runners that cannot stream progress use the default,
    /// which simply runs the command without events.
    func run(_ command: DiagnosticCommand,
             onProgress: @escaping (ProgressEvent) -> Void) async -> DiagnosticResult
}

extension DiagnosticRunning {
    func run(_ command: DiagnosticCommand,
             onProgress: @escaping (ProgressEvent) -> Void) async -> DiagnosticResult {
        await run(command)
    }
}

/// The production diagnostics child is the same bundled CLI the status
/// runner uses, through the bounded `DiagnosticRunner` seam.
extension DiagnosticRunner: DiagnosticRunning {}

/// A finished verify, bound to the identity it was asked about. `checkedAt`
/// is the app's clock when the answer arrived — the evidence stamp shown
/// beside every verdict.
struct VerifyDiagnosis: Equatable {
    let entryID: String
    let source: String
    let report: VerifyReport
    let checkedAt: Date
}

/// A finished journal read, bound the same way. `records` is the CLI's own
/// order for this source (oldest first, journal append order), never
/// re-sorted or filled in.
struct HistoryDiagnosis: Equatable {
    let entryID: String
    let source: String
    let records: [JournalRecord]
    let checkedAt: Date
}

/// A finished repair-plan preview, bound to the identity it was asked
/// about. `entry` is the CLI's single filtered read model for this source,
/// carried verbatim — the app renders it and nothing else.
struct RepairPlanDiagnosis: Equatable {
    let entryID: String
    let source: String
    let entry: RepairPlanEntry
    let checkedAt: Date
}

/// Why a diagnostic has no decodable answer. `noEnvelope` covers a child
/// that ran but produced no v1 envelope (the unreadable-journal case:
/// nonzero exit, stderr only — and a malformed claimed success);
/// `unavailable` covers the bounded runner's explicit non-answers.
enum DiagnosticFailure: Equatable {
    case unavailable(DiagnosticUnavailable)
    case noEnvelope(exitCode: Int32, stderr: String)
}

enum VerifyPhase: Equatable {
    case idle
    case checking
    case completed(VerifyDiagnosis)
    case failed(DiagnosticFailure, checkedAt: Date)
}

enum HistoryPhase: Equatable {
    case idle
    case loading
    case loaded(HistoryDiagnosis)
    case failed(DiagnosticFailure, checkedAt: Date)
}

/// One repair-plan preview's lifecycle. `refused` is its own explicit
/// state: the CLI produced a readable `repair` envelope that is not this
/// entry's dry-run plan (another command's payload shape with the right
/// cmd, a mutating answer, an empty or foreign plan) — that is never a
/// success, and never blurred with a decode failure.
enum PlanPhase: Equatable {
    case idle
    case planning
    case completed(RepairPlanDiagnosis)
    case refused(String, checkedAt: Date)
    case failed(DiagnosticFailure, checkedAt: Date)
}

/// One entry's diagnostic read state. The source rides along as part of
/// the identity: a finishing result applies only while the entry still
/// names the source it was asked about. Request identities are renewed on
/// every operation and invalidation, and never reused when a slot is rebuilt.
/// This prevents old replies matching a removed/readded or renamed-back entry.
struct EntryDiagnostics: Equatable {
    let source: String
    var verify: VerifyPhase = .idle
    var history: HistoryPhase = .idle
    var plan: PlanPhase = .idle
    var verifyRequestID = UUID()
    var historyRequestID = UUID()
    var planRequestID = UUID()
}

#if DEBUG
/// DEBUG-only diagnostics runner serving golden fixture files from launch
/// arguments (`--fixture-verify <file> --fixture-history <file>
/// --fixture-plan <file> --fixture-presets <file> --fixture-analyze <file>`):
/// the detail UI can be exercised and captured
/// without spawning any child and without touching a real registry. The
/// file's bytes come back as a captured exit-0 stdout — the identical
/// decode path as production.
struct FixtureDiagnosticRunner: DiagnosticRunning {
    let fixtures: [String: URL]

    init(arguments: [String] = ProcessInfo.processInfo.arguments) {
        var map: [String: URL] = [:]
        for command in ["verify", "history", "plan", "presets", "analyze"] {
            guard let i = arguments.firstIndex(of: "--fixture-\(command)"), i + 1 < arguments.count else { continue }
            map[command] = URL(fileURLWithPath: arguments[i + 1])
        }
        fixtures = map
    }

    func run(_ command: DiagnosticCommand) async -> DiagnosticResult {
        let key: String
        switch command {
        case .verify: key = "verify"
        case .history: key = "history"
        case .repairPlan: key = "plan"
        case .analyze: key = "analyze"
        case .historyAll: key = "history"
        case .presetsWithSizes: key = "presets"
        }
        guard let url = fixtures[key] else {
            return .unavailable(.launchFailed(
                path: "(no --fixture-\(key) file configured)",
                reason: "fixture mode never spawns the CLI"))
        }
        do {
            return .captured(DiagnosticCapture(stdout: try Data(contentsOf: url),
                                               stderr: Data(), exitStatus: 0))
        } catch {
            return .unavailable(.launchFailed(path: url.path, reason: String(describing: error)))
        }
    }
}
#endif

/// Runner used only when the bundled CLI is missing entirely; every call
/// fails closed with `binaryNotFound` so the UI can show the reason.
struct NullCLIRunner: CLIRunning {
    let missingPath: String = {
        if let resources = Bundle.main.resourceURL {
            return resources.appendingPathComponent("cli/extmover").path
        }
        return "(bundled CLI path unknown)"
    }()

    func run(_ args: [String]) throws -> Data {
        throw ContractError.binaryNotFound(path: missingPath)
    }
}
