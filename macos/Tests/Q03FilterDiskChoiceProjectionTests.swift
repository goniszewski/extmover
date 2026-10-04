import XCTest
@testable import Extmover

/// Q03 filter disk-choice projection: parity pins for the single-pass
/// `ManagerFilter.diskProjection(in:)` that serves both the Manager's disk
/// picker (distinct rows) and its disk cards (per-disk link counts). The
/// consolidation may not move any observable result: counts stay
/// full-snapshot totals (never narrowed by a filter), picker rows stay
/// distinct by UUID in first-seen order, and every per-disk count must
/// equal the naive count it replaced — including while a filter hides
/// every row or a selected disk has vanished. No CLI, no filesystem.
final class Q03FilterDiskChoiceProjectionTests: XCTestCase {
    private let report = try! Contract.decodeStatus(Fixtures.data("status_five_states"))
    private let mountedDiskUUID = "1E4398AA-2412-4BA7-9F64-65B8799B7F98"
    private let goneDiskUUID = "0F00D-BEEF-0000-0000-0000-NOTMOUNTED"

    /// The pre-consolidation definition, kept verbatim as the parity oracle.
    private func naiveCount(_ uuid: String, in entries: [StatusEntry]) -> Int {
        entries.filter { $0.diskUUID == uuid }.count
    }

    private func entry(id: String, status: EntryStatus, diskUUID: String,
                       diskName: String, mounted: Bool) -> StatusEntry {
        StatusEntry(id: id, status: status, source: "/h/\(id)", sourceKind: "symlink",
                    externalPath: "/d/\(id)", readTarget: "/d/\(id)", diskUUID: diskUUID,
                    diskName: diskName, diskMounted: mounted, diskMountPoint: nil,
                    recordedSizeBytes: 4096, movedAt: Date(timeIntervalSince1970: 0),
                    imported: false, checkedAt: Date(timeIntervalSince1970: 0),
                    repairSafe: false, restoreSafe: false, warnings: [])
    }

    private func report(_ entries: [StatusEntry]) -> StatusReport {
        StatusReport(entries: entries,
                     summary: StatusSummary(total: entries.count, ok: 0, offline: 0,
                                            brokenSymlink: 0, brokenExternal: 0,
                                            brokenBoth: 0),
                     generatedAt: Date(timeIntervalSince1970: 0))
    }

    // MARK: Parity — projection counts equal the naive snapshot counts

    func testEveryDiskCountMatchesTheNaiveSnapshotCount() {
        let projection = ManagerFilter.diskProjection(in: report)
        let uuids = Set(report.entries.map(\.diskUUID))
        for uuid in uuids {
            XCTAssertEqual(projection.linkCount(forDiskUUID: uuid),
                           naiveCount(uuid, in: report.entries),
                           "count parity for \(uuid)")
        }
        XCTAssertEqual(projection.linkCount(forDiskUUID: "not-in-snapshot"), 0,
                       "a disk outside the snapshot has no tracked links")
        XCTAssertEqual(projection.disks.map(\.uuid).count, uuids.count,
                       "one projection row per distinct disk")
    }

    // MARK: Offline disk — unmounted but tracked stays a picker row with its count

    func testOfflineDiskStaysTrackedAndCounted() {
        let projection = ManagerFilter.diskProjection(in: report)
        XCTAssertEqual(projection.disks.first { $0.uuid == goneDiskUUID },
                       ManagerDisk(uuid: goneDiskUUID, name: "Gone-Disk", isMounted: false),
                       "a sleeping disk stays a picker row")
        XCTAssertEqual(projection.linkCount(forDiskUUID: goneDiskUUID), 1,
                       "the sleeping disk's single entry is counted")
        XCTAssertEqual(projection.linkCount(forDiskUUID: mountedDiskUUID), 4)
    }

    // MARK: All disks — counts sum to the snapshot total

    func testDiskCountsSumToTheFullSnapshotTotal() {
        let projection = ManagerFilter.diskProjection(in: report)
        let sum = projection.disks.reduce(0) {
            $0 + projection.linkCount(forDiskUUID: $1.uuid)
        }
        XCTAssertEqual(sum, report.entries.count)
        XCTAssertEqual(sum, report.summary.total)
    }

    // MARK: Duplicate names, different UUIDs — identity is the UUID

    func testSameNamedDisksStayDistinctWithSeparateCounts() {
        let twins = report([
            entry(id: "t1", status: .ok, diskUUID: "uuid-one", diskName: "Backup",
                  mounted: true),
            entry(id: "t2", status: .ok, diskUUID: "uuid-two", diskName: "Backup",
                  mounted: true),
            entry(id: "t3", status: .ok, diskUUID: "uuid-two", diskName: "Backup",
                  mounted: true),
        ])
        let projection = ManagerFilter.diskProjection(in: twins)
        XCTAssertEqual(projection.disks.map(\.uuid), ["uuid-one", "uuid-two"],
                       "first-seen order, one row per UUID despite equal names")
        XCTAssertEqual(projection.linkCount(forDiskUUID: "uuid-one"), 1)
        XCTAssertEqual(projection.linkCount(forDiskUUID: "uuid-two"), 2)
    }

    // MARK: Filtered zero — counts never narrow with the filter

    func testCountsIgnoreAnActiveFilterThatHidesEveryRow() {
        let filter = ManagerFilter(query: "no/such/path/anywhere")
        XCTAssertTrue(filter.apply(to: report).isEmpty, "the filter hides every row")
        let projection = ManagerFilter.diskProjection(in: report)
        for uuid in Set(report.entries.map(\.diskUUID)) {
            XCTAssertEqual(projection.linkCount(forDiskUUID: uuid),
                           naiveCount(uuid, in: report.entries),
                           "counts stay full-snapshot while the list shows zero rows")
        }
    }

    // MARK: Selected missing disk — the projection is filter-blind

    func testProjectionIsUnaffectedByAVanishedDiskSelection() {
        let filter = ManagerFilter(diskUUID: "not-in-snapshot")
        XCTAssertTrue(filter.apply(to: report).isEmpty,
                      "the stale selection hides every row")
        let projection = ManagerFilter.diskProjection(in: report)
        XCTAssertEqual(projection.disks, ManagerFilter.trackedDisks(in: report),
                       "the picker's rows do not follow the selection")
        let reconciled = filter.reconciled(to: report)
        XCTAssertNil(reconciled.diskUUID, "reconciliation still heals the selection")
        XCTAssertEqual(reconciled.apply(to: report).count, report.entries.count)
    }

    // MARK: Structural parity with the projection it replaced

    func testProjectionDisksEqualTrackedDisksAndRepeatStably() {
        let projection = ManagerFilter.diskProjection(in: report)
        XCTAssertEqual(projection.disks, ManagerFilter.trackedDisks(in: report))
        XCTAssertEqual(ManagerFilter.diskProjection(in: report), projection,
                       "the projection is a deterministic function of the snapshot")
        XCTAssertEqual(ManagerDiskProjection.empty.disks, [])
        XCTAssertEqual(ManagerDiskProjection.empty.linkCount(forDiskUUID: mountedDiskUUID), 0)
    }
}
