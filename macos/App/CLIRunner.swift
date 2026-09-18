import Foundation

/// Abstraction over spawning the bundled extmover CLI. The app only ever
/// runs read-only commands (`version`, `status`, `disks`) in this slice.
/// Tests substitute a fake runner feeding golden JSON fixtures.
protocol CLIRunning {
    /// Runs the CLI with the given arguments and returns stdout.
    /// Throws `ContractError` on a missing binary or nonzero exit.
    func run(_ args: [String]) throws -> Data
}

/// Spawns a real extmover binary and captures its stdout.
struct ProcessCLIRunner: CLIRunning {
    let executableURL: URL
    /// Extra environment for the child. `HOME` must be pinned to an owned
    /// directory in tests; production leaves it inherited so the CLI finds
    /// the user's real registry.
    var environment: [String: String]?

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
            throw ContractError.binaryNotFound(path: executableURL.path)
        }
        // Drain pipes before waiting so a chatty child cannot fill them.
        let out = stdout.fileHandleForReading.readDataToEndOfFile()
        let err = stderr.fileHandleForReading.readDataToEndOfFile()
        process.waitUntilExit()
        guard process.terminationStatus == 0 else {
            throw ContractError.cliFailed(exitCode: Int(process.terminationStatus),
                                          stderr: String(decoding: err, as: UTF8.self))
        }
        return out
    }
}

#if DEBUG
/// Debug-only runner serving golden fixture files from launch arguments:
/// `--fixture-version <path> --fixture-status <path> --fixture-disks <path>`.
/// Lets the UI be exercised (screenshots, demos) without spawning a child;
/// the decode path is identical to production.
struct FixtureCLIRunner: CLIRunning {
    let fixtures: [String: URL]

    init(arguments: [String] = ProcessInfo.processInfo.arguments) {
        var map: [String: URL] = [:]
        for command in ["version", "status", "disks"] {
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
