import Foundation

/// One slice of the headline donut chart.
struct DonutSlice: Equatable, Identifiable {
    let id: String
    let label: String
    let bytes: Int64
    /// Share of the used total, 0...1. Slices from DonutSplit always
    /// sum to exactly 1.
    let fraction: Double
}

/// Pure split of the internal disk's used space into "safe to
/// relocate" vs the rest — the donut chart's data. No SwiftUI, no
/// AppState — unit-testable without a window server, like
/// TreemapLayout.
///
/// Guarantees callers rely on:
/// - the reclaimable slice is always first, id "reclaimable";
/// - slice bytes sum to exactly `used`, fractions sum to 1;
/// - reclaimable is clamped to `used` (a 100% reclaimable disk yields
///   a single slice, never a negative remainder);
/// - a non-positive used total or non-positive reclaimable yields nil
///   — no chart, never a degenerate ring.
enum DonutSplit {
    static let reclaimableID = "reclaimable"
    static let restID = "rest"

    static func slices(reclaimable: Int64, used: Int64) -> [DonutSlice]? {
        guard used > 0, reclaimable > 0 else { return nil }
        let clamped = min(reclaimable, used)
        let rest = used - clamped
        var slices = [DonutSlice(id: reclaimableID,
                                 label: "Safe to relocate",
                                 bytes: clamped,
                                 fraction: Double(clamped) / Double(used))]
        if rest > 0 {
            slices.append(DonutSlice(id: restID,
                                     label: "Other used space",
                                     bytes: rest,
                                     fraction: Double(rest) / Double(used)))
        }
        return slices
    }
}
