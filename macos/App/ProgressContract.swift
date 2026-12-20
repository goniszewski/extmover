import Foundation

/// Structured progress event emitted by the CLI during move/restore/undo
/// when `--progress-json` is passed. Matches the Go `mover.ProgressEvent`
/// JSON shape. Events arrive as NDJSON lines on the child's stderr.
struct ProgressEvent: Equatable, Decodable {
    var phase: String
    var bytesDone: Int64
    var bytesTotal: Int64
    var filesDone: Int64
    var filesTotal: Int64
    var currentFile: String?
    var message: String?

    enum CodingKeys: String, CodingKey {
        case phase
        case bytesDone = "bytes_done"
        case bytesTotal = "bytes_total"
        case filesDone = "files_done"
        case filesTotal = "files_total"
        case currentFile = "current_file"
        case message
    }

    /// Fraction complete (0.0–1.0) based on bytes, or files when bytes
    /// are unknown. Returns nil when no total is known yet.
    var fraction: Double? {
        if bytesTotal > 0 {
            return min(Double(bytesDone) / Double(bytesTotal), 1.0)
        }
        if filesTotal > 0 {
            return min(Double(filesDone) / Double(filesTotal), 1.0)
        }
        return nil
    }

    /// Human-readable phase label.
    var phaseLabel: String {
        switch phase {
        case "preflight": return "Checking…"
        case "manifest": return "Scanning…"
        case "copy": return "Copying…"
        case "verify": return "Verifying…"
        case "publish": return "Publishing…"
        case "register": return "Registering…"
        case "reclaim": return "Cleaning up…"
        case "completed": return "Done"
        default: return phase.capitalized
        }
    }

    /// Detail line mirroring the rival pattern: `843 KB of 2 MB` +
    /// `50.3 MB/s · 28 sec left`.
    var detailLine: String {
        var parts: [String] = []
        if bytesTotal > 0 {
            parts.append("\(formatBytes(bytesDone)) of \(formatBytes(bytesTotal))")
        } else if filesTotal > 0 {
            parts.append("\(filesDone) of \(filesTotal) files")
        }
        if let msg = message, !msg.isEmpty {
            parts.append(msg)
        }
        return parts.joined(separator: " · ")
    }

    private func formatBytes(_ n: Int64) -> String {
        ByteCountFormatter.string(fromByteCount: n, countStyle: .file)
    }
}

/// Incremental NDJSON line parser. Feed it raw Data chunks from a pipe;
/// it extracts complete newline-terminated lines and returns them.
/// Partial lines are buffered until the next chunk completes them.
final class NDJSONLineParser {
    private var buffer = Data()

    /// Append a chunk and return any complete lines (without newlines).
    func append(_ chunk: Data) -> [Data] {
        buffer.append(chunk)
        var lines: [Data] = []
        while let range = buffer.firstRange(of: Data([0x0A])) {
            let line = buffer.subdata(in: 0..<range.lowerBound)
            buffer.removeSubrange(0...range.lowerBound)
            if !line.isEmpty {
                lines.append(line)
            }
        }
        return lines
    }

    /// Flush any remaining buffered data as a final line.
    func flush() -> Data? {
        guard !buffer.isEmpty else { return nil }
        let line = buffer
        buffer.removeAll()
        return line
    }
}

private extension Data {
    func firstRange(of needle: Data) -> Range<Int>? {
        guard !needle.isEmpty, count >= needle.count else { return nil }
        for i in 0...count - needle.count {
            if subdata(in: i..<i + needle.count) == needle {
                return i..<i + needle.count
            }
        }
        return nil
    }
}
