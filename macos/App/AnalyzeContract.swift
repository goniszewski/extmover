import Foundation

/// Read models for the CLI's `analyze` payload — a structured,
/// size-annotated directory tree (the "what's taking space?" data).
/// Decoding only: these types never spawn the CLI and never render.
/// Optional members mirror the CLI's `omitempty` — absent means the CLI
/// did not supply the fact, never that the fact was false.
struct AnalyzeNode: Equatable {
    var name: String
    var path: String
    /// directory|file|symlink|other — the CLI's vocabulary, kept raw so a
    /// newer CLI's kinds keep decoding.
    var kind: String
    var sizeBytes: Int64
    var children: [AnalyzeNode]
    /// Aggregated children the CLI did not record (depth limit or node
    /// cap); rendered as an "everything else" segment. Absent ≡ none.
    var otherBytes: Int64
    var otherCount: Int64

    var isDirectory: Bool { kind == "directory" }

    /// Children plus the aggregated remainder as one renderable list.
    var segments: [AnalyzeNode] {
        guard otherCount > 0 else { return children }
        return children + [AnalyzeNode(
            name: "Other",
            path: path,
            kind: "other",
            sizeBytes: otherBytes,
            children: [],
            otherBytes: 0,
            otherCount: otherCount
        )]
    }
}

/// The `analyze` payload: totals for the whole walked tree plus the
/// recorded tree. `logicalBytes` always covers everything walked, even
/// when `truncated` aggregated parts of the tree.
struct AnalyzeReport: Equatable {
    var path: String
    var logicalBytes: Int64
    var fileCount: Int64
    var dirCount: Int64
    var symlinkCount: Int64
    var truncated: Bool
    var errs: [String]
    var tree: AnalyzeNode
}

extension Contract {
    /// Validates the envelope, then decodes an `analyze` payload.
    static func decodeAnalyze(_ data: Data) throws -> AnalyzeReport {
        try checkEnvelope(data, expectedCmd: "analyze")
        return try JSONDecoder.extmover.decode(AnalyzeReport.self, from: data)
    }
}

// MARK: - Decoding

extension AnalyzeNode: Decodable {
    enum CodingKeys: String, CodingKey {
        case name, path, kind
        case sizeBytes = "size_bytes"
        case children
        case otherBytes = "other_bytes"
        case otherCount = "other_count"
    }

    init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        name = try c.decode(String.self, forKey: .name)
        path = try c.decode(String.self, forKey: .path)
        kind = try c.decode(String.self, forKey: .kind)
        sizeBytes = try c.decode(Int64.self, forKey: .sizeBytes)
        children = try c.decodeIfPresent([AnalyzeNode].self, forKey: .children) ?? []
        otherBytes = try c.decodeIfPresent(Int64.self, forKey: .otherBytes) ?? 0
        otherCount = try c.decodeIfPresent(Int64.self, forKey: .otherCount) ?? 0
    }
}

extension AnalyzeReport: Decodable {
    enum CodingKeys: String, CodingKey {
        case path
        case logicalBytes = "logical_bytes"
        case fileCount = "file_count"
        case dirCount = "dir_count"
        case symlinkCount = "symlink_count"
        case truncated, errs, tree
    }

    init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        path = try c.decode(String.self, forKey: .path)
        logicalBytes = try c.decode(Int64.self, forKey: .logicalBytes)
        fileCount = try c.decodeIfPresent(Int64.self, forKey: .fileCount) ?? 0
        dirCount = try c.decodeIfPresent(Int64.self, forKey: .dirCount) ?? 0
        symlinkCount = try c.decodeIfPresent(Int64.self, forKey: .symlinkCount) ?? 0
        truncated = try c.decodeIfPresent(Bool.self, forKey: .truncated) ?? false
        errs = try c.decodeIfPresent([String].self, forKey: .errs) ?? []
        tree = try c.decode(AnalyzeNode.self, forKey: .tree)
    }
}
