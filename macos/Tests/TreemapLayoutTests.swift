import CoreGraphics
import XCTest
@testable import Extmover

/// Treemap layout invariants: area proportionality, containment, no
/// overlap, and degenerate-input handling. Pure computation, no window
/// server needed.
final class TreemapLayoutTests: XCTestCase {
    private let bounds = CGRect(x: 0, y: 0, width: 400, height: 300)

    func testEmptyInputProducesNoRects() {
        XCTAssertTrue(TreemapLayout.layout(items: [], in: bounds).isEmpty)
    }

    func testZeroWeightItemsGetNoRect() {
        let rects = TreemapLayout.layout(items: [
            TreemapItem(id: "a", weight: 0),
            TreemapItem(id: "b", weight: 10),
        ], in: bounds)
        XCTAssertEqual(rects.count, 1)
        XCTAssertEqual(rects.first?.id, "b")
    }

    func testSingleItemFillsBounds() {
        let rects = TreemapLayout.layout(items: [TreemapItem(id: "only", weight: 5)], in: bounds)
        XCTAssertEqual(rects.count, 1)
        let rect = rects[0].rect
        XCTAssertEqual(rect.width, bounds.width, accuracy: 0.001)
        XCTAssertEqual(rect.height, bounds.height, accuracy: 0.001)
    }

    func testAreaShareMatchesWeightShare() {
        let items = [
            TreemapItem(id: "big", weight: 60),
            TreemapItem(id: "mid", weight: 30),
            TreemapItem(id: "small", weight: 10),
        ]
        let rects = TreemapLayout.layout(items: items, in: bounds)
        XCTAssertEqual(rects.count, 3)
        let totalArea = bounds.width * bounds.height
        for item in items {
            let rect = rects.first { $0.id == item.id }!.rect
            let share = (rect.width * rect.height) / totalArea
            XCTAssertEqual(share, item.weight / 100, accuracy: 0.02,
                           "area share for \(item.id) must match weight share")
        }
    }

    func testRectsStayInsideBoundsAndDoNotOverlap() {
        let items = (1...12).map { TreemapItem(id: "item\($0)", weight: Double($0 * $0)) }
        let rects = TreemapLayout.layout(items: items, in: bounds)
        XCTAssertEqual(rects.count, items.count)
        for rect in rects {
            XCTAssertTrue(bounds.contains(rect.rect), "\(rect.id) escaped bounds: \(rect.rect)")
        }
        for i in rects.indices {
            for j in (i + 1)..<rects.count {
                let intersection = rects[i].rect.intersection(rects[j].rect)
                XCTAssertTrue(intersection.isNull || intersection.width * intersection.height < 0.01,
                              "\(rects[i].id) overlaps \(rects[j].id)")
            }
        }
    }

    func testDegenerateBoundsProduceNoRects() {
        let items = [TreemapItem(id: "a", weight: 1)]
        XCTAssertTrue(TreemapLayout.layout(items: items, in: CGRect(x: 0, y: 0, width: 0, height: 100)).isEmpty)
        XCTAssertTrue(TreemapLayout.layout(items: items, in: CGRect(x: 0, y: 0, width: 100, height: 0)).isEmpty)
    }

    func testExtremeWeightRatioStillLayOut() {
        // One dominant segment and many tiny ones must not produce
        // negative or NaN rectangles.
        var items = [TreemapItem(id: "huge", weight: 1_000_000)]
        items.append(contentsOf: (1...20).map { TreemapItem(id: "tiny\($0)", weight: 1) })
        let rects = TreemapLayout.layout(items: items, in: bounds)
        XCTAssertEqual(rects.count, items.count)
        for rect in rects {
            XCTAssertFalse(rect.rect.width.isNaN || rect.rect.height.isNaN)
            XCTAssertGreaterThanOrEqual(rect.rect.width, 0)
            XCTAssertGreaterThanOrEqual(rect.rect.height, 0)
        }
    }
}
