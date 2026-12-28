import Foundation
import XCTest
@testable import Extmover

/// Fake child-process runner: returns canned payloads per command and
/// records every invocation. Drives all AppState tests without spawning
/// the real CLI.
final class FakeCLIRunner: CLIRunning, @unchecked Sendable {
    var responses: [String: Result<Data, Error>]
    private let lock = NSLock()
    private var recordedCalls: [[String]] = []
    /// Locked: the default runBounded detaches, so appends happen off the
    /// main actor while tests read the log on it.
    var calls: [[String]] {
        lock.lock(); defer { lock.unlock() }
        return recordedCalls
    }

    init(responses: [String: Result<Data, Error>]) {
        self.responses = responses
    }

    func run(_ args: [String]) throws -> Data {
        lock.lock()
        recordedCalls.append(args)
        lock.unlock()
        guard let key = args.first, let result = responses[key] else {
            throw ContractError.cliFailed(exitCode: 2, stderr: "no fake response for \(args.first ?? "?")")
        }
        return try result.get()
    }
}

enum Fixtures {
    static func data(_ name: String) -> Data {
        let bundle = Bundle(for: FakeCLIRunner.self)
        guard let url = bundle.url(forResource: name, withExtension: "json") else {
            fatalError("missing test fixture \(name).json in test bundle")
        }
        return try! Data(contentsOf: url)
    }

    static func string(_ name: String) -> String {
        String(decoding: data(name), as: UTF8.self)
    }
}

@MainActor
extension AppState {
    /// Starts the handshake and spins the run loop until the phase settles,
    /// so tests read a deterministic post-start state.
    static func started(runner: CLIRunning, debounce: TimeInterval = 0.2) async -> AppState {
        let app = AppState(runner: runner, debounceInterval: debounce)
        await app.startIfNeeded()
        return app
    }
}
