import Foundation
import SwiftUI

/// Write-operation state management for AppState. Follows the same
/// patterns as the read-only diagnostics: request identity guards prevent
/// stale results, every operation is explicitly triggered (never on
/// refresh/selection/mount), and cancellation is truthful.
///
/// Write operations are fundamentally different from diagnostics: they
/// mutate the registry and filesystem. Every operation requires explicit
/// user confirmation in the UI before the runner is invoked. The app
/// never runs them implicitly.

// MARK: - Write operation phases

/// One write operation's lifecycle. `confirming` means the UI is awaiting
/// explicit user confirmation — the runner has NOT been invoked yet.
enum WritePhase: Equatable {
    case idle
    /// Awaiting explicit user confirmation. Carries a summary of what
    /// will happen if confirmed.
    case confirming(String)
    case running
    case completed(WriteResult)
    case failed(WriteFailure)
}

/// The result of a completed write operation, bound to the identity it
/// was asked about.
struct WriteResult: Equatable {
    let command: WriteCommand
    let report: WriteReportKind
    let finishedAt: Date
}

/// The decoded report, tagged by which command produced it. The tag
/// prevents a move answer from being rendered as a restore result.
enum WriteReportKind: Equatable {
    case move(MoveReport)
    case restore(RestoreReport)
    case repair(RepairApplyReport)
    case undo(UndoReport)
}

/// Why a write operation has no decodable answer.
enum WriteFailure: Equatable {
    /// The bounded runner's explicit non-answer (timeout, cancellation,
    /// overflow, launch failure, refused argument).
    case unavailable(DiagnosticUnavailable)
    /// The child ran but produced no v1 envelope, or the envelope was
    /// the wrong shape (e.g. a dry-run plan when a mutating answer was
    /// expected).
    case noEnvelope(exitCode: Int32, stderr: String)
    /// The envelope decoded but the CLI refused the operation
    /// (`admissible: false` with an `error` member).
    case refused(String)
}

// MARK: - Write runner protocol

/// The write-operations seam. Like `DiagnosticRunning`, this is an
/// allowlist: only `WriteCommand` cases can be expressed, and the runner
/// refuses flag-shaped arguments before spawn.
protocol WriteRunning {
    func run(_ command: WriteCommand) async -> DiagnosticResult
}

/// The production write runner is the same bounded `DiagnosticRunner`
/// used for diagnostics — same timeout, output caps, cancellation, and
/// owned-child termination. The allowlist is enforced by `WriteCommand`'s
/// case set, not by the runner.
extension DiagnosticRunner: WriteRunning {}

// MARK: - Eject seam

/// The eject seam: `diskutil eject <mountPoint>` run through the same
/// bounded machinery as the write operations — concurrent capped pipe
/// drains, a finite deadline, and TERM-then-KILL of the owned child when
/// the operation is cancelled — so the UI's Cancel button tells the
/// truth: cancelling really terminates the diskutil child, and a chatty
/// child can never deadlock the drain.
protocol EjectRunning {
    func eject(mountPoint: String) async -> DiagnosticResult
}

extension DiagnosticRunner: EjectRunning {
    /// Eject gets a longer leash than the runner default: a busy disk can
    /// take a while to quiesce, and a deadline kill mid-eject is the worst
    /// outcome.
    private static let ejectTimeout: TimeInterval = 120

    func eject(mountPoint: String) async -> DiagnosticResult {
        // A mount point shaped like an option would be parsed as one by
        // diskutil; refuse before any child is spawned.
        guard !mountPoint.hasPrefix("-") else {
            return .unavailable(.refusedSource(source: mountPoint))
        }
        return await runOwned(executableURL: diskutilExecutableURL,
                              arguments: ["eject", mountPoint],
                              timeout: Self.ejectTimeout)
    }
}

#if DEBUG
/// DEBUG-only write runner serving golden fixture files. Never spawns
/// a child; returns fixture bytes as a captured exit-0 stdout.
struct FixtureWriteRunner: WriteRunning {
    let fixtures: [String: URL]

    init(arguments: [String] = ProcessInfo.processInfo.arguments) {
        var map: [String: URL] = [:]
        for command in ["move", "restore", "repair", "undo"] {
            guard let i = arguments.firstIndex(of: "--fixture-\(command)"), i + 1 < arguments.count else { continue }
            map[command] = URL(fileURLWithPath: arguments[i + 1])
        }
        fixtures = map
    }

    func run(_ command: WriteCommand) async -> DiagnosticResult {
        let key = command.commandName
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

// MARK: - AppState write operations

extension AppState {
    /// True when write operations can actually run: handshake passed and
    /// a write runner is configured.
    var canRunWrites: Bool {
        phase == .ready && writeRunner != nil
    }

    /// Starts a move operation. The UI must call this only after the user
    /// has explicitly confirmed the move in a confirmation dialog.
    /// - Parameters:
    ///   - source: The absolute path to relocate.
    ///   - diskUUID: The destination disk's UUID.
    ///   - onSettled: Optional callback invoked on the main actor once the
    ///     operation finishes, with true when it completed and false when
    ///     it failed or never started. Batch UIs use it to run confirmed
    ///     items strictly one at a time: the write seam cancels any
    ///     in-flight operation when a new one starts, so a naive loop
    ///     would silently cancel every item but the last.
    func runMove(source: String, diskUUID: String, onSettled: ((Bool) -> Void)? = nil) {
        guard canRunWrites else { onSettled?(false); return }
        let command = WriteCommand.move(source: source, diskUUID: diskUUID)
        startWrite(command) { result in
            self.finishMove(source: source, result: result)
            onSettled?(self.writePhaseSucceeded)
        } runOperation: { runner in
            await runner.run(command)
        }
    }

    /// Starts a restore operation. Requires explicit user confirmation.
    /// `onSettled` behaves as in `runMove`.
    func runRestore(source: String, keepCopy: Bool, onSettled: ((Bool) -> Void)? = nil) {
        guard canRunWrites else { onSettled?(false); return }
        let command = WriteCommand.restore(source: source, keepCopy: keepCopy)
        startWrite(command) { result in
            self.finishRestore(source: source, result: result)
            onSettled?(self.writePhaseSucceeded)
        } runOperation: { runner in
            await runner.run(command)
        }
    }

    /// True when the last finished write published a completed phase.
    /// Read immediately after a finish* call, inside its closure.
    private var writePhaseSucceeded: Bool {
        if case .completed = writePhase { return true }
        return false
    }

    /// Starts a repair (mutating relink) operation. Requires explicit
    /// user confirmation. The read-only preview is `runRepairPlan`.
    func runRepair(source: String) {
        guard canRunWrites else { return }
        let command = WriteCommand.repair(source: source)
        startWrite(command) { result in
            self.finishRepair(source: source, result: result)
        } runOperation: { runner in
            await runner.run(command)
        }
    }

    /// Starts an undo operation. Requires explicit user confirmation.
    /// Takes no arguments — the CLI always targets the latest move.
    func runUndo() {
        guard canRunWrites else { return }
        let command = WriteCommand.undo
        startWrite(command) { result in
            self.finishUndo(result: result)
        } runOperation: { runner in
            await runner.run(command)
        }
    }

    /// Cancels the in-flight write operation, if any, and records the
    /// cancelled state.
    func cancelWrite() {
        writeTask?.cancel()
        writeTask = nil
        guard writePhase == .running else { return }
        writeRequestID = UUID()
        writeProgress = nil
        writePhase = .failed(.unavailable(.cancelled))
    }

    /// Clears the write operation state back to idle. Called after the
    /// user dismisses a result dialog.
    func clearWritePhase() {
        guard writePhase != .running else { return }
        writeRequestID = UUID()
        writeProgress = nil
        writePhase = .idle
    }

    // MARK: - Private implementation

    /// Starts a write operation with request identity tracking. Only one
    /// write operation runs at a time; starting a new one cancels the
    /// previous. Progress events from the CLI's `--progress-json` stderr
    /// stream are published to `writeProgress` on the main actor.
    private func startWrite(
        _ command: WriteCommand,
        finish: @escaping (DiagnosticResult) -> Void,
        runOperation: @escaping (WriteRunning) async -> DiagnosticResult
    ) {
        guard let writeRunner else { return }
        writeTask?.cancel()
        writeTask = nil
        writeRequestID = UUID()
        let requestID = writeRequestID
        activeWriteCommand = command
        writePhase = .running
        writeProgress = nil

        // Wire the progress callback: if the runner is a DiagnosticRunner,
        // create a copy with onProgress set to publish events to the main
        // actor. Other runner types (fixtures, null) ignore progress.
        let runnerWithProgress: WriteRunning
        if var diagnosticRunner = writeRunner as? DiagnosticRunner {
            diagnosticRunner.onProgress = { [weak self] event in
                Task { @MainActor [weak self] in
                    guard let self, self.writeRequestID == requestID else { return }
                    self.writeProgress = event
                }
            }
            runnerWithProgress = diagnosticRunner
        } else {
            runnerWithProgress = writeRunner
        }

        writeTask = Task { [weak self] in
            let result = await runOperation(runnerWithProgress)
            guard !Task.isCancelled else { return }
            guard let self, self.writeRequestID == requestID else { return }
            finish(result)
        }
    }

    private func finishMove(source: String, result: DiagnosticResult) {
        defer { writeTask = nil; activeWriteCommand = nil }
        switch result {
        case let .captured(capture):
            if let report = try? Contract.decodeMove(capture.stdout) {
                if report.succeeded {
                    writePhase = .completed(WriteResult(
                        command: .move(source: source, diskUUID: report.disk?.uuid ?? ""),
                        report: .move(report), finishedAt: now()))
                    // A successful move changes the registry and reclaims
                    // local space: refresh (off the main actor, fire and
                    // forget), and re-measure the suggestions dashboard
                    // if it is showing measured sizes.
                    Task { [weak self] in await self?.refresh() }
                    remeasurePresetSizesIfLoaded()
                } else if let error = report.error {
                    writePhase = .failed(.refused(error))
                } else {
                    writePhase = .failed(.noEnvelope(
                        exitCode: capture.exitStatus,
                        stderr: String(decoding: capture.stderr, as: UTF8.self)))
                }
            } else {
                writePhase = .failed(.noEnvelope(
                    exitCode: capture.exitStatus,
                    stderr: String(decoding: capture.stderr, as: UTF8.self)))
            }
        case let .unavailable(failure):
            writePhase = .failed(.unavailable(failure))
        }
    }

    private func finishRestore(source: String, result: DiagnosticResult) {
        defer { writeTask = nil; activeWriteCommand = nil }
        switch result {
        case let .captured(capture):
            if let report = try? Contract.decodeRestore(capture.stdout) {
                if report.succeeded {
                    writePhase = .completed(WriteResult(
                        command: .restore(source: source, keepCopy: report.keptCopy),
                        report: .restore(report), finishedAt: now()))
                    // A successful restore removes the entry and returns
                    // local data: refresh (off the main actor) and
                    // re-measure if loaded.
                    Task { [weak self] in await self?.refresh() }
                    remeasurePresetSizesIfLoaded()
                } else if let error = report.error {
                    writePhase = .failed(.refused(error))
                } else {
                    writePhase = .failed(.noEnvelope(
                        exitCode: capture.exitStatus,
                        stderr: String(decoding: capture.stderr, as: UTF8.self)))
                }
            } else {
                writePhase = .failed(.noEnvelope(
                    exitCode: capture.exitStatus,
                    stderr: String(decoding: capture.stderr, as: UTF8.self)))
            }
        case let .unavailable(failure):
            writePhase = .failed(.unavailable(failure))
        }
    }

    private func finishRepair(source: String, result: DiagnosticResult) {
        defer { writeTask = nil; activeWriteCommand = nil }
        switch result {
        case let .captured(capture):
            if let report = try? Contract.decodeRepairApply(capture.stdout) {
                // Gate: a dry_run envelope is the read-only plan form,
                // not a mutating answer. Refuse it explicitly.
                if report.dryRun == true {
                    writePhase = .failed(.noEnvelope(
                        exitCode: capture.exitStatus,
                        stderr: "received a dry-run plan, expected a mutating repair answer"))
                } else if report.succeeded {
                    writePhase = .completed(WriteResult(
                        command: .repair(source: source),
                        report: .repair(report), finishedAt: now()))
                    Task { [weak self] in await self?.refresh() }
                } else if let error = report.error {
                    writePhase = .failed(.refused(error))
                } else {
                    writePhase = .failed(.noEnvelope(
                        exitCode: capture.exitStatus,
                        stderr: String(decoding: capture.stderr, as: UTF8.self)))
                }
            } else {
                writePhase = .failed(.noEnvelope(
                    exitCode: capture.exitStatus,
                    stderr: String(decoding: capture.stderr, as: UTF8.self)))
            }
        case let .unavailable(failure):
            writePhase = .failed(.unavailable(failure))
        }
    }

    private func finishUndo(result: DiagnosticResult) {
        defer { writeTask = nil; activeWriteCommand = nil }
        switch result {
        case let .captured(capture):
            if let report = try? Contract.decodeUndo(capture.stdout) {
                if report.succeeded {
                    writePhase = .completed(WriteResult(
                        command: .undo,
                        report: .undo(report), finishedAt: now()))
                    Task { [weak self] in await self?.refresh() }
                    remeasurePresetSizesIfLoaded()
                } else if let error = report.error {
                    writePhase = .failed(.refused(error))
                } else {
                    writePhase = .failed(.noEnvelope(
                        exitCode: capture.exitStatus,
                        stderr: String(decoding: capture.stderr, as: UTF8.self)))
                }
            } else {
                writePhase = .failed(.noEnvelope(
                    exitCode: capture.exitStatus,
                    stderr: String(decoding: capture.stderr, as: UTF8.self)))
            }
        case let .unavailable(failure):
            writePhase = .failed(.unavailable(failure))
        }
    }
}
