import Foundation

/// The diagnostic read models of the CLI's v1 contract: the `verify` and
/// `history` payloads. Decoding only — these types never spawn the CLI and
/// never render; they carry exactly what the envelope supplied. Paths,
/// timestamps and counts are present only when the CLI emitted them
/// (`omitempty` on the Go side), and a successful outcome is never inferred
/// from anything but the envelope's own members.
extension Contract {
    /// Validates the envelope, then decodes a `verify` payload.
    static func decodeVerify(_ data: Data) throws -> VerifyReport {
        try checkEnvelope(data, expectedCmd: "verify")
        return try JSONDecoder.extmover.decode(VerifyReport.self, from: data)
    }

    /// Validates the envelope, then decodes a `history` payload.
    static func decodeHistory(_ data: Data) throws -> HistoryReport {
        try checkEnvelope(data, expectedCmd: "history")
        return try JSONDecoder.extmover.decode(HistoryReport.self, from: data)
    }
}

/// One changed node of a verify comparison: the manifest-relative path and
/// the CLI's per-node reasons (size, content, metadata). Details describe
/// the difference; they never quote file content.
struct VerifyDifference: Equatable {
    var path: String
    var details: [String]
}

/// What a verify envelope actually reported. The classification refuses to
/// convert uncertainty into success: an envelope whose `verifiable` is false
/// never left the unverifiable bucket no matter what else it carries, an
/// envelope that carries an `error` is never a match, and only the
/// envelope's own `ok: true` with no error reads as a match.
enum VerifyOutcome: Equatable {
    /// Every node matched the stored manifest (`ok`, `verifiable`).
    case match
    /// The comparison ran and found drift (`verifiable`, `!ok`, no error).
    case differences
    /// No comparison happened: no stored manifest, the source is not
    /// tracked, or the registry itself could not be read — all three are
    /// emitted with `verifiable` false, and `error` names the reason.
    case unverifiable
    /// An explicit failure: the external copy is missing or could not be
    /// read for comparison, or the CLI otherwise reported an error member
    /// on a `verifiable` envelope. An unreadable registry is never this
    /// case: nothing was compared, so it is `unverifiable`.
    case failed
}

/// The `verify` payload: the shared verify result plus the command-level
/// baseline and error members. Optional members mirror the CLI's
/// `omitempty` — absent means the CLI did not supply the fact, never that
/// the fact was false. `ok`, `verifiable` and `files_matched` are always
/// present in a v1 payload and are required here.
struct VerifyReport: Equatable {
    var ok: Bool
    var verifiable: Bool
    var source: String?
    var externalPath: String?
    var manifestPath: String?
    var manifestWrittenAt: Date?
    var filesMatched: Int
    var changed: [VerifyDifference]
    var missing: [String]
    var unexpected: [String]
    /// True only on a `--baseline` envelope, which reports the recorded
    /// baseline — never an integrity verdict.
    var baselineWritten: Bool
    /// Files hashed while writing a baseline; 0 when not supplied.
    var filesHashed: Int
    var error: String?

    var outcome: VerifyOutcome {
        if !verifiable { return .unverifiable }
        if error != nil { return .failed }
        return ok ? .match : .differences
    }
}

/// One journal record: a completed lifecycle operation (move, undo,
/// restore, repair, import), stamped when the operation finished. `event`
/// stays a string so future event kinds keep decoding — additive tolerance
/// applies to values as well as fields.
struct JournalRecord: Equatable {
    var at: Date
    var event: String
    var entryID: String
    var source: String
    var externalPath: String
}

/// The `history` payload: the journal's records oldest first, in the
/// journal's own append order. Decoding never re-sorts, filters or fills
/// in; an empty journal is an empty `events`, not an absence.
struct HistoryReport: Equatable {
    var events: [JournalRecord]
}

// MARK: - Decoding

extension VerifyDifference: Decodable {
    enum CodingKeys: String, CodingKey {
        case path
        /// Required: the CLI always writes per-node reasons for a changed
        /// node; a missing or null `details` is malformed, not empty.
        case details
    }
}

extension VerifyReport: Decodable {
    enum CodingKeys: String, CodingKey {
        case ok, verifiable, source
        case externalPath = "external_path"
        case manifestPath = "manifest_path"
        case manifestWrittenAt = "manifest_written_at"
        case filesMatched = "files_matched"
        case changed, missing, unexpected
        case baselineWritten = "baseline_written"
        case filesHashed = "files_hashed"
        case error
    }

    init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        // Required members: present in every v1 verify payload the CLI
        // writes; their absence or a wrong type is a malformed envelope.
        ok = try c.decode(Bool.self, forKey: .ok)
        verifiable = try c.decode(Bool.self, forKey: .verifiable)
        filesMatched = try c.decode(Int.self, forKey: .filesMatched)
        // Supplied-when-emitted members.
        source = try c.decodeIfPresent(String.self, forKey: .source)
        externalPath = try c.decodeIfPresent(String.self, forKey: .externalPath)
        manifestPath = try c.decodeIfPresent(String.self, forKey: .manifestPath)
        manifestWrittenAt = try c.decodeIfPresent(Date.self, forKey: .manifestWrittenAt)
        // Drift lists are omitted when there is no drift; absent ≡ empty.
        changed = try c.decodeIfPresent([VerifyDifference].self, forKey: .changed) ?? []
        missing = try c.decodeIfPresent([String].self, forKey: .missing) ?? []
        unexpected = try c.decodeIfPresent([String].self, forKey: .unexpected) ?? []
        // `omitempty` on a bool/int: present means the value itself.
        baselineWritten = try c.decodeIfPresent(Bool.self, forKey: .baselineWritten) ?? false
        filesHashed = try c.decodeIfPresent(Int.self, forKey: .filesHashed) ?? 0
        error = try c.decodeIfPresent(String.self, forKey: .error)
    }
}

extension JournalRecord: Decodable {
    enum CodingKeys: String, CodingKey {
        case at, event
        case entryID = "entry_id"
        case source
        case externalPath = "external_path"
    }
}

extension HistoryReport: Decodable {
    enum CodingKeys: String, CodingKey {
        case events
    }
}
