import Foundation

/// The write-operation read models of the CLI's v1 contract: the `move`,
/// `restore`, `repair` (mutating form), and `undo` payloads. Like the
/// diagnostic contract, these are decoding-only — they never spawn the CLI
/// and never render. Paths, timestamps and counts are present only when
/// the CLI emitted them (`omitempty` on the Go side).
///
/// A successful outcome is never inferred from anything but the envelope's
/// own members: `admissible: true` with no `error` is the only success
/// signal. An envelope carrying `error` is always a failure, regardless of
/// what other fields say.
extension Contract {
    /// Validates the envelope, then decodes a `move` payload.
    static func decodeMove(_ data: Data) throws -> MoveReport {
        try checkEnvelope(data, expectedCmd: "move")
        return try JSONDecoder.extmover.decode(MoveReport.self, from: data)
    }

    /// Validates the envelope, then decodes a `restore` payload.
    static func decodeRestore(_ data: Data) throws -> RestoreReport {
        try checkEnvelope(data, expectedCmd: "restore")
        return try JSONDecoder.extmover.decode(RestoreReport.self, from: data)
    }

    /// Validates the envelope, then decodes a mutating `repair` payload.
    /// Distinct from `decodeRepairPlan` (the read-only `--plan` form):
    /// both share the `repair` cmd name, so the consumer must gate on
    /// `dryRun` — a plan payload has `dry_run: true`, a mutating answer
    /// does not carry it (or carries `dry_run: false`).
    static func decodeRepairApply(_ data: Data) throws -> RepairApplyReport {
        try checkEnvelope(data, expectedCmd: "repair")
        return try JSONDecoder.extmover.decode(RepairApplyReport.self, from: data)
    }

    /// Validates the envelope, then decodes an `undo` payload.
    static func decodeUndo(_ data: Data) throws -> UndoReport {
        try checkEnvelope(data, expectedCmd: "undo")
        return try JSONDecoder.extmover.decode(UndoReport.self, from: data)
    }
}

// MARK: - Move

/// The `move` payload. `dryRun` distinguishes a plan preview from an
/// executed move; the app only ever decodes executed moves (`dryRun:
/// false`) because the write seam never sends `--dry-run`.
struct MoveReport: Equatable {
    var dryRun: Bool
    var admissible: Bool
    var error: String?
    var source: String?
    var destination: String?
    var disk: DiskVolume?
    var reclaimWarning: String?

    /// True only when the CLI executed the move: admissible, no error,
    /// and not a dry run.
    var succeeded: Bool {
        admissible && error == nil && !dryRun
    }
}

// MARK: - Restore

/// The `restore` payload. `keptCopy` records whether the external copy
/// was retained — the outcome, not the `--keep` request: drift or a
/// failed removal retains the copy even without the flag. `warnings`
/// carries the engine's non-fatal warnings (a retained copy, a skipped
/// cleanup) that also go to the CLI's stderr.
struct RestoreReport: Equatable {
    var admissible: Bool
    var error: String?
    var entryID: String?
    var source: String?
    var externalPath: String?
    var keptCopy: Bool
    var warnings: [String]

    var succeeded: Bool {
        admissible && error == nil
    }
}

// MARK: - Repair (mutating form)

/// The mutating `repair` payload. Distinct from `RepairPlanReport` (the
/// read-only `--plan` form): this carries the result of an actual relink.
/// The consumer gates on the absence of `dry_run` — a plan payload carries
/// `dry_run: true` and must never be decoded as a mutating answer.
struct RepairApplyReport: Equatable {
    var admissible: Bool
    var error: String?
    var entryID: String?
    var source: String?
    var externalPath: String?
    /// Present only on the read-only `--plan` form. The write seam never
    /// sends `--plan`, so a decoded `dryRun: true` means the envelope is
    /// the wrong shape and must be refused by the caller.
    var dryRun: Bool?

    var succeeded: Bool {
        admissible && error == nil && dryRun != true
    }
}

// MARK: - Undo

/// The `undo` payload. `dryRun` distinguishes a plan preview from an
/// executed undo; the write seam always sends `--apply`, so a decoded
/// `dryRun: true` is the wrong shape. `keptCopy` (present on completed
/// undos only) reports whether the external copy was actually retained —
/// drift or a failed removal — rather than deleted, and `warnings`
/// carries the engine's non-fatal warnings.
struct UndoReport: Equatable {
    var dryRun: Bool
    var admissible: Bool
    var error: String?
    var entryID: String?
    var source: String?
    var destination: String?
    var keptCopy: Bool
    var warnings: [String]

    var succeeded: Bool {
        admissible && error == nil && !dryRun
    }
}

// MARK: - Decoding

extension MoveReport: Decodable {
    enum CodingKeys: String, CodingKey {
        case dryRun = "dry_run"
        case admissible
        case error
        case source
        case destination
        case disk
        case reclaimWarning = "reclaim_warning"
    }

    init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        dryRun = try c.decodeIfPresent(Bool.self, forKey: .dryRun) ?? false
        admissible = try c.decode(Bool.self, forKey: .admissible)
        error = try c.decodeIfPresent(String.self, forKey: .error)
        source = try c.decodeIfPresent(String.self, forKey: .source)
        destination = try c.decodeIfPresent(String.self, forKey: .destination)
        disk = try c.decodeIfPresent(DiskVolume.self, forKey: .disk)
        reclaimWarning = try c.decodeIfPresent(String.self, forKey: .reclaimWarning)
    }
}

extension RestoreReport: Decodable {
    enum CodingKeys: String, CodingKey {
        case admissible
        case error
        case entryID = "entry_id"
        case source
        case externalPath = "external_path"
        case keptCopy = "kept_copy"
        case warnings
    }

    init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        admissible = try c.decode(Bool.self, forKey: .admissible)
        error = try c.decodeIfPresent(String.self, forKey: .error)
        entryID = try c.decodeIfPresent(String.self, forKey: .entryID)
        source = try c.decodeIfPresent(String.self, forKey: .source)
        externalPath = try c.decodeIfPresent(String.self, forKey: .externalPath)
        keptCopy = try c.decodeIfPresent(Bool.self, forKey: .keptCopy) ?? false
        warnings = try c.decodeIfPresent([String].self, forKey: .warnings) ?? []
    }
}

extension RepairApplyReport: Decodable {
    enum CodingKeys: String, CodingKey {
        case admissible
        case error
        case entryID = "entry_id"
        case source
        case externalPath = "external_path"
        case dryRun = "dry_run"
    }

    init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        admissible = try c.decode(Bool.self, forKey: .admissible)
        error = try c.decodeIfPresent(String.self, forKey: .error)
        entryID = try c.decodeIfPresent(String.self, forKey: .entryID)
        source = try c.decodeIfPresent(String.self, forKey: .source)
        externalPath = try c.decodeIfPresent(String.self, forKey: .externalPath)
        dryRun = try c.decodeIfPresent(Bool.self, forKey: .dryRun)
    }
}

extension UndoReport: Decodable {
    enum CodingKeys: String, CodingKey {
        case dryRun = "dry_run"
        case admissible
        case error
        case entryID = "entry_id"
        case source
        case destination
        case keptCopy = "kept_copy"
        case warnings
    }

    init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        dryRun = try c.decodeIfPresent(Bool.self, forKey: .dryRun) ?? false
        admissible = try c.decode(Bool.self, forKey: .admissible)
        error = try c.decodeIfPresent(String.self, forKey: .error)
        entryID = try c.decodeIfPresent(String.self, forKey: .entryID)
        source = try c.decodeIfPresent(String.self, forKey: .source)
        destination = try c.decodeIfPresent(String.self, forKey: .destination)
        keptCopy = try c.decodeIfPresent(Bool.self, forKey: .keptCopy) ?? false
        warnings = try c.decodeIfPresent([String].self, forKey: .warnings) ?? []
    }
}
