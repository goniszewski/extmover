import SwiftUI

/// Compact diagnostics detail for the selected entry: an explicit Verify
/// action (the app's only path to a verify child, never automatic) and the
/// entry's lifecycle history (a read-only journal read that loads with the
/// selection). Every state shown is what the bounded runner actually
/// returned — a missing manifest is unverifiable with the CLI's own
/// guidance verbatim, never an in-app baseline button.
struct ManagerDiagnosticsView: View {
    let entry: StatusEntry
    @EnvironmentObject private var app: AppState
    @Environment(\.accessibilityReduceMotion) private var reduceMotion

    var body: some View {
        VStack(alignment: .leading, spacing: 12) {
            verifySection
            Divider()
            planSection
            Divider()
            historySection
        }
        .padding(10)
        .background(.quinary, in: RoundedRectangle(cornerRadius: 8))
        .accessibilityElement(children: .contain)
        .accessibilityLabel("Diagnostics for \(entry.sourceName)")
    }

    // MARK: Verification

    private var verifySection: some View {
        let facts = verifyFacts
        return VStack(alignment: .leading, spacing: 6) {
            HStack {
                Text("Verification").font(.caption).fontWeight(.semibold).foregroundStyle(.secondary)
                Spacer()
                LastCheckedLabel(date: facts.checkedAt, isRefreshing: facts.isRunning)
            }
            HStack(spacing: 6) {
                Image(systemName: facts.symbol)
                Text(facts.headline).font(.callout).fontWeight(.medium)
            }
            .foregroundStyle(facts.tint)
            .accessibilityElement(children: .ignore)
            .accessibilityLabel(facts.accessibilitySummary)

            // The card's reading order: the verdict above, then the detail
            // that justifies it, then the CLI's safe next command — and only
            // after all three the secondary metadata.
            ForEach(facts.primaryLines, id: \.self) { line in
                Text(line).font(.caption).foregroundStyle(.secondary).textSelection(.enabled)
                    .accessibilityElement(children: .ignore)
                    .accessibilityLabel(line)
            }
            if let guidance = facts.guidance {
                // The CLI's own hint, verbatim: the write stays in the CLI.
                Label {
                    Text(guidance).font(.caption).textSelection(.enabled)
                } icon: {
                    Image(systemName: "terminal")
                }
                .foregroundStyle(.secondary)
                .accessibilityElement(children: .ignore)
                .accessibilityLabel("CLI guidance: \(guidance)")
            }
            ForEach(facts.secondaryLines, id: \.self) { line in
                Text(line).font(.caption).foregroundStyle(.tertiary).textSelection(.enabled)
                    .accessibilityElement(children: .ignore)
                    .accessibilityLabel(line)
            }

            HStack(spacing: 8) {
                if facts.isRunning {
                    if !reduceMotion {
                        ProgressView().controlSize(.small).accessibilityHidden(true)
                    }
                    Button("Cancel") { app.cancelVerify(for: entry.id) }
                        .controlSize(.small)
                        .accessibilityLabel("Cancel verification")
                } else {
                    Button("Verify against manifest") { app.runVerify(for: entry) }
                        .controlSize(.small)
                        .disabled(!app.canRunDiagnostics)
                        .keyboardShortcut("v", modifiers: [.command, .shift])
                        .help("Runs `extmover verify <source> --json` once, now. Never automatic.")
                }
            }
        }
    }

    private var verifyFacts: VerifyFacts {
        guard let slot = app.diagnostics[entry.id] else { return VerifyFacts(entry: entry) }
        switch slot.verify {
        case .idle:
            return VerifyFacts(entry: entry)
        case .checking:
            return VerifyFacts(entry: entry, running: true)
        case .completed(let diagnosis):
            return VerifyFacts(entry: entry, diagnosis: diagnosis)
        case .failed(let failure, let at):
            return VerifyFacts(entry: entry, failure: failure, checkedAt: at)
        }
    }

    // MARK: Repair plan preview

    /// The selected entry's `repair --plan` read model, on explicit demand
    /// only. Every state shown is what the bounded runner returned and the
    /// strict decode gate admitted; the CLI's apply command appears as
    /// text guidance only, never as a control — nothing here can mutate.
    private var planSection: some View {
        let facts = planFacts
        return VStack(alignment: .leading, spacing: 6) {
            HStack {
                Text("Repair plan").font(.caption).fontWeight(.semibold).foregroundStyle(.secondary)
                Spacer()
                LastCheckedLabel(date: facts.checkedAt, isRefreshing: facts.isRunning)
            }
            HStack(spacing: 6) {
                Image(systemName: facts.symbol)
                Text(facts.headline).font(.callout).fontWeight(.medium)
            }
            .foregroundStyle(facts.tint)
            .accessibilityElement(children: .ignore)
            .accessibilityLabel(facts.accessibilitySummary)

            // The card's reading order: the verdict above, then the exact
            // proposed actions (paths, byte counts, refusal reasons) and
            // residue that justify it, then the CLI's apply command as
            // text — and only after all three the secondary metadata.
            ForEach(facts.primaryLines, id: \.self) { line in
                Text(line).font(.caption).foregroundStyle(.secondary).textSelection(.enabled)
                    .accessibilityElement(children: .ignore)
                    .accessibilityLabel(line)
            }
            if let guidance = facts.guidance {
                // The write stays in the CLI: this names the command, it
                // never performs it.
                Label {
                    Text(guidance).font(.caption).textSelection(.enabled)
                } icon: {
                    Image(systemName: "terminal")
                }
                .foregroundStyle(.secondary)
                .accessibilityElement(children: .ignore)
                .accessibilityLabel("CLI guidance: \(guidance)")
            }
            ForEach(facts.secondaryLines, id: \.self) { line in
                Text(line).font(.caption).foregroundStyle(.tertiary).textSelection(.enabled)
                    .accessibilityElement(children: .ignore)
                    .accessibilityLabel(line)
            }

            HStack(spacing: 8) {
                if facts.isRunning {
                    if !reduceMotion {
                        ProgressView().controlSize(.small).accessibilityHidden(true)
                    }
                    Button("Cancel") { app.cancelRepairPlan(for: entry.id) }
                        .controlSize(.small)
                        .accessibilityLabel("Cancel repair plan preview")
                } else {
                    Button("Preview repair plan") { app.runRepairPlan(for: entry) }
                        .controlSize(.small)
                        .disabled(!app.canRunDiagnostics)
                        .keyboardShortcut("p", modifiers: [.command, .shift])
                        .help("Runs `extmover repair --plan <source> --json` once, now. Read-only: nothing is applied.")
                }
            }
        }
    }

    private var planFacts: RepairPlanFacts {
        guard let slot = app.diagnostics[entry.id] else { return RepairPlanFacts(entry: entry) }
        switch slot.plan {
        case .idle:
            return RepairPlanFacts(entry: entry)
        case .planning:
            return RepairPlanFacts(entry: entry, running: true)
        case .completed(let diagnosis):
            return RepairPlanFacts(entry: entry, diagnosis: diagnosis)
        case .refused(let reason, let at):
            return RepairPlanFacts(entry: entry, refused: reason, checkedAt: at)
        case .failed(let failure, let at):
            return RepairPlanFacts(entry: entry, failure: failure, checkedAt: at)
        }
    }

    // MARK: Lifecycle history

    private var historySection: some View {
        let facts = historyFacts
        return VStack(alignment: .leading, spacing: 6) {
            HStack {
                Text("Lifecycle history").font(.caption).fontWeight(.semibold).foregroundStyle(.secondary)
                Text("journal order, oldest first").font(.caption2).foregroundStyle(.tertiary)
                Spacer()
                if !facts.isRunning {
                    Button {
                        app.reloadHistory(for: entry)
                    } label: {
                        Label("Reload", systemImage: "arrow.clockwise").labelStyle(.titleAndIcon)
                    }
                    .controlSize(.small)
                    .disabled(!app.canRunDiagnostics)
                    .help("Re-reads the journal for this source.")
                    .accessibilityLabel("Reload lifecycle history")
                }
            }
            Text(entry.source)
                .font(.caption2)
                .foregroundStyle(.secondary)
                .textSelection(.enabled)
                .lineLimit(2)
                .truncationMode(.middle)
                .accessibilityLabel("History source \(entry.source)")

            if facts.isRunning {
                HStack(spacing: 8) {
                    if reduceMotion {
                        Text("Reading journal…").font(.caption).foregroundStyle(.secondary)
                    } else {
                        ProgressView().controlSize(.small).accessibilityHidden(true)
                    }
                    Button("Cancel") { app.cancelHistory(for: entry.id) }
                        .controlSize(.small)
                        .accessibilityLabel("Cancel history load")
                }
            } else if let failureText = facts.failureText {
                Label(failureText, systemImage: "exclamationmark.triangle")
                    .font(.caption)
                    .foregroundStyle(.secondary)
            } else if let emptyText = facts.emptyText {
                Text(emptyText).font(.caption).foregroundStyle(.secondary)
            } else {
                ForEach(Array(facts.rows.enumerated()), id: \.offset) { _, row in
                    let stamp = row.at.formatted(date: .abbreviated, time: .shortened)
                    HStack {
                        Text(row.event).font(.caption).fontWeight(.medium)
                        Spacer()
                        Text(stamp).font(.caption).foregroundStyle(.secondary)
                    }
                    .accessibilityElement(children: .ignore)
                    .accessibilityLabel("\(row.event) at \(stamp)")
                }
                if facts.olderNotShown > 0 {
                    Text("… plus \(facts.olderNotShown) older record\(facts.olderNotShown == 1 ? "" : "s") not shown")
                        .font(.caption2)
                        .foregroundStyle(.tertiary)
                }
            }
        }
    }

    private var historyFacts: HistoryFacts {
        guard let slot = app.diagnostics[entry.id] else { return .idle() }
        switch slot.history {
        case .idle:
            return .idle()
        case .loading:
            return .running()
        case .loaded(let diagnosis):
            // An empty journal is its own state, not an absence.
            return diagnosis.records.isEmpty ? .empty(checkedAt: diagnosis.checkedAt) : .loaded(diagnosis)
        case .failed(let failure, let at):
            return .failed(failure, checkedAt: at)
        }
    }
}

// MARK: - Presentation facts (pure, fixture-testable)

/// Shared truthful wording for the bounded runner's explicit non-answers.
enum DiagnosticFailureText {
    /// One detail line naming exactly why there is no decodable answer.
    static func detail(_ failure: DiagnosticFailure) -> String {
        switch failure {
        case .unavailable(.cancelled):
            return "The check was cancelled; the CLI child was terminated."
        case .unavailable(.timedOut):
            return "The bounded runner stopped the CLI at its deadline."
        case .unavailable(.outputOverflow(let limit)):
            return "Output passed the \(limit)-byte per-stream cap, so nothing is shown."
        case let .unavailable(.launchFailed(path, reason)):
            return "\(path): \(reason)"
        case .unavailable(.refusedSource(let source)):
            return "“\(source)” could not be passed as a safe argument."
        case let .noEnvelope(code, stderr):
            let message = stderr.trimmingCharacters(in: .whitespacesAndNewlines)
            if code != 0 {
                return message.isEmpty ? "The CLI exited \(code) with no readable answer." : message
            }
            return "The CLI's answer was not a readable v1 envelope."
        }
    }
}

/// Bounded, truthful presentation facts for one verify phase, laid out in
/// the card's reading order: the verdict, then the primary detail that
/// justifies it (differences, refusal and failure reasons, the match
/// count), then the CLI's safe next command, and only after those the
/// secondary metadata (snapshot context, comparison timestamps). Built from
/// the decoded envelope and the snapshot entry only — nothing is inferred
/// beyond them, and no state here offers a file-mutation control.
struct VerifyFacts: Equatable {
    static let lineLimit = 8

    var headline: String
    var symbol: String
    var tint: Color
    /// Verdict-adjacent detail: what was found, or why there is no answer.
    /// A drift list is bounded by `lineLimit`.
    var primaryLines: [String] = []
    /// Guidance shown verbatim — always a CLI command, never an in-app
    /// action. Rendered after the primary detail, before the metadata.
    var guidance: String?
    /// Secondary metadata; never rendered above the verdict, the
    /// differences, or a next command.
    var secondaryLines: [String] = []
    var checkedAt: Date?
    var isRunning = false

    init(entry: StatusEntry) {
        headline = "Not verified yet"
        symbol = "circle.dashed"
        tint = .secondary
        secondaryLines = Self.contextLines(for: entry)
    }

    init(entry: StatusEntry, running: Bool) {
        headline = "Checking against the stored manifest…"
        symbol = "clock"
        tint = .secondary
        secondaryLines = Self.contextLines(for: entry)
        isRunning = running
    }

    init(entry: StatusEntry, diagnosis: VerifyDiagnosis) {
        checkedAt = diagnosis.checkedAt
        switch diagnosis.report.outcome {
        case .match:
            headline = "Matches stored manifest"
            symbol = "checkmark.seal.fill"
            tint = DesignSystem.success
            let n = diagnosis.report.filesMatched
            primaryLines = ["\(n) file\(n == 1 ? "" : "s") matched."]
            if let written = diagnosis.report.manifestWrittenAt {
                secondaryLines.append("Compared against the manifest written \(written.formatted(date: .abbreviated, time: .shortened)).")
            }
        case .differences:
            headline = "Drift detected (verify exit 1)"
            symbol = "exclamationmark.triangle.fill"
            tint = DesignSystem.warning
            primaryLines = Self.bounded(Self.differenceLines(diagnosis.report))
        case .unverifiable:
            headline = "Unverifiable"
            symbol = "questionmark.circle"
            tint = .secondary
            primaryLines = ["Nothing was compared."]
            // The CLI's error carries the --baseline hint; it is shown
            // verbatim and never turned into a button.
            guidance = diagnosis.report.error
        case .failed:
            headline = "Verification failed"
            symbol = "xmark.circle.fill"
            tint = DesignSystem.danger
            primaryLines = [diagnosis.report.error ?? "The CLI reported a failure without a reason."]
        }
        secondaryLines += Self.contextLines(for: entry)
    }

    init(entry: StatusEntry, failure: DiagnosticFailure, checkedAt: Date) {
        self.checkedAt = checkedAt
        switch failure {
        case .unavailable(.cancelled):
            headline = "Cancelled"
            symbol = "slash.circle"
            tint = .secondary
        case .unavailable(.timedOut):
            headline = "Verification timed out"
            symbol = "clock"
            tint = DesignSystem.danger
        case .unavailable(.outputOverflow):
            headline = "Verification output too large"
            symbol = "exclamationmark.triangle.fill"
            tint = DesignSystem.danger
        case .unavailable(.launchFailed):
            headline = "Could not run the bundled CLI"
            symbol = "xmark.shield.fill"
            tint = DesignSystem.danger
        case .unavailable(.refusedSource):
            headline = "Source refused"
            symbol = "xmark.shield.fill"
            tint = DesignSystem.danger
        case .noEnvelope(let code, _) where code == 0:
            headline = "Unreadable answer"
            symbol = "doc.text.magnifyingglass"
            tint = DesignSystem.danger
        case .noEnvelope(let code, _):
            headline = "Verification failed (exit \(code))"
            symbol = "xmark.circle.fill"
            tint = DesignSystem.danger
        }
        primaryLines = [DiagnosticFailureText.detail(failure)]
        secondaryLines = Self.contextLines(for: entry)
    }

    var accessibilitySummary: String {
        var summary = "Verification: \(headline)"
        if let checkedAt {
            summary += ", checked " + checkedAt.formatted(.relative(presentation: .named))
        }
        let detailCount = primaryLines.count + secondaryLines.count
        if detailCount > 0 {
            summary += ", \(detailCount) detail line\(detailCount == 1 ? "" : "s")"
        }
        return summary
    }

    /// Snapshot-sourced context only: an unmounted disk is named before
    /// anything runs, so the later CLI answer never surprises. Secondary:
    /// rendered after the verdict, the differences and any next command.
    static func contextLines(for entry: StatusEntry) -> [String] {
        entry.diskMounted
            ? []
            : ["Disk “\(entry.diskName)” is not mounted; the CLI will report what it can see."]
    }

    /// The CLI's drift lists verbatim (its reasons quote nothing but
    /// metadata), as compact lines.
    static func differenceLines(_ report: VerifyReport) -> [String] {
        var lines: [String] = []
        for node in report.changed {
            lines.append("changed · \(node.path)")
            lines.append(contentsOf: node.details.map { "  \($0)" })
        }
        lines.append(contentsOf: report.missing.map { "missing · \($0)" })
        lines.append(contentsOf: report.unexpected.map { "unexpected · \($0)" })
        return lines
    }

    /// Keeps the primary detail compact: past the cap the rest collapses
    /// into one truthful count. The count line stays primary — metadata
    /// never takes a difference's slot.
    static func bounded(_ lines: [String], limit: Int = VerifyFacts.lineLimit) -> [String] {
        guard lines.count > limit else { return lines }
        let hidden = lines.count - limit
        return Array(lines.prefix(limit))
            + ["… and \(hidden) more detail line\(hidden == 1 ? "" : "s") not shown"]
    }
}

/// Bounded, truthful presentation facts for one repair-plan phase: the
/// decoded verdict first, then the exact offered actions (paths, byte
/// counts, refusal reasons) and interrupted-operation residue that justify
/// it, then the CLI's apply command as text — and only after those the
/// secondary metadata (warnings, last journal event, snapshot context).
/// Built from the decoded plan entry and the snapshot entry only; an
/// unrecognized state from a newer CLI is named verbatim instead of
/// translated, and no state here offers a mutation control.
struct RepairPlanFacts: Equatable {
    var headline: String
    var symbol: String
    var tint: Color
    /// Verdict-adjacent detail: what the plan offers or refuses, and why.
    /// Bounded like the verify drift list.
    var primaryLines: [String] = []
    /// The CLI's apply command, shown as text — only when the decoded plan
    /// actually offers recreate-link in a state this app understands.
    var guidance: String?
    /// Secondary metadata; never rendered above the verdict, the actions
    /// or the guidance.
    var secondaryLines: [String] = []
    var checkedAt: Date?
    var isRunning = false

    init(entry: StatusEntry) {
        headline = "No repair plan yet"
        symbol = "circle.dashed"
        tint = .secondary
        secondaryLines = VerifyFacts.contextLines(for: entry)
    }

    init(entry: StatusEntry, running: Bool) {
        headline = "Reading the repair plan…"
        symbol = "clock"
        tint = .secondary
        secondaryLines = VerifyFacts.contextLines(for: entry)
        isRunning = running
    }

    init(entry: StatusEntry, diagnosis: RepairPlanDiagnosis) {
        checkedAt = diagnosis.checkedAt
        let plan = diagnosis.entry
        switch plan.state {
        case "healthy":
            headline = "Healthy"
            symbol = "checkmark.seal.fill"
            tint = DesignSystem.success
        case "offline":
            headline = "Offline"
            symbol = "circle.dashed"
            tint = .secondary
        case "link-broken":
            headline = "Link broken"
            symbol = "link.badge.plus"
            tint = DesignSystem.warning
        case "destination-missing":
            headline = "Destination missing"
            symbol = "exclamationmark.triangle.fill"
            tint = DesignSystem.warning
        case "ambiguous":
            headline = "Ambiguous"
            symbol = "exclamationmark.triangle.fill"
            tint = DesignSystem.danger
        default:
            headline = "Unrecognized repair state “\(plan.state)” (newer CLI?)"
            symbol = "questionmark.circle"
            tint = .secondary
        }
        primaryLines = VerifyFacts.bounded(Self.actionLines(plan))
        // The apply path stays in the CLI: text, and only for a relink the
        // plan itself offers in a state this app understands.
        if plan.state == "link-broken" || plan.state == "destination-missing",
           let relink = plan.actions.first(where: { $0.action == "recreate-link" }),
           relink.available, let source = relink.paths.first {
            guidance = "extmover repair \(source)"
        }
        secondaryLines += Self.contextLines(plan) + VerifyFacts.contextLines(for: entry)
    }

    init(entry: StatusEntry, refused reason: String, checkedAt: Date) {
        self.checkedAt = checkedAt
        headline = "Not this entry's plan"
        symbol = "xmark.circle"
        tint = DesignSystem.danger
        primaryLines = [reason]
        secondaryLines = VerifyFacts.contextLines(for: entry)
    }

    init(entry: StatusEntry, failure: DiagnosticFailure, checkedAt: Date) {
        self.checkedAt = checkedAt
        switch failure {
        case .unavailable(.cancelled):
            headline = "Cancelled"
            symbol = "slash.circle"
            tint = .secondary
        case .unavailable(.timedOut):
            headline = "Repair plan timed out"
            symbol = "clock"
            tint = DesignSystem.danger
        case .unavailable(.outputOverflow):
            headline = "Repair plan output too large"
            symbol = "exclamationmark.triangle.fill"
            tint = DesignSystem.danger
        case .unavailable(.launchFailed):
            headline = "Could not run the bundled CLI"
            symbol = "xmark.shield.fill"
            tint = DesignSystem.danger
        case .unavailable(.refusedSource):
            headline = "Source refused"
            symbol = "xmark.shield.fill"
            tint = DesignSystem.danger
        case .noEnvelope(let code, _) where code == 0:
            headline = "Unreadable answer"
            symbol = "doc.text.magnifyingglass"
            tint = DesignSystem.danger
        case .noEnvelope(let code, _):
            headline = "Repair plan failed (exit \(code))"
            symbol = "xmark.circle.fill"
            tint = DesignSystem.danger
        }
        primaryLines = [DiagnosticFailureText.detail(failure)]
        secondaryLines = VerifyFacts.contextLines(for: entry)
    }

    var accessibilitySummary: String {
        var summary = "Repair plan: \(headline)"
        if let checkedAt {
            summary += ", checked " + checkedAt.formatted(.relative(presentation: .named))
        }
        let detailCount = primaryLines.count + secondaryLines.count
        if detailCount > 0 {
            summary += ", \(detailCount) detail line\(detailCount == 1 ? "" : "s")"
        }
        return summary
    }

    /// The plan's own action list verbatim: the offered relink with its
    /// exact source and proposed destination, the copy-back with its byte
    /// count, reveal's exact paths, and every refusal reason the CLI
    /// supplied — plus interrupted-operation residue with exact paths and
    /// sizes. Unknown action kinds render verbatim, never translated.
    static func actionLines(_ plan: RepairPlanEntry) -> [String] {
        var lines: [String] = []
        for action in plan.actions {
            switch action.action {
            case "recreate-link":
                if action.available, action.paths.count >= 2 {
                    lines.append("recreate-link · \(action.paths[0]) -> \(action.paths[1])")
                    if let note = action.note { lines.append("  \(note)") }
                } else {
                    lines.append("recreate-link unavailable: \(action.reason ?? "no reason given")")
                }
            case "restore-source":
                if action.available, action.paths.count >= 2 {
                    lines.append("restore-source · \(action.paths[0]) -> \(action.paths[1]) (\(action.bytes) bytes to copy back)")
                } else {
                    lines.append("restore-source unavailable: \(action.reason ?? "no reason given")")
                }
            case "reveal":
                var line = "reveal · source \(action.paths.first ?? "?")"
                if action.paths.count == 3 { line += ", link \(action.paths[1])" }
                if let last = action.paths.last { line += ", external \(last)" }
                lines.append(line)
            default:
                if action.available {
                    lines.append("\(action.action) · \(action.paths.joined(separator: " -> "))")
                } else {
                    lines.append("\(action.action) unavailable: \(action.reason ?? "no reason given")")
                }
            }
        }
        for item in plan.residue {
            lines.append("residue \(item.kind) · \(item.path) (\(item.bytes) bytes)")
            if let note = item.note { lines.append("  \(note)") }
        }
        return lines
    }

    /// The plan's own secondary metadata: warnings verbatim and the cited
    /// last journal event.
    static func contextLines(_ plan: RepairPlanEntry) -> [String] {
        var lines = plan.warningTexts
        if let last = plan.lastEvent {
            lines.append("Last journal event: \(last.event) · \(last.at.formatted(date: .abbreviated, time: .shortened))")
        }
        return lines
    }
}

/// Bounded presentation facts for one history phase — pure, so fixture
/// tests can pin labels and ordering without rendering a view.
struct HistoryFacts: Equatable {
    struct Row: Equatable {
        let event: String
        let at: Date
    }

    /// The bounded presentation: only the most recent records render.
    static let rowLimit = 8

    var isRunning = false
    var rows: [Row] = []
    /// Records older than the shown window (rows keep journal order; the
    /// omitted ones are the oldest).
    var olderNotShown = 0
    var emptyText: String?
    var failureText: String?
    var checkedAt: Date?

    static func idle() -> HistoryFacts {
        HistoryFacts(emptyText: "Not read yet.")
    }

    static func running() -> HistoryFacts {
        HistoryFacts(isRunning: true)
    }

    static func loaded(_ diagnosis: HistoryDiagnosis) -> HistoryFacts {
        let shown = diagnosis.records.suffix(rowLimit)
        return HistoryFacts(
            rows: shown.map { Row(event: $0.event, at: $0.at) },
            olderNotShown: diagnosis.records.count - shown.count,
            checkedAt: diagnosis.checkedAt)
    }

    static func empty(checkedAt: Date) -> HistoryFacts {
        HistoryFacts(emptyText: "No lifecycle records for this source.", checkedAt: checkedAt)
    }

    static func failed(_ failure: DiagnosticFailure, checkedAt: Date) -> HistoryFacts {
        HistoryFacts(failureText: failureText(failure), checkedAt: checkedAt)
    }

    static func failureText(_ failure: DiagnosticFailure) -> String {
        switch failure {
        case let .noEnvelope(code, stderr):
            let message = stderr.trimmingCharacters(in: .whitespacesAndNewlines)
            if code != 0 {
                return message.isEmpty
                    ? "The journal could not be read (exit \(code))."
                    : "The journal could not be read (exit \(code)): \(message)"
            }
            return "The journal answer was not a readable v1 envelope."
        case .unavailable(.cancelled):
            return "History load cancelled."
        case .unavailable(.timedOut):
            return "Reading the journal timed out."
        case .unavailable(.outputOverflow(let limit)):
            return "Journal output exceeded the \(limit)-byte safety cap."
        case let .unavailable(.launchFailed(path, _)):
            return "Could not run the bundled CLI at \(path)."
        case .unavailable(.refusedSource(let source)):
            return "The source could not be passed to the CLI safely: \(source)."
        }
    }
}
