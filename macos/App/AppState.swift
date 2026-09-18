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
    @Published private(set) var lastChecked: Date?
    @Published private(set) var isRefreshing = false
    @Published private(set) var cliVersion: VersionInfo?
    /// Test/observability counter of completed status refreshes.
    @Published private(set) var refreshCount = 0

    let runner: CLIRunning
    /// Mount events inside this window coalesce into a single refresh.
    let debounceInterval: TimeInterval

    private var didStart = false
    private var debounceTask: Task<Void, Never>?
    /// Injectable clock so tests can pin "checked" times.
    var now: () -> Date

    init(runner: CLIRunning,
         debounceInterval: TimeInterval = 0.5,
         now: @escaping () -> Date = { Date() }) {
        self.runner = runner
        self.debounceInterval = debounceInterval
        self.now = now
    }

    /// Builds the production store: bundled CLI runner (or the debug fixture
    /// runner when `--fixture-*` launch arguments are present).
    static func bootstrap() -> AppState {
        #if DEBUG
        let fixtureRunner = FixtureCLIRunner()
        if !fixtureRunner.fixtures.isEmpty {
            return AppState(runner: fixtureRunner)
        }
        #endif
        let runner = ProcessCLIRunner.bundled()
        return AppState(runner: runner ?? NullCLIRunner())
    }

    /// Launch handshake. Must pass before any data surface is populated.
    func startIfNeeded() {
        guard !didStart else { return }
        didStart = true
        do {
            cliVersion = try Contract.decodeVersion(runner.run(["version", "--json"]))
            phase = .ready
            refresh()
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

    /// Runs the read-only commands and publishes the decoded read models.
    /// Only ever called after the handshake passed; a failed refresh leaves
    /// the previous snapshot untouched and records the failure in `phase`.
    func refresh() {
        guard phase == .ready else { return }
        isRefreshing = true
        defer { isRefreshing = false }
        do {
            let status = try Contract.decodeStatus(runner.run(["status", "--json"]))
            let disks = try Contract.decodeDisks(runner.run(["disks", "--json"]))
            self.status = status
            self.disks = disks
            lastChecked = now()
            refreshCount += 1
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
            self.refresh()
        }
    }

    /// Recovery path after a contract mismatch or CLI failure: rerun the
    /// handshake (e.g. after the user fixed a CLI path override).
    func retryHandshake() {
        phase = .handshaking
        didStart = false
        debounceTask?.cancel()
        startIfNeeded()
    }

    /// Any broken link that deserves the user's attention.
    var needsAttention: Bool {
        (status?.summary.brokenCount ?? 0) > 0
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
}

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
