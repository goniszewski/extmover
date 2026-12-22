import XCTest
@testable import Extmover

/// Donut split invariants: byte and fraction conservation, clamping,
/// and degenerate-input handling. Pure computation, no window server.
final class DonutSplitTests: XCTestCase {
    func testSlicesConserveBytesAndFractions() {
        let slices = DonutSplit.slices(reclaimable: 37_500_000_000, used: 727_950_000_000)
        XCTAssertEqual(slices?.count, 2)
        guard let slices else { return XCTFail("expected slices") }

        XCTAssertEqual(slices.map(\.id), [DonutSplit.reclaimableID, DonutSplit.restID])
        XCTAssertEqual(slices.reduce(Int64(0)) { $0 + $1.bytes }, 727_950_000_000,
                       "slice bytes must sum to exactly the used total")
        XCTAssertEqual(slices.reduce(0.0) { $0 + $1.fraction }, 1.0, accuracy: 0.000001,
                       "fractions must sum to 1")
        XCTAssertEqual(slices[0].label, "Safe to relocate")
        XCTAssertEqual(slices[1].label, "Other used space")
        XCTAssertEqual(slices[0].bytes, 37_500_000_000)
        XCTAssertEqual(slices[1].bytes, 727_950_000_000 - 37_500_000_000)
    }

    func testReclaimableIsClampedToUsed() {
        // More reclaimable than used (impossible on a real disk, but the
        // model must never emit a negative remainder).
        let slices = DonutSplit.slices(reclaimable: 900, used: 500)
        XCTAssertEqual(slices?.count, 1,
                       "a fully reclaimable disk yields a single slice")
        XCTAssertEqual(slices?.first?.bytes, 500)
        XCTAssertEqual(slices?.first?.fraction, 1.0)
    }

    func testExactFitYieldsSingleSlice() {
        let slices = DonutSplit.slices(reclaimable: 500, used: 500)
        XCTAssertEqual(slices?.count, 1)
        XCTAssertEqual(slices?.first?.id, DonutSplit.reclaimableID)
    }

    func testDegenerateInputsYieldNoChart() {
        XCTAssertNil(DonutSplit.slices(reclaimable: 0, used: 500),
                     "nothing reclaimable means no chart")
        XCTAssertNil(DonutSplit.slices(reclaimable: -5, used: 500))
        XCTAssertNil(DonutSplit.slices(reclaimable: 100, used: 0),
                     "an empty disk means no chart")
        XCTAssertNil(DonutSplit.slices(reclaimable: 100, used: -1))
    }

    func testTinyReclaimableStillRenders() {
        // 101 KB against ~728 GB (the HuggingFace-only case): the slice
        // exists even when its arc is a sliver.
        let slices = DonutSplit.slices(reclaimable: 101_000, used: 727_950_000_000)
        XCTAssertEqual(slices?.count, 2)
        XCTAssertEqual(slices?.first?.bytes, 101_000)
        XCTAssertGreaterThan(slices?.first?.fraction ?? 0, 0)
    }
}
