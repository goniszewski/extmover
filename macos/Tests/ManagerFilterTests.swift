import XCTest
@testable import Extmover

/// Filter tests over the golden status fixture the app itself renders
/// (status_five_states.json: 1 ok, 1 offline, and one entry per broken
/// state), plus a synthetic two-disk snapshot pair for the refresh/remount
/// reconciliation lifecycle. Every filter here is pure — no CLI, no
/// filesystem.
final class ManagerFilterTests: XCTestCase {
    private let report = try! Contract.decodeStatus(Fixtures.data("status_five_states"))
    private let mountedDiskUUID = "1E4398AA-2412-4BA7-9F64-65B8799B7F98"
    private let goneDiskUUID = "0F00D-BEEF-0000-0000-0000-NOTMOUNTED"

    private func ids(_ entries: [StatusEntry]) -> [String] {
        entries.map(\.id)
    }

    private func entry(id: String, status: EntryStatus, diskUUID: String,
                       source: String, target: String) -> StatusEntry {
        StatusEntry(id: id, status: status, source: source, sourceKind: "symlink",
                    externalPath: target, readTarget: target, diskUUID: diskUUID,
                    diskName: "Disk-\(diskUUID)", diskMounted: true, diskMountPoint: nil,
                    recordedSizeBytes: 4096, movedAt: Date(timeIntervalSince1970: 0),
                    imported: false, checkedAt: Date(timeIntervalSince1970: 0),
                    repairSafe: false, restoreSafe: false, warnings: [])
    }

    // MARK: Scope (attention filtering)

    func testNeedsAttentionKeepsOnlyBrokenStates() {
        let visible = ManagerFilter(scope: .needsAttention).apply(to: report)
        XCTAssertEqual(ids(visible),
                       ["01K5ZQ00000000000000000003",
                        "01K5ZQ00000000000000000004",
                        "01K5ZQ00000000000000000005"],
                       "one entry per broken state, in snapshot order")
        XCTAssertFalse(visible.contains { $0.status == .offline },
                       "a sleeping entry is offline, not attention-worthy")
        XCTAssertFalse(visible.contains { $0.status == .ok })
        XCTAssertEqual(visible.count, report.summary.brokenCount,
                       "attention scope count tracks the snapshot's own broken total")
    }

    func testAllScopeKeepsEveryEntryInSnapshotOrder() {
        let visible = ManagerFilter().apply(to: report)
        XCTAssertEqual(ids(visible), ids(report.entries))
    }

    func testScopeLabelsAreDistinctAndSpeakable() {
        let labels = ManagerScope.allCases.map(\.label)
        XCTAssertEqual(Set(labels).count, ManagerScope.allCases.count)
        XCTAssertEqual(labels, ["All", "Needs attention"])
    }

    // MARK: Disk selection and path query

    func testDiskSelectionFiltersByUUID() {
        let onMounted = ManagerFilter(diskUUID: mountedDiskUUID).apply(to: report)
        XCTAssertEqual(Set(ids(onMounted)),
                       ["01K5ZQ00000000000000000001",
                        "01K5ZQ00000000000000000003",
                        "01K5ZQ00000000000000000004",
                        "01K5ZQ00000000000000000005"])
        let onGone = ManagerFilter(diskUUID: goneDiskUUID).apply(to: report)
        XCTAssertEqual(ids(onGone), ["01K5ZQ00000000000000000002"],
                       "an unmounted disk's sleeping entries stay selectable")
    }

    func testQueryMatchesSourceOrTargetLiteral() {
        XCTAssertEqual(ids(ManagerFilter(query: "src/Movies").apply(to: report)),
                       ["01K5ZQ00000000000000000003"], "matches the source path")
        XCTAssertEqual(ids(ManagerFilter(query: "extmover-fixture/docs").apply(to: report)),
                       ["01K5ZQ00000000000000000003"], "matches the external target path")
        XCTAssertEqual(ids(ManagerFilter(query: "PHOTOS").apply(to: report)),
                       ["01K5ZQ00000000000000000001"], "case-insensitive literal")
        XCTAssertEqual(ids(ManagerFilter(query: "Gone-Disk/archive").apply(to: report)),
                       ["01K5ZQ00000000000000000002"],
                       "a path query can surface Sleeping rows under All")
    }

    func testWhitespaceOnlyQueryDoesNotFilter() {
        XCTAssertEqual(ids(ManagerFilter(query: "   \n\t ").apply(to: report)),
                       ids(report.entries))
    }

    func testDiskAndQueryCompose() {
        let filter = ManagerFilter(diskUUID: mountedDiskUUID, query: "Music")
        let visible = filter.apply(to: report)
        XCTAssertEqual(ids(visible), ["01K5ZQ00000000000000000004"])
        XCTAssertEqual(filter.apply(to: report), visible, "composing is deterministic")
        XCTAssertTrue(filter.isActive)
    }

    func testNoMatchYieldsEmptyAndActiveFilter() {
        let filter = ManagerFilter(query: "no/such/path/anywhere")
        XCTAssertTrue(filter.apply(to: report).isEmpty)
        XCTAssertTrue(filter.isActive)
    }

    func testDefaultFilterIsInactiveAndShowsAll() {
        let filter = ManagerFilter()
        XCTAssertFalse(filter.isActive)
        XCTAssertEqual(filter.apply(to: report).count, report.entries.count)
    }

    // MARK: Snapshot totals stay separate from filtered counts

    func testFilteredCountsStaySeparateFromSnapshotTotals() {
        let all = ManagerFilter().apply(to: report)
        let attention = ManagerFilter(scope: .needsAttention).apply(to: report)
        XCTAssertEqual(all.count, report.summary.total)
        XCTAssertEqual(attention.count, report.summary.brokenCount)
        XCTAssertEqual(report, report,
                       "sanity: the report itself is untouched by filtering")
    }

    func testApplyingTheFilterLeavesTheSnapshotUnchanged() {
        let before = report
        _ = ManagerFilter(scope: .needsAttention, diskUUID: mountedDiskUUID,
                          query: "fixture").apply(to: report)
        XCTAssertEqual(report, before, "filtering is read-only over the snapshot")
    }

    // MARK: Refresh / remount / removal reconciliation

    func testReconciledKeepsAKnownDiskSelection() {
        let filter = ManagerFilter(diskUUID: mountedDiskUUID)
        XCTAssertEqual(filter.reconciled(to: report), filter)
        XCTAssertEqual(ManagerFilter().reconciled(to: report), ManagerFilter())
    }

    func testReconciledKeepsUnmountedButStillTrackedDisk() {
        let filter = ManagerFilter(scope: .needsAttention, diskUUID: goneDiskUUID,
                                   query: "archive")
        let reconciled = filter.reconciled(to: report)
        XCTAssertEqual(reconciled.diskUUID, goneDiskUUID,
                       "unmounted but still tracked — the selection stays")
        XCTAssertEqual(reconciled.scope, .needsAttention)
        XCTAssertEqual(reconciled.query, "archive")
    }

    func testReconciledClearsOnlyAnUnknownDisk() {
        XCTAssertNil(ManagerFilter(diskUUID: "not-in-snapshot").reconciled(to: report).diskUUID)
    }

    func testVanishedDiskSelectionFallsBackToEverything() {
        let filter = ManagerFilter(diskUUID: "not-in-snapshot")
        XCTAssertTrue(filter.apply(to: report).isEmpty, "stale selection hides every row…")
        XCTAssertTrue(filter.reconciled(to: report).apply(to: report).count == report.entries.count,
                      "…and reconciliation shows the snapshot again")
    }

    func testRefreshLifecycleDiskVanishingBetweenSnapshots() {
        let before = StatusReport(
            entries: [
                entry(id: "a", status: .ok, diskUUID: "disk-a", source: "/h/a", target: "/d/a"),
                entry(id: "b", status: .brokenSymlink, diskUUID: "disk-b", source: "/h/b", target: "/d/b"),
            ],
            summary: StatusSummary(total: 2, ok: 1, offline: 0, brokenSymlink: 1,
                                   brokenExternal: 0, brokenBoth: 0),
            generatedAt: Date(timeIntervalSince1970: 0))
        let afterRemoval = StatusReport(
            entries: [entry(id: "a", status: .ok, diskUUID: "disk-a", source: "/h/a", target: "/d/a")],
            summary: StatusSummary(total: 1, ok: 1, offline: 0, brokenSymlink: 0,
                                   brokenExternal: 0, brokenBoth: 0),
            generatedAt: Date(timeIntervalSince1970: 1))

        var filter = ManagerFilter(diskUUID: "disk-b")
        XCTAssertEqual(ids(filter.apply(to: before)), ["b"])
        filter = filter.reconciled(to: afterRemoval)
        XCTAssertNil(filter.diskUUID, "disk-b was forgotten; its selection clears")
        XCTAssertEqual(ids(filter.apply(to: afterRemoval)), ["a"],
                       "the list shows the refreshed snapshot instead of hiding empty")
    }

    // MARK: Disk picker read model

    func testTrackedDisksAreDistinctInSnapshotOrder() {
        let disks = ManagerFilter.trackedDisks(in: report)
        XCTAssertEqual(disks, [
            ManagerDisk(uuid: mountedDiskUUID, name: "extmover-fixture", isMounted: true),
            ManagerDisk(uuid: goneDiskUUID, name: "Gone-Disk", isMounted: false),
        ])
        XCTAssertEqual(Set(disks.map(\.uuid)).count, disks.count, "one picker row per disk")
    }

    func testTrackedDisksMountedFlagWinsOverUnmountedEntry() {
        let mixed = StatusReport(
            entries: [
                entry(id: "x", status: .offline, diskUUID: "disk-a", source: "/h/x", target: "/d/x"),
                entry(id: "y", status: .ok, diskUUID: "disk-a", source: "/h/y", target: "/d/y"),
            ],
            summary: StatusSummary(total: 2, ok: 1, offline: 1, brokenSymlink: 0,
                                   brokenExternal: 0, brokenBoth: 0),
            generatedAt: Date(timeIntervalSince1970: 0))
        XCTAssertEqual(ManagerFilter.trackedDisks(in: mixed),
                       [ManagerDisk(uuid: "disk-a", name: "Disk-disk-a", isMounted: true)])
    }
}
