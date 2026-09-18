import SwiftUI
import XCTest
@testable import Extmover

/// Accessibility model checks: every state differs in word AND symbol (so
/// nothing is color-only), and each VoiceOver sentence is self-contained.
@MainActor
final class AccessibilityModelTests: XCTestCase {
    private func entry(_ status: EntryStatus) -> StatusEntry {
        StatusEntry(id: "x", status: status, source: "/Users/demo/src/Movies",
                    sourceKind: "symlink", externalPath: "/Volumes/d/Movies",
                    readTarget: "/Volumes/d/Movies", diskUUID: "u", diskName: "Backup SSD",
                    diskMounted: status != .offline, diskMountPoint: nil,
                    recordedSizeBytes: 4096, movedAt: Date(timeIntervalSince1970: 0),
                    imported: false, checkedAt: Date(timeIntervalSince1970: 0),
                    repairSafe: false, restoreSafe: false, warnings: [])
    }

    func testFiveStatesHaveDistinctWordsAndSymbols() {
        let statuses: [EntryStatus] = [.ok, .offline, .brokenSymlink, .brokenExternal, .brokenBoth]
        let chips = statuses.map { StateChip(entry: entry($0)) }
        XCTAssertEqual(Set(chips.map(\.label)).count, 5, "each state has its own word")
        XCTAssertEqual(Set(chips.map(\.symbol)).count, 5, "each state has its own shape (not color-only)")

        for chip in chips {
            XCTAssertTrue(chip.accessibilitySentence.contains(chip.label))
            XCTAssertTrue(chip.accessibilitySentence.contains("Movies"), "sentence names the entry")
        }
    }

    func testVerdictHeaderSumsBrokenStates() {
        let summary = StatusSummary(total: 5, ok: 1, offline: 1, brokenSymlink: 1,
                                    brokenExternal: 1, brokenBoth: 1)
        let verdict = VerdictHeader(summary: summary)
        XCTAssertTrue(verdict.headline.contains("3 broken links"))
        XCTAssertTrue(verdict.subline.contains("decision"), "attention copy explains what broken means")
    }
}
