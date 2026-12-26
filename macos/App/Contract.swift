import Foundation

/// The versioned JSON output contract shared with the bundled Go CLI
/// (v1: envelope `v`, `cmd`, `generated_at`, payload fields flat at the top
/// level). Consumers ignore unknown fields (additive tolerance) and fail
/// closed on any other `v` — the CLI's own documented consumer rules.
enum Contract {
    static let supportedVersion = 1

    /// Validates the envelope before any payload decode: fails closed on an
    /// unsupported `v` (naming both versions), on a missing or non-string
    /// `cmd`, and on an unexpected `cmd`. Unknown fields are simply not
    /// looked at here — tolerance by default.
    static func checkEnvelope(_ data: Data, expectedCmd: String) throws {
        let obj: Any
        do {
            obj = try JSONSerialization.jsonObject(with: data, options: [])
        } catch {
            throw ContractError.malformed("envelope is not valid JSON: \(error.localizedDescription)")
        }
        guard let dict = obj as? [String: Any] else {
            throw ContractError.malformed("envelope is not a JSON object")
        }
        guard let raw = dict["v"] else {
            throw ContractError.missingField("v")
        }
        guard let v = raw as? Int else {
            throw ContractError.malformed("field \"v\" must be a number")
        }
        guard v == supportedVersion else {
            throw ContractError.versionMismatch(expected: supportedVersion, received: v)
        }
        guard let rawCmd = dict["cmd"] else {
            throw ContractError.missingField("cmd")
        }
        guard let cmd = rawCmd as? String else {
            throw ContractError.malformed("field \"cmd\" must be a string")
        }
        guard cmd == expectedCmd else {
            throw ContractError.malformed("expected cmd \"\(expectedCmd)\", received \"\(cmd)\"")
        }
    }

    static func decodeVersion(_ data: Data) throws -> VersionInfo {
        try checkEnvelope(data, expectedCmd: "version")
        return try JSONDecoder.extmover.decode(VersionInfo.self, from: data)
    }

    static func decodeStatus(_ data: Data) throws -> StatusReport {
        try checkEnvelope(data, expectedCmd: "status")
        return try JSONDecoder.extmover.decode(StatusReport.self, from: data)
    }

    static func decodeDisks(_ data: Data) throws -> DiskReport {
        try checkEnvelope(data, expectedCmd: "disks")
        return try JSONDecoder.extmover.decode(DiskReport.self, from: data)
    }
}

enum ContractError: Error, Equatable, CustomStringConvertible, LocalizedError {
    /// The bundled CLI speaks a different contract version than this app.
    /// Both numbers are carried so the UI can name them exactly.
    case versionMismatch(expected: Int, received: Int)
    case missingField(String)
    case malformed(String)
    case cliFailed(exitCode: Int, stderr: String)
    case binaryNotFound(path: String)
    /// The bundled CLI exists but the exec failed (permission denied, bad
    /// executable format, resource exhaustion) — distinct from
    /// `binaryNotFound` so a permission problem is never misreported as a
    /// missing binary.
    case cliNotExecutable(path: String, reason: String)
    /// The bounded read path's deadline passed; the owned child was
    /// terminated (TERM, then KILL after the grace window) and reaped
    /// rather than blocking the caller forever.
    case cliTimedOut(path: String, after: TimeInterval)

    /// NSError bridging surfaces `description`, not the generic message.
    var errorDescription: String? { description }

    var description: String {
        switch self {
        case let .versionMismatch(expected, received):
            return "Contract version mismatch: app expects v\(expected), bundled CLI reports v\(received). Update Extmover or the bundled extmover CLI; operations stay disabled."
        case let .missingField(field):
            return "Contract envelope is missing required field \"\(field)\"."
        case let .malformed(what):
            return "Contract envelope is malformed: \(what)"
        case let .cliFailed(code, stderr):
            return "extmover CLI exited with status \(code)\(stderr.isEmpty ? "" : ": \(stderr)")"
        case let .binaryNotFound(path):
            return "Bundled extmover CLI not found at \(path)."
        case let .cliNotExecutable(path, reason):
            return "Bundled extmover CLI at \(path) could not be started: \(reason)."
        case let .cliTimedOut(path, after):
            return "Bundled extmover CLI at \(path) did not answer within \(after) s; the child was terminated."
        }
    }
}

struct VersionInfo: Equatable {
    var cliVersion: String
    var goVersion: String
    var arch: String
    var buildCommit: String
}

/// One of the five entry states reported by `status --json`. Raw values are
/// the CLI's snake_case spellings.
enum EntryStatus: String, Codable, Equatable {
    case ok
    case offline
    case brokenSymlink = "broken_symlink"
    case brokenExternal = "broken_external"
    case brokenBoth = "broken_both"
}

/// Live read model of one registry entry (recorded fields echo the registry;
/// everything else was verified at `checkedAt` by the CLI).
struct StatusEntry: Equatable {
    var id: String
    var status: EntryStatus
    var source: String
    var sourceKind: String
    var externalPath: String
    var readTarget: String
    var diskUUID: String
    var diskName: String
    var diskMounted: Bool
    var diskMountPoint: String?
    var recordedSizeBytes: Int64
    var movedAt: Date
    var imported: Bool
    var checkedAt: Date
    var repairSafe: Bool
    var restoreSafe: Bool
    /// The CLI omits the key entirely when empty (`omitempty`), so this is
    /// optional and `warningTexts` is the accessor views and tests use.
    var warnings: [String]?

    var warningTexts: [String] { warnings ?? [] }

    var sourceName: String { (source as NSString).lastPathComponent }
}

struct StatusSummary: Equatable {
    var total: Int
    var ok: Int
    var offline: Int
    var brokenSymlink: Int
    var brokenExternal: Int
    var brokenBoth: Int

    var brokenCount: Int { brokenSymlink + brokenExternal + brokenBoth }
}

struct StatusReport: Equatable {
    var entries: [StatusEntry]
    var summary: StatusSummary
    var generatedAt: Date
}

extension StatusReport {
    /// The entry the CLI's `undo` will reverse: the registry's `Latest()` —
    /// the greatest `movedAt`, with ties broken by the lexicographically
    /// greatest `id` (ULIDs encode their creation time, so the greater ID
    /// is the later-issued entry). Registry append order is NOT move
    /// order, so this is computed from the entry fields, never
    /// `entries.first`.
    var latestEntry: StatusEntry? {
        var latest: StatusEntry?
        for entry in entries {
            guard let current = latest else {
                latest = entry
                continue
            }
            if entry.movedAt > current.movedAt ||
                (entry.movedAt == current.movedAt && entry.id > current.id) {
                latest = entry
            }
        }
        return latest
    }
}

struct DiskVolume: Equatable, Identifiable {
    var uuid: String
    var name: String
    var mountPoint: String
    var freeBytes: Int64
    var totalBytes: Int64

    var id: String { uuid }

    /// Bytes occupied on the volume (total minus free), floored at zero.
    var usedBytes: Int64 { max(totalBytes - freeBytes, 0) }
}

struct DiskReport: Equatable {
    var disks: [DiskVolume]
    /// The Mac's internal storage (the volume hosting "/"). Additive v1
    /// field: nil when the bundled CLI predates it — the dashboard then
    /// simply omits the internal card and the headline fraction.
    var internalVolume: DiskVolume? = nil
    var generatedAt: Date
}

// MARK: - Decoding (additive tolerance: JSONDecoder ignores unknown keys)

extension JSONDecoder {
    static let extmover: JSONDecoder = {
        let d = JSONDecoder()
        d.dateDecodingStrategy = .custom { decoder in
            let s = try decoder.singleValueContainer().decode(String.self)
            if let date = try? Date(s, strategy: .iso8601) { return date }
            if let date = ISO8601DateFormatter.fractional.date(from: s) { return date }
            throw DecodingError.dataCorrupted(.init(codingPath: decoder.codingPath, debugDescription: "date is not RFC 3339: \(s)"))
        }
        return d
    }()
}

private extension ISO8601DateFormatter {
    static let fractional: ISO8601DateFormatter = {
        let f = ISO8601DateFormatter()
        f.formatOptions = [.withInternetDateTime, .withFractionalSeconds]
        return f
    }()
}

extension VersionInfo: Decodable {
    enum CodingKeys: String, CodingKey {
        case cliVersion = "cli_version"
        case goVersion = "go_version"
        case arch
        case buildCommit = "build_commit"
    }
}

extension StatusEntry: Decodable {
    enum CodingKeys: String, CodingKey {
        case id, status, source
        case sourceKind = "source_kind"
        case externalPath = "external_path"
        case readTarget = "read_target"
        case diskUUID = "disk_uuid"
        case diskName = "disk_name"
        case diskMounted = "disk_mounted"
        case diskMountPoint = "disk_mount_point"
        case recordedSizeBytes = "recorded_size_bytes"
        case movedAt = "moved_at"
        case imported
        case checkedAt = "checked_at"
        case repairSafe = "repair_safe"
        case restoreSafe = "restore_safe"
        case warnings
    }
}

extension StatusSummary: Decodable {
    enum CodingKeys: String, CodingKey {
        case total, ok, offline
        case brokenSymlink = "broken_symlink"
        case brokenExternal = "broken_external"
        case brokenBoth = "broken_both"
    }
}
extension StatusReport: Decodable {
    enum CodingKeys: String, CodingKey {
        case entries, summary
        case generatedAt = "generated_at"
    }
}

extension DiskVolume: Decodable {
    enum CodingKeys: String, CodingKey {
        case uuid, name
        case mountPoint = "mount_point"
        case freeBytes = "free_bytes"
        case totalBytes = "total_bytes"
    }
}

extension DiskReport: Decodable {
    enum CodingKeys: String, CodingKey {
        case disks
        case internalVolume = "internal"
        case generatedAt = "generated_at"
    }
}
