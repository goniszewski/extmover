import Darwin
import Foundation

/// Abstraction over spawning the bundled extmover CLI. The app only ever
/// runs read-only commands (`version`, `status`, `disks`) in this slice.
/// Tests substitute a fake runner feeding golden JSON fixtures.
/// Below: an optional, equally read-only diagnostic seam for exactly
/// `verify <source> --json` and `history <source> --json`, not yet wired
/// into any UI.
protocol CLIRunning {
    /// Runs the CLI with the given arguments and returns stdout.
    /// Throws `ContractError` on a missing binary or nonzero exit.
    /// Synchronous and unbounded: production callers must use
    /// `runBounded` instead so a slow or wedged child can never block
    /// the calling actor.
    func run(_ args: [String]) throws -> Data

    /// Bounded asynchronous read path (handshake, refresh, presets):
    /// the child runs off the calling actor under a finite deadline,
    /// and a wedged child is terminated (TERM, then KILL) and reaped
    /// rather than blocking the caller forever. Returns stdout on
    /// exit 0; failures carry `ContractError` (nonzero exit, missing
    /// or non-executable binary, deadline).
    func runBounded(_ args: [String]) async -> Result<Data, Error>
}

extension CLIRunning {
    /// Default for instant fake/fixture runners: detach the synchronous
    /// run so the calling actor stays responsive even against a
    /// deliberately slow fake. Child-spawning runners override this
    /// with the bounded implementation (ProcessCLIRunner does), which
    /// adds the finite deadline and owned-child termination.
    func runBounded(_ args: [String]) async -> Result<Data, Error> {
        await Task.detached(priority: .utility) { Result { try self.run(args) } }.value
    }
}

/// Spawns a real extmover binary and captures its stdout.
struct ProcessCLIRunner: CLIRunning {
    let executableURL: URL
    /// Extra environment for the child. `HOME` must be pinned to an owned
    /// directory in tests; production leaves it inherited so the CLI finds
    /// the user's real registry.
    var environment: [String: String]?
    /// Deadline for one bounded read-only child. Matches
    /// DiagnosticRunner's default: a spinning disk or network volume must
    /// surface an error within half a minute, never wedge the caller
    /// forever. Injectable so tests can use a short deadline.
    var readTimeout: TimeInterval = 30

    static func bundled() -> ProcessCLIRunner? {
        // The CLI is embedded (signed ad-hoc) at
        // <bundle>/Contents/Resources/cli/extmover — nested executables in
        // Contents/MacOS confuse bundle-rooted codesign validation, so it
        // lives under Resources like a normal sealed resource. A debug
        // settings override exists for development; the version handshake
        // guards either path the same way.
        let url: URL?
        if let override = UserDefaults.standard.string(forKey: "cliPathOverride"), !override.isEmpty {
            url = URL(fileURLWithPath: (override as NSString).expandingTildeInPath)
        } else if let resources = Bundle.main.resourceURL {
            url = resources.appendingPathComponent("cli/extmover")
        } else {
            url = nil
        }
        guard let url else { return nil }
        return ProcessCLIRunner(executableURL: url, environment: nil)
    }

    func run(_ args: [String]) throws -> Data {
        let process = Process()
        process.executableURL = executableURL
        process.arguments = args
        if let environment { process.environment = environment }
        let stdout = Pipe()
        let stderr = Pipe()
        process.standardOutput = stdout
        process.standardError = stderr
        do {
            try process.run()
        } catch {
            throw Self.spawnError(error, path: executableURL.path)
        }
        // Drain BOTH pipes concurrently. Reading stdout to EOF before
        // touching stderr deadlocks against any child that emits more than
        // the ~64 KiB pipe buffer of stderr while its stdout is still
        // open: the parent blocks waiting for stdout EOF while the child
        // blocks on a stderr write nobody drains. Draining both at once
        // lets the one-shot CLI child make progress on both streams. Each
        // read returns when all writers close; a descendant inheriting a
        // pipe can keep it open beyond the original child's exit. This
        // runner joins both drains without adding a production deadline.
        // A launch failure above throws before any reader exists, so there is
        // nothing to tear down on that path.
        let captured = ConcurrentPipeCapture()
        let drained = DispatchGroup()
        drained.enter()
        Thread.detachNewThread {
            defer { drained.leave() }
            captured.storeStdout(stdout.fileHandleForReading.readDataToEndOfFile())
        }
        drained.enter()
        Thread.detachNewThread {
            defer { drained.leave() }
            captured.storeStderr(stderr.fileHandleForReading.readDataToEndOfFile())
        }
        drained.wait()
        process.waitUntilExit()
        guard process.terminationStatus == 0 else {
            throw ContractError.cliFailed(exitCode: Int(process.terminationStatus),
                                          stderr: String(decoding: captured.stderr, as: UTF8.self))
        }
        return captured.stdout
    }

    /// Maps a spawn failure honestly: only a genuinely missing binary is
    /// `binaryNotFound`; permission-denied, exec-format and every other
    /// exec failure are reported as what they are, with the system's own
    /// reason — never mislabeled "not found".
    ///
    /// Foundation does not deliver these failures uniformly (on current
    /// macOS a missing file and a non-executable file both surface as
    /// `NSCocoaErrorDomain` code 4, while an exec-format error surfaces
    /// as POSIX `ENOEXEC`), so the mapping consults the filesystem
    /// itself: existence decides "not found", the executable bit decides
    /// "permission denied", and anything else carries the system's
    /// reason verbatim.
    private static func spawnError(_ error: Error, path: String) -> ContractError {
        let nsError = error as NSError
        if nsError.domain == NSPOSIXErrorDomain, Int32(nsError.code) == ENOENT {
            return .binaryNotFound(path: path)
        }
        let fileManager = FileManager.default
        guard fileManager.fileExists(atPath: path) else {
            return .binaryNotFound(path: path)
        }
        guard fileManager.isExecutableFile(atPath: path) else {
            return .cliNotExecutable(path: path,
                                     reason: "permission denied (file is not executable)")
        }
        return .cliNotExecutable(path: path, reason: nsError.localizedDescription)
    }

    /// The bounded read path: the same child, spawned through
    /// DiagnosticRunner's owned-child machinery — off the calling actor,
    /// both pipes drained concurrently under the byte cap, a finite
    /// deadline, and TERM-then-KILL of exactly the owned child on
    /// timeout or cancellation. Exit 0 returns stdout; a nonzero exit
    /// keeps the CLI's stderr verbatim, exactly like the synchronous
    /// path.
    func runBounded(_ args: [String]) async -> Result<Data, Error> {
        let bounded = DiagnosticRunner(executableURL: executableURL, environment: environment)
        let result = await bounded.runOwned(executableURL: executableURL,
                                            arguments: args,
                                            timeout: readTimeout)
        switch result {
        case let .captured(capture):
            guard capture.exitStatus == 0 else {
                return .failure(ContractError.cliFailed(
                    exitCode: Int(capture.exitStatus),
                    stderr: String(decoding: capture.stderr, as: UTF8.self)))
            }
            return .success(capture.stdout)
        case let .unavailable(failure):
            return .failure(mapReadFailure(failure))
        }
    }

    /// Maps the bounded machinery's explicit non-answers onto the
    /// contract's error vocabulary, honestly: a missing binary is
    /// `binaryNotFound`, a non-executable one `cliNotExecutable`, the
    /// deadline `cliTimedOut`.
    private func mapReadFailure(_ failure: DiagnosticUnavailable) -> ContractError {
        switch failure {
        case let .launchFailed(path, reason):
            return FileManager.default.fileExists(atPath: path)
                ? .cliNotExecutable(path: path, reason: reason)
                : .binaryNotFound(path: path)
        case .timedOut:
            return .cliTimedOut(path: executableURL.path, after: readTimeout)
        case let .outputOverflow(limit):
            return .malformed("the CLI's answer exceeded the \(limit)-byte output cap")
        case .cancelled:
            return .malformed("the read-only call was cancelled before an answer arrived")
        case let .refusedSource(source):
            return .malformed("refused argument: \(source)")
        }
    }
}

#if DEBUG
/// Debug-only runner serving golden fixture files from launch arguments:
/// `--fixture-version <path> --fixture-status <path> --fixture-disks <path>
/// --fixture-presets <path>`. Lets the UI be exercised (screenshots, demos)
/// without spawning a child; the decode path is identical to production.
struct FixtureCLIRunner: CLIRunning {
    let fixtures: [String: URL]

    init(arguments: [String] = ProcessInfo.processInfo.arguments) {
        var map: [String: URL] = [:]
        for command in ["version", "status", "disks", "presets"] {
            guard let i = arguments.firstIndex(of: "--fixture-\(command)"), i + 1 < arguments.count else { continue }
            map[command] = URL(fileURLWithPath: arguments[i + 1])
        }
        fixtures = map
    }

    func run(_ args: [String]) throws -> Data {
        guard let key = args.first, let url = fixtures[key] else {
            throw ContractError.cliFailed(exitCode: 2, stderr: "no fixture configured for \(args.first ?? "?")")
        }
        return try Data(contentsOf: url)
    }
}
#endif

// MARK: - Write operations (mutating commands)

/// Exactly the mutating commands this seam can run. Like
/// `DiagnosticCommand`, the case set is the allowlist — no other verb and
/// no caller-supplied flag can be expressed. Every case assembles its
/// complete argv here and nowhere else: verb, fixed flags, positional
/// arguments, then `--json`. No shell ever sees user input; flag-shaped
/// sources are refused before any spawn.
///
/// These commands mutate the registry and filesystem. They are separate
/// from `DiagnosticCommand` because mutating operations carry different
/// safety requirements: every one requires explicit user confirmation in
/// the UI before the runner is invoked, and the app never runs them
/// implicitly (never on refresh, selection, or mount events).
enum WriteCommand: Equatable {
    /// `move <source> --to <diskUUID> --json` — relocate source to the
    /// external disk identified by UUID. The destination path is derived
    /// by the CLI (volume mount + extmover/ + basename).
    case move(source: String, diskUUID: String)
    /// `restore <source> [--keep] --json` — restore a moved item to its
    /// original location. `keepCopy` maps to the CLI's `--keep` flag.
    case restore(source: String, keepCopy: Bool)
    /// `repair <source> --json` — relink a broken/missing symlink. This
    /// is the MUTATING form (no `--plan`); the read-only preview is
    /// `DiagnosticCommand.repairPlan`.
    case repair(source: String)
    /// `undo --apply --json` — reverse the most recent move. Takes no
    /// positional argument; the CLI always targets the single latest move.
    case undo

    /// The complete argv, assembled here and nowhere else.
    var arguments: [String] {
        switch self {
        case let .move(source, diskUUID):
            return ["move", source, "--to", diskUUID, "--json", "--progress-json"]
        case let .restore(source, keepCopy):
            var args = ["restore", source]
            if keepCopy { args.append("--keep") }
            args.append("--json")
            args.append("--progress-json")
            return args
        case let .repair(source):
            return ["repair", source, "--json"]
        case .undo:
            return ["undo", "--apply", "--json", "--progress-json"]
        }
    }

    /// The command name for fixture mapping and logging.
    var commandName: String {
        switch self {
        case .move: return "move"
        case .restore: return "restore"
        case .repair: return "repair"
        case .undo: return "undo"
        }
    }

    /// Any user-supplied string that could parse as an option (leading
    /// `-`) is refused before spawn. The CLI extracts flags from any
    /// argument position, so a source spelled `--keep` would otherwise
    /// turn a restore into a different operation.
    var refusedArgument: String? {
        switch self {
        case let .move(source, diskUUID):
            if source.hasPrefix("-") { return source }
            if diskUUID.hasPrefix("-") { return diskUUID }
            return nil
        case let .restore(source, _),
             let .repair(source):
            return source.hasPrefix("-") ? source : nil
        case .undo:
            return nil // no user-supplied arguments
        }
    }
}

// MARK: - Optional bounded diagnostic runner

/// Exactly the read-only diagnostic commands this seam can run:
/// `verify <source> --json`, `history <source> --json`, the plan form
/// `repair --plan <source> --json`, the disk-usage survey
/// `analyze <path> --json`, the global journal feed `history --json`,
/// and `presets --detected --sizes --json`. The case set is the
/// allowlist — no other verb and no caller-supplied flag can be
/// expressed, so move, restore, forget and `--baseline` writes stay
/// unreachable by construction; the mutating `repair <source>` form is
/// unreachable too, because the argv always carries `--plan` before the
/// one positional.
enum DiagnosticCommand: Equatable {
    case verify(source: String)
    case history(source: String)
    case repairPlan(source: String)
    /// `analyze <path> --depth <d> --max-nodes <n> --json` — read-only
    /// disk-usage survey. Depth and node cap are clamped to sane bounds
    /// here so a caller can never push the output past the runner's byte
    /// cap by construction.
    case analyze(path: String, depth: Int, maxNodes: Int)
    /// `history --json` — the whole journal, for the activity feed.
    case historyAll
    /// `presets --json --detected --sizes` — detected relocation
    /// candidates with measured sizes, for the suggestions dashboard.
    case presetsWithSizes

    /// The complete argv, assembled here and nowhere else: verb, any
    /// fixed flags, the source as ONE argument, then `--json`. No shell
    /// ever sees the source; a flag-shaped source is refused by the
    /// runner before any spawn, because the CLI extracts flags from any
    /// argument position and a source spelled `--baseline` would otherwise
    /// turn this read-only seam into a manifest write.
    var arguments: [String] {
        switch self {
        case let .verify(source): return ["verify", source, "--json"]
        case let .history(source): return ["history", source, "--json"]
        case let .repairPlan(source): return ["repair", "--plan", source, "--json"]
        case let .analyze(path, depth, maxNodes):
            let d = min(max(depth, 1), 10)
            let n = min(max(maxNodes, 100), 100_000)
            return ["analyze", path, "--depth", String(d), "--max-nodes", String(n), "--json"]
        case .historyAll:
            return ["history", "--json"]
        case .presetsWithSizes:
            return ["presets", "--json", "--detected", "--sizes", "--progress-json"]
        }
    }

    /// A source is only ever a registry path: anything that could parse
    /// as an option (leading `-`) is refused before spawn.
    var refusedSource: String? {
        switch self {
        case let .verify(source), let .history(source), let .repairPlan(source),
             let .analyze(source, _, _):
            return source.hasPrefix("-") ? source : nil
        case .historyAll, .presetsWithSizes:
            return nil // no user-supplied arguments
        }
    }

    /// Per-command deadline override. `analyze` walks whole directory
    /// trees and `presets --sizes` measures large caches, so both get a
    /// longer leash than the default; everything else keeps the runner's
    /// own timeout.
    var timeoutOverride: TimeInterval? {
        switch self {
        case .analyze: return 120
        case .presetsWithSizes: return 120
        default: return nil
        }
    }
}

/// What a finished diagnostic invocation captured. `exitStatus` is
/// carried verbatim: `verify` exits 1 for drift and unverifiable sources
/// while printing perfectly valid JSON, which is a diagnostic answer,
/// not a runner failure.
struct DiagnosticCapture: Equatable {
    let stdout: Data
    let stderr: Data
    let exitStatus: Int32
}

/// Why a diagnostic produced no decidable answer. Overflow and timeout
/// are explicit unavailable results — never a truncated success and
/// never folded into a captured payload.
enum DiagnosticUnavailable: Error, Equatable {
    /// The child could not be spawned at all (missing binary, exec error).
    case launchFailed(path: String, reason: String)
    /// The source could not travel as a positional argument (flag-shaped
    /// source; refused before any child was created).
    case refusedSource(source: String)
    /// The documented finite deadline passed; the owned child was
    /// terminated (TERM, then KILL after the grace window) and reaped.
    case timedOut
    /// Output passed the per-stream byte cap; the run ends unavailable
    /// rather than returning truncated JSON.
    case outputOverflow(limitBytes: Int)
    /// The calling task was cancelled; the owned child was terminated.
    case cancelled
}

enum DiagnosticResult: Equatable {
    case captured(DiagnosticCapture)
    case unavailable(DiagnosticUnavailable)
}

/// Runs one bounded diagnostic child. Spawning is argument-array only
/// (never a shell), both pipes are drained concurrently under a hard
/// per-stream byte cap, the wait runs off the main thread, and only the
/// exact child this call created is ever signalled: TERM, at most one
/// second of grace, then KILL of the same owned process, which is then
/// reaped. Nothing here is wired into the app yet — the seam is optional
/// until a later slice consumes it.
struct DiagnosticRunner {
    let executableURL: URL
    /// Extra environment for the child. `HOME` must be pinned to an owned
    /// directory in tests; production leaves it inherited so the CLI finds
    /// the user's real registry.
    var environment: [String: String]?
    /// Hard per-stream output cap; past it the run is an explicit
    /// overflow, not truncated output.
    var outputLimitBytes = 8 * 1024 * 1024
    /// Documented finite deadline for the whole invocation.
    var timeout: TimeInterval = 30
    /// Grace after the initial termination signal before escalating to
    /// SIGKILL of the same owned process. Writes override this with
    /// `writeTerminationGrace` — a graceful stop can spend seconds
    /// cleaning a large staging copy.
    var termGrace: TimeInterval = 1
    /// Grace after SIGINT before escalating for write commands. The CLI
    /// stops at the next safe phase boundary and removes its staging
    /// copy, which takes seconds on large trees; a 1 s grace would
    /// SIGKILL mid-cleanup and strand residue.
    var writeTerminationGrace: TimeInterval = 30
    /// Optional callback for structured progress events parsed from
    /// NDJSON lines on the child's stderr (when `--progress-json` is
    /// passed). Called from the pipe readability handler's queue;
    /// consumers must dispatch to their own actor if needed.
    var onProgress: ((ProgressEvent) -> Void)?
    /// The diskutil binary the eject seam runs. Injectable so tests can
    /// substitute a stub; production uses the system diskutil.
    var diskutilExecutableURL = URL(fileURLWithPath: "/usr/sbin/diskutil")

    func run(_ command: DiagnosticCommand) async -> DiagnosticResult {
        await runArguments(command.arguments, refusedArgument: command.refusedSource,
                           timeout: command.timeoutOverride)
    }

    /// Progress-carrying variant: structured events parsed from the
    /// child's stderr stream to `onProgress` as they arrive, instead of
    /// the runner's own `onProgress` property.
    func run(_ command: DiagnosticCommand,
             onProgress: @escaping (ProgressEvent) -> Void) async -> DiagnosticResult {
        await runArguments(command.arguments, refusedArgument: command.refusedSource,
                           timeout: command.timeoutOverride, progressHandler: onProgress)
    }

    /// Runs a write (mutating) command through the same bounded
    /// machinery as diagnostics: same output caps and cancellation, but
    /// NO deadline — a legitimate move of a large tree takes minutes,
    /// and a deadline kill mid-write is strictly worse than a wedged
    /// child the user can cancel (Cancel delivers SIGINT, which the CLI
    /// handles as a graceful safe-boundary stop). The allowlist is
    /// enforced by `WriteCommand`'s case set.
    func run(_ command: WriteCommand) async -> DiagnosticResult {
        await runArguments(command.arguments, refusedArgument: command.refusedArgument,
                           timeout: .infinity, initialSignal: SIGINT,
                           terminationGrace: writeTerminationGrace)
    }

    /// Runs an arbitrary owned child through the same bounded machinery:
    /// concurrent capped pipe drains, a finite deadline, and TERM-then-KILL
    /// of exactly the owned child on cancellation or timeout. Used for
    /// `diskutil eject`, which is not an extmover CLI command and so
    /// cannot be expressed as a `DiagnosticCommand` or `WriteCommand`.
    func runOwned(executableURL: URL, arguments: [String],
                  timeout: TimeInterval? = nil) async -> DiagnosticResult {
        await runArguments(arguments, refusedArgument: nil, timeout: timeout,
                           executableOverride: executableURL)
    }

    /// Shared entry point for both diagnostic and write commands. All
    /// command-specific logic (argv assembly, argument refusal) happens
    /// in the command enums; this method only handles process lifecycle.
    /// `timeout` overrides the runner's own deadline when a command
    /// declares a longer leash (nil keeps the runner default).
    /// `executableOverride` runs a different owned binary (the eject
    /// seam's diskutil) through the identical machinery.
    private func runArguments(_ arguments: [String],
                              refusedArgument: String?,
                              timeout: TimeInterval?,
                              executableOverride: URL? = nil,
                              initialSignal: Int32 = SIGTERM,
                              terminationGrace: TimeInterval? = nil,
                              progressHandler: ((ProgressEvent) -> Void)? = nil) async -> DiagnosticResult {
        if let refused = refusedArgument {
            return .unavailable(.refusedSource(source: refused))
        }
        if Task.isCancelled { return .unavailable(.cancelled) }
        // The spawn/wait/terminate machinery runs detached: it must never
        // inherit the caller's actor, so a busy main actor can never
        // delay deadline or cancellation handling. Cancellation crosses
        // over through an explicit flag, because the detached worker is
        // itself never cancelled.
        let state = AtomicFlag()
        let progressCallback = progressHandler ?? onProgress
        let effectiveTimeout = timeout ?? self.timeout
        let worker = Task.detached(priority: .utility) {
            await self.perform(arguments: arguments, state: state, onProgress: progressCallback,
                               timeout: effectiveTimeout, executableOverride: executableOverride,
                               initialSignal: initialSignal, terminationGrace: terminationGrace)
        }
        return await withTaskCancellationHandler {
            await worker.value
        } onCancel: {
            state.set()
        }
    }

    private func perform(arguments: [String],
                         state: AtomicFlag,
                         onProgress: ((ProgressEvent) -> Void)?,
                         timeout: TimeInterval,
                         executableOverride: URL? = nil,
                         initialSignal: Int32 = SIGTERM,
                         terminationGrace: TimeInterval? = nil) async -> DiagnosticResult {
        if state.isSet { return .unavailable(.cancelled) }
        let effectiveExecutable = executableOverride ?? executableURL
        let process = Process()
        process.executableURL = effectiveExecutable
        process.arguments = arguments
        if let environment { process.environment = environment }
        let stdoutPipe = Pipe()
        let stderrPipe = Pipe()
        process.standardOutput = stdoutPipe
        process.standardError = stderrPipe
        do {
            try process.run()
        } catch {
            return .unavailable(.launchFailed(path: effectiveExecutable.path,
                                              reason: String(describing: error)))
        }
        let exited = AtomicFlag()
        let status = OwnedExitStatus()
        if state.isSet {
            // Cancelled while spawning: the child already exists, so it
            // is terminated and reaped like any other owned child.
            await terminateOwnedChild(process, exited: exited, status: status,
                                      initialSignal: initialSignal, grace: terminationGrace)
            closeReaders(stdoutPipe, stderrPipe)
            return .unavailable(.cancelled)
        }

        // Concurrent event-driven readers: both streams drain as they
        // fill, so a chatty child can never wedge on a full pipe buffer
        // the way a sequential readDataToEndOfFile pair would. The
        // handler clears itself at EOF — a handler left installed past
        // EOF spins Foundation's fd-monitoring queue forever on empty
        // reads, which starves the very machinery that would clean it up.
        let stdoutEOF = AtomicFlag()
        let stderrEOF = AtomicFlag()
        let outCapture = BoundedCapture(limit: outputLimitBytes)
        let errCapture = BoundedCapture(limit: outputLimitBytes)
        // NDJSON progress parser for stderr: when --progress-json is
        // passed, the CLI emits one JSON ProgressEvent per line on
        // stderr. We parse complete lines as they arrive and forward
        // them to the onProgress callback. Non-JSON stderr lines (e.g.
        // warnings) are still captured in errCapture for error reporting.
        let progressParser = NDJSONLineParser()
        let progressLock = NSLock()

        stdoutPipe.fileHandleForReading.readabilityHandler = { handle in
            let chunk = handle.availableData
            if chunk.isEmpty {
                handle.readabilityHandler = nil
                stdoutEOF.set()
            } else {
                outCapture.append(chunk)
            }
        }
        stderrPipe.fileHandleForReading.readabilityHandler = { handle in
            let chunk = handle.availableData
            if chunk.isEmpty {
                handle.readabilityHandler = nil
                stderrEOF.set()
                // Flush any final partial line.
                progressLock.lock()
                defer { progressLock.unlock() }
                if let finalLine = progressParser.flush(),
                   let event = try? JSONDecoder().decode(ProgressEvent.self, from: finalLine) {
                    onProgress?(event)
                }
            } else {
                errCapture.append(chunk)
                // Parse NDJSON progress lines from this chunk.
                progressLock.lock()
                defer { progressLock.unlock() }
                let lines = progressParser.append(chunk)
                for line in lines {
                    if let event = try? JSONDecoder().decode(ProgressEvent.self, from: line) {
                        onProgress?(event)
                    }
                }
            }
        }

        let waiter = Task.detached(priority: .utility) {
            _ = Self.reapOnce(pid: process.processIdentifier, process: process,
                              status: status, exited: exited, nonblocking: false)
        }
        // A non-finite timeout (writes) means no deadline: the user
        // cancels explicitly, and cancellation terminates the child.
        let deadline = timeout.isFinite ? Date().addingTimeInterval(timeout) : Date.distantFuture
        var failure: DiagnosticUnavailable?
        while failure == nil {
            if state.isSet {
                failure = .cancelled
            } else if Date() >= deadline {
                failure = .timedOut
            } else if outCapture.isOverflowed || errCapture.isOverflowed {
                failure = .outputOverflow(limitBytes: outputLimitBytes)
            }
            if failure != nil {
                if !exited.isSet {
                    await terminateOwnedChild(process, exited: exited, status: status,
                                              initialSignal: initialSignal, grace: terminationGrace)
                }
            } else if exited.isSet && stdoutEOF.isSet && stderrEOF.isSet {
                // Exit alone does not prove all bytes reached the bounded sinks.
                // Only return success after both streams drain completely.
                break
            } else {
                try? await Task.sleep(nanoseconds: 5_000_000)
            }
        }

        // The waiter holds the kernel reap; it has returned or returns
        // immediately once the child is dead (TERMed or KILLed above).
        // Then cancel the readers: no handler runs after this and both
        // read ends are closed. No reader thread is ever blocked, so
        // teardown cannot wait on anything.
        _ = await waiter.value
        closeReaders(stdoutPipe, stderrPipe)

        if let failure { return .unavailable(failure) }
        return .captured(DiagnosticCapture(stdout: outCapture.snapshot,
                                           stderr: errCapture.snapshot,
                                           exitStatus: status.current ?? 0))
    }

    private func closeReaders(_ stdoutPipe: Pipe, _ stderrPipe: Pipe) {
        stdoutPipe.fileHandleForReading.readabilityHandler = nil
        stderrPipe.fileHandleForReading.readabilityHandler = nil
        stdoutPipe.fileHandleForReading.closeFile()
        stderrPipe.fileHandleForReading.closeFile()
    }

    /// Signal the exact child this operation created with `initialSignal`
    /// (SIGTERM by default; SIGINT for CLI children, whose safe-boundary
    /// stop it triggers), poll the reap during the grace window, and if
    /// the child is still owned past the grace, KILL the same process and
    /// reap it with a hard bound. Only this pid is ever signalled — no
    /// rediscovery by name, no process groups, nothing unrelated. The pid
    /// cannot be recycled while we signal: it stays a child of this
    /// process until one of our own reapers collects it. A dedicated
    /// thread keeps the 10 ms polls alive even when the calling task was
    /// cancelled (cancellation is one of the callers).
    private func terminateOwnedChild(_ process: Process,
                                     exited: AtomicFlag,
                                     status: OwnedExitStatus,
                                     initialSignal: Int32 = SIGTERM,
                                     grace: TimeInterval? = nil) async {
        let pid = process.processIdentifier
        guard pid > 0 else { return }
        let graceInterval = grace ?? self.termGrace
        await withCheckedContinuation { (cont: CheckedContinuation<Void, Never>) in
            Thread.detachNewThread {
                kill(pid, initialSignal)
                let graceEnd = Date().addingTimeInterval(graceInterval)
                while Date() < graceEnd {
                    if Self.reapOnce(pid: pid, process: process, status: status,
                                     exited: exited, nonblocking: true) {
                        cont.resume(); return
                    }
                    Thread.sleep(forTimeInterval: 0.01)
                }
                kill(pid, SIGKILL)
                var spins = 0
                while spins < 100 { // 1 s hard bound; KILL is kernel-guaranteed
                    if Self.reapOnce(pid: pid, process: process, status: status,
                                     exited: exited, nonblocking: true) {
                        cont.resume(); return
                    }
                    Thread.sleep(forTimeInterval: 0.01)
                    spins += 1
                }
                cont.resume()
            }
        }
    }

    /// Reaps the owned child without Foundation's exit-notification
    /// machinery: `waitUntilExit` does not reliably deliver in every
    /// host, so the kernel's waitpid is the source of truth. Returns
    /// true once the pid is reaped and the captured status recorded;
    /// false while the child is still running.
    private static func reapOnce(pid: pid_t,
                                 process: Process,
                                 status: OwnedExitStatus,
                                 exited: AtomicFlag,
                                 nonblocking: Bool) -> Bool {
        var raw: Int32 = 0
        let r = waitpid(pid, &raw, nonblocking ? WNOHANG : 0)
        if r == pid {
            status.recordIfUnset(exitStatus(from: raw))
            exited.set()
            return true
        }
        if r == -1 && errno == ECHILD {
            // Another of our reapers won the race, or Foundation's
            // monitor collected the status first (then isRunning is
            // false and its status is the truth).
            if !process.isRunning {
                status.recordIfUnset(Int32(process.terminationStatus))
            }
            exited.set()
            return true
        }
        return false
    }

    /// Mirrors Foundation's `terminationStatus` convention: the exit code,
    /// or the terminating signal number for a signalled child. The WIF*/
    /// WEXITSTATUS*/WTERMSIG* C macros are not visible to Swift, so the
    /// standard wait-status bit arithmetic is inlined.
    private static func exitStatus(from raw: Int32) -> Int32 {
        let low = raw & 0x7f
        if low == 0 { return (raw >> 8) & 0xff } // WIFEXITED → WEXITSTATUS
        if low != 0x7f { return low }            // WIFSIGNALED → WTERMSIG
        return 0                                  // stopped: not waited for
    }
}

/// First-writer-wins box for the captured exit status: several threads
/// (the reaper task, the grace watcher) race to observe the child's
/// death; the first observation is the truth and the rest are no-ops.
private final class OwnedExitStatus: @unchecked Sendable {
    private let lock = NSLock()
    private var stored: Int32?

    func recordIfUnset(_ newValue: Int32) {
        lock.lock(); defer { lock.unlock() }
        if stored == nil { stored = newValue }
    }

    var current: Int32? {
        lock.lock(); defer { lock.unlock() }
        return stored
    }
}

/// Thread-safe boolean flag: carries cancellation from the caller's task
/// into the detached worker, and the worker's observation of child exit
/// back to the poll loop.
private final class AtomicFlag: @unchecked Sendable {
    private let lock = NSLock()
    private var value = false

    var isSet: Bool {
        lock.lock(); defer { lock.unlock() }
        return value
    }

    func set() {
        lock.lock(); defer { lock.unlock() }
        value = true
    }
}

/// Thread-safe, hard-capped byte sink for one pipe. Readability handlers
/// append from Foundation's background queue while the wait loop polls
/// the overflow flag; past the cap nothing more is retained and the sink
/// is poisoned — captured bytes are never handed back as a success
/// afterwards.
private final class BoundedCapture {
    let limit: Int
    private let lock = NSLock()
    private var buffer = Data()
    private var overflowed = false

    init(limit: Int) { self.limit = max(0, limit) }

    var isOverflowed: Bool {
        lock.lock(); defer { lock.unlock() }
        return overflowed
    }

    func append(_ chunk: Data) {
        guard !chunk.isEmpty else { return }
        lock.lock(); defer { lock.unlock() }
        guard !overflowed else { return }
        let room = limit - buffer.count
        if chunk.count <= room {
            buffer.append(chunk)
        } else {
            buffer.append(chunk.prefix(room))
            overflowed = true
        }
    }

    var snapshot: Data {
        lock.lock(); defer { lock.unlock() }
        return buffer
    }
}

/// Locked hand-off for the two concurrent pipe drains in
/// `ProcessCLIRunner.run`. Each detached drain thread stores its
/// `readDataToEndOfFile` result; `DispatchGroup.wait` orders the reads
/// after both stores. The lock keeps that hand-off explicit instead of
/// relying on captured-var mutation inside detached threads.
private final class ConcurrentPipeCapture: @unchecked Sendable {
    private let lock = NSLock()
    private var stdoutValue = Data()
    private var stderrValue = Data()

    func storeStdout(_ data: Data) {
        lock.lock(); defer { lock.unlock() }
        stdoutValue = data
    }

    func storeStderr(_ data: Data) {
        lock.lock(); defer { lock.unlock() }
        stderrValue = data
    }

    var stdout: Data {
        lock.lock(); defer { lock.unlock() }
        return stdoutValue
    }

    var stderr: Data {
        lock.lock(); defer { lock.unlock() }
        return stderrValue
    }
}
