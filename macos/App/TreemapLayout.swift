import CoreGraphics
import Foundation

/// One weighted item to lay out in a treemap.
struct TreemapItem: Equatable {
    let id: String
    let weight: Double
}

/// A laid-out rectangle for one item.
struct TreemapRect: Equatable {
    let id: String
    let rect: CGRect
}

/// Squarified treemap layout (Bruls, Huizing & van Wijk): rectangles
/// sized by weight, arranged to keep aspect ratios near 1. Pure
/// computation — no SwiftUI, no AppState — so it is unit-testable
/// without a window server.
///
/// Guarantees callers rely on:
/// - every input with weight > 0 gets exactly one rect, inside `bounds`;
/// - rects never overlap and together cover the weighted area
///   proportionally (area share == weight share, up to float rounding);
/// - zero-weight items get no rect;
/// - empty input returns empty output.
enum TreemapLayout {
    /// Lays out items (already sorted descending by weight by the caller
    /// for stable, largest-first placement) inside bounds.
    static func layout(items: [TreemapItem], in bounds: CGRect) -> [TreemapRect] {
        let weighted = items.filter { $0.weight > 0 }
        guard !weighted.isEmpty, bounds.width > 0, bounds.height > 0 else { return [] }
        let total = weighted.reduce(0) { $0 + $1.weight }
        guard total > 0 else { return [] }

        // Scale weights so their sum equals the bounds area; then every
        // rect's area is directly its weight.
        let area = bounds.width * bounds.height
        let scale = area / total
        var remaining = weighted.map { (id: $0.id, area: $0.weight * scale) }
        var rects: [TreemapRect] = []
        var free = bounds

        while !remaining.isEmpty {
            // Choose the row orientation: lay the row along the shorter
            // side of the free rect.
            let shortSide = min(free.width, free.height)
            let row = takeRow(from: &remaining, shortSide: shortSide)
            let rowArea = row.reduce(0) { $0 + $1.area }
            let thickness = rowArea / shortSide

            var offset: CGFloat = 0
            for item in row {
                let length = item.area / thickness
                let rect: CGRect
                if free.width >= free.height {
                    // Row runs vertically along the left edge.
                    rect = CGRect(x: free.minX, y: free.minY + offset,
                                  width: thickness, height: length)
                } else {
                    // Row runs horizontally along the top edge.
                    rect = CGRect(x: free.minX + offset, y: free.minY,
                                  width: length, height: thickness)
                }
                rects.append(TreemapRect(id: item.id, rect: rect))
                offset += length
            }

            // Shrink the free rect by the consumed row.
            if free.width >= free.height {
                free = CGRect(x: free.minX + thickness, y: free.minY,
                              width: free.width - thickness, height: free.height)
            } else {
                free = CGRect(x: free.minX, y: free.minY + thickness,
                              width: free.width, height: free.height - thickness)
            }
        }
        return rects
    }

    /// Takes the leading items that form the best (lowest worst-aspect-
    /// ratio) row against the given short side, removing them from
    /// `remaining`. Always takes at least one item.
    private static func takeRow(from remaining: inout [(id: String, area: Double)],
                                shortSide: CGFloat) -> [(id: String, area: Double)] {
        guard shortSide > 0, !remaining.isEmpty else {
            return remaining.isEmpty ? [] : [remaining.removeFirst()]
        }
        var row: [(id: String, area: Double)] = [remaining.removeFirst()]
        var best = worstAspect(row: row, shortSide: shortSide)
        while let candidate = remaining.first {
            let extended = row + [candidate]
            let aspect = worstAspect(row: extended, shortSide: shortSide)
            if aspect <= best {
                row = extended
                best = aspect
                remaining.removeFirst()
            } else {
                break
            }
        }
        return row
    }

    /// The worst (largest) aspect ratio in a row laid along shortSide.
    private static func worstAspect(row: [(id: String, area: Double)],
                                    shortSide: CGFloat) -> Double {
        let rowArea = row.reduce(0) { $0 + $1.area }
        guard rowArea > 0, shortSide > 0 else { return .infinity }
        let thickness = rowArea / Double(shortSide)
        guard thickness > 0 else { return .infinity }
        var worst = 0.0
        for item in row {
            let length = item.area / thickness
            guard length > 0 else { continue }
            let aspect = max(thickness / length, length / thickness)
            worst = max(worst, aspect)
        }
        return worst
    }
}
