import Foundation

/// Preset read models from the CLI's `presets --json` contract.
/// Used for native-config guidance cards (Gap 9): when a preset with
/// `method: "native-config"` is detected on the system, the UI shows a
/// guidance card explaining how to relocate via the tool's own settings
/// rather than via symlink.

struct PresetReport: Equatable {
    var presets: [Preset]
    var detected: [DetectedPreset]
}

struct Preset: Equatable {
    var id: String
    var name: String
    var description: String
    var category: String
    var method: String
    var paths: [String]
    var nativeConfigHint: String?
    var regenerable: Bool
    var warning: String?

    /// True when this preset should be relocated via the tool's own
    /// configuration rather than via symlink.
    var isNativeConfig: Bool { method == "native-config" }
}

struct DetectedPreset: Equatable {
    var id: String
    var name: String
    var description: String
    var category: String
    var method: String
    var paths: [String]
    var foundPath: String
    var nativeConfigHint: String?
    var regenerable: Bool
    var warning: String?
    var sizeBytes: Int64?

    var isNativeConfig: Bool { method == "native-config" }
}

extension Contract {
    /// Decodes the `presets --json` envelope.
    static func decodePresets(_ data: Data) throws -> PresetReport {
        try checkEnvelope(data, expectedCmd: "presets")
        return try JSONDecoder.extmover.decode(PresetReport.self, from: data)
    }
}

// MARK: - Decoding

extension PresetReport: Decodable {
    enum CodingKeys: String, CodingKey {
        case presets, detected
    }

    init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        presets = try c.decodeIfPresent([Preset].self, forKey: .presets) ?? []
        detected = try c.decodeIfPresent([DetectedPreset].self, forKey: .detected) ?? []
    }
}

extension Preset: Decodable {
    enum CodingKeys: String, CodingKey {
        case id, name, description, category, method, paths
        case nativeConfigHint = "native_config_hint"
        case regenerable, warning
    }

    init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        id = try c.decode(String.self, forKey: .id)
        name = try c.decode(String.self, forKey: .name)
        description = try c.decode(String.self, forKey: .description)
        category = try c.decode(String.self, forKey: .category)
        method = try c.decode(String.self, forKey: .method)
        paths = try c.decodeIfPresent([String].self, forKey: .paths) ?? []
        nativeConfigHint = try c.decodeIfPresent(String.self, forKey: .nativeConfigHint)
        regenerable = try c.decodeIfPresent(Bool.self, forKey: .regenerable) ?? false
        warning = try c.decodeIfPresent(String.self, forKey: .warning)
    }
}

extension DetectedPreset: Decodable {
    enum CodingKeys: String, CodingKey {
        case id, name, description, category, method, paths
        case foundPath = "found_path"
        case nativeConfigHint = "native_config_hint"
        case regenerable, warning
        case sizeBytes = "size_bytes"
    }

    init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        id = try c.decode(String.self, forKey: .id)
        name = try c.decode(String.self, forKey: .name)
        description = try c.decode(String.self, forKey: .description)
        category = try c.decode(String.self, forKey: .category)
        method = try c.decode(String.self, forKey: .method)
        paths = try c.decodeIfPresent([String].self, forKey: .paths) ?? []
        foundPath = try c.decode(String.self, forKey: .foundPath)
        nativeConfigHint = try c.decodeIfPresent(String.self, forKey: .nativeConfigHint)
        regenerable = try c.decodeIfPresent(Bool.self, forKey: .regenerable) ?? false
        warning = try c.decodeIfPresent(String.self, forKey: .warning)
        sizeBytes = try c.decodeIfPresent(Int64.self, forKey: .sizeBytes)
    }
}
