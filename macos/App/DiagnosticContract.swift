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

    /// Validates the envelope, then decodes a `repair --plan` payload (the
    /// read-only repair-center read model; its `dry_run` is true by
    /// contract, and the consumer gates on that — decoding carries it).
    static func decodeRepairPlan(_ data: Data) throws -> RepairPlanReport {
        try checkEnvelope(data, expectedCmd: "repair")
        return try JSONDecoder.extmover.decode(RepairPlanReport.self, from: data)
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

/// The `repair --plan` payload: the repair-center read model for one
/// filtered source (the app only ever asks for the selected entry).
/// `dry_run` is present in every v1 plan payload and marks the read-only
/// form; the consumer refuses an envelope that lacks or contradicts it,
/// because a `repair` answer without it could be a mutating command's
/// payload.
struct RepairPlanReport: Equatable {
    var dryRun: Bool
    var entries: [RepairPlanEntry]
}

/// One registry entry's repair-center read model. `state` and `status`
/// stay raw strings: the CLI's state set is its vocabulary, and a newer
/// CLI's additional states keep decoding so the consumer can name them
/// verbatim instead of mistaking them for a known verdict.
struct RepairPlanEntry: Equatable {
    var id: String
    var state: String
    var status: String
    var source: String
    var externalPath: String
    /// What the source symlink points at; absent when it is not a symlink.
    var linkTarget: String?
    var diskUUID: String
    var diskName: String
    var diskMounted: Bool
    /// The offered actions with exact paths and byte counts. Only offered
    /// actions are listed (plus forget-entry, always unavailable).
    var actions: [RepairPlanAction]
    /// Evidence of interrupted operations; absent ≡ none.
    var residue: [RepairPlanResidue]
    /// The entry's most recent journal record; absent when it has none.
    var lastEvent: RepairPlanLastEvent?
    var warnings: [String]?

    var warningTexts: [String] { warnings ?? [] }
}

/// One action the plan offers (or refuses with its reason), exactly as the
/// CLI listed it: `recreate-link`, `restore-source`, `reveal`,
/// `forget-entry` today — the raw string keeps future actions decodable.
struct RepairPlanAction: Equatable {
    var action: String
    var available: Bool
    var reason: String?
    var note: String?
    var paths: [String]
    var bytes: Int64
}

/// One piece of interrupted-operation evidence, reported read-only.
struct RepairPlanResidue: Equatable {
    var kind: String
    var path: String
    var bytes: Int64
    var note: String?
}

/// The plan's citation of the entry's most recent journal record.
struct RepairPlanLastEvent: Equatable {
    var event: String
    var at: Date
    var externalPath: String?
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

extension RepairPlanReport: Decodable {
    enum CodingKeys: String, CodingKey {
        case dryRun = "dry_run"
        case entries
    }

    init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        // Present in every v1 plan payload: their absence is malformed.
        dryRun = try c.decode(Bool.self, forKey: .dryRun)
        entries = try c.decode([RepairPlanEntry].self, forKey: .entries)
    }
}

extension RepairPlanEntry: Decodable {
    enum CodingKeys: String, CodingKey {
        case id, state, status, source
        case externalPath = "external_path"
        case linkTarget = "link_target"
        case diskUUID = "disk_uuid"
        case diskName = "disk_name"
        case diskMounted = "disk_mounted"
        case actions
        case residue
        case lastEvent = "last_event"
        case warnings
    }

    init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        // Required recorded and live members (the CLI writes them for every
        // entry, and `actions` without `omitempty` is always present).
        id = try c.decode(String.self, forKey: .id)
        state = try c.decode(String.self, forKey: .state)
        status = try c.decode(String.self, forKey: .status)
        source = try c.decode(String.self, forKey: .source)
        externalPath = try c.decode(String.self, forKey: .externalPath)
        diskUUID = try c.decode(String.self, forKey: .diskUUID)
        diskName = try c.decode(String.self, forKey: .diskName)
        diskMounted = try c.decode(Bool.self, forKey: .diskMounted)
        actions = try c.decode([RepairPlanAction].self, forKey: .actions)
        // `omitempty` members: absent ≡ none.
        linkTarget = try c.decodeIfPresent(String.self, forKey: .linkTarget)
        residue = try c.decodeIfPresent([RepairPlanResidue].self, forKey: .residue) ?? []
        lastEvent = try c.decodeIfPresent(RepairPlanLastEvent.self, forKey: .lastEvent)
        warnings = try c.decodeIfPresent([String].self, forKey: .warnings)
    }
}

extension RepairPlanAction: Decodable {
    enum CodingKeys: String, CodingKey {
        case action, available, reason, note, paths, bytes
    }

    init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        action = try c.decode(String.self, forKey: .action)
        available = try c.decode(Bool.self, forKey: .available)
        reason = try c.decodeIfPresent(String.self, forKey: .reason)
        note = try c.decodeIfPresent(String.self, forKey: .note)
        paths = try c.decodeIfPresent([String].self, forKey: .paths) ?? []
        bytes = try c.decodeIfPresent(Int64.self, forKey: .bytes) ?? 0
    }
}

extension RepairPlanResidue: Decodable {
    enum CodingKeys: String, CodingKey {
        case kind, path, bytes, note
    }

    init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        kind = try c.decode(String.self, forKey: .kind)
        path = try c.decode(String.self, forKey: .path)
        bytes = try c.decode(Int64.self, forKey: .bytes)
        note = try c.decodeIfPresent(String.self, forKey: .note)
    }
}

extension RepairPlanLastEvent: Decodable {
    enum CodingKeys: String, CodingKey {
        case event, at
        case externalPath = "external_path"
    }
}
