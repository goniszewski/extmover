import XCTest
@testable import Extmover

/// Q01 filter-projection reduction: pure snapshot parity for the Manager's
/// filter pass. The reduction hoists the query normalization (whitespace
/// trim) from per-entry evaluation inside `includes` to a single
/// normalization per `apply` pass. Behavior must not move at all, so every
/// test here pins exact observable results — entry-ID snapshots and the
/// pass-vs-entrywise-predicate agreement — and must hold identically on
/// the unhoisted and hoisted implementations. No CLI, no filesystem.
final class Q01FilterProjectionReductionTests: XCTestCase {
    private let report = try! Contract.decodeStatus(Fixtures.data("status_five_states"))
    private let mountedDiskUUID = "1E4398AA-2412-4BA7-9F64-65B8799B7F98"
    private let goneDiskUUID = "0F00D-BEEF-0000-0000-0000-NOTMOUNTED"

    private static let snapshotIDs = [
        "01K5ZQ00000000000000000001", // ok,       extmover-fixture (mounted)
        "01K5ZQ00000000000000000002", // offline,  Gone-Disk (unmounted)
        "01K5ZQ00000000000000000003", // broken_symlink
        "01K5ZQ00000000000000000004", // broken_external
        "01K5ZQ00000000000000000005", // broken_both
    ]
    private static let attentionIDs = [
        "01K5ZQ00000000000000000003",
        "01K5ZQ00000000000000000004",
        "01K5ZQ00000000000000000005",
    ]
    private static let mountedDiskIDs = [
        "01K5ZQ00000000000000000001",
        "01K5ZQ00000000000000000003",
        "01K5ZQ00000000000000000004",
        "01K5ZQ00000000000000000005",
    ]

    private func ids(_ entries: [StatusEntry]) -> [String] {
        entries.map(\.id)
    }

    /// The core parity invariant: the filter pass (`apply`) and the
    /// per-entry predicate (`includes`) select exactly the same entries in
    /// the same order for every criterion combination. Hoisting the trim
    /// into the pass may not move this agreement.
    private func assertPassMatchesEntryPredicate(
        _ filter: ManagerFilter, file: StaticString = #filePath, line: UInt = #line
    ) {
        let snapshotFilter = filter
        let passed = ids(filter.apply(to: report))
        XCTAssertEqual(passed, ids(report.entries.filter { filter.includes($0) }),
                       "apply pass and per-entry predicate disagree for \(filter)",
                       file: file, line: line)
        XCTAssertEqual(filter, snapshotFilter,
                       "applying a filter must never mutate it",
                       file: file, line: line)
        XCTAssertEqual(filter.apply(to: report).map(\.id), passed,
                       "repeated application is stable",
                       file: file, line: line)
        XCTAssertEqual(filter.apply(to: report.entries).map(\.id), passed,
                       "entry-array and report overloads agree",
                       file: file, line: line)
    }

    // MARK: Empty and whitespace-only query

    func testEmptyQueryShowsTheFullSnapshotInOrder() {
        let visible = ManagerFilter().apply(to: report)
        XCTAssertEqual(ids(visible), Self.snapshotIDs)
        XCTAssertEqual(visible.count, report.summary.total, "full-snapshot total is preserved")
        assertPassMatchesEntryPredicate(ManagerFilter())
    }

    func testWhitespaceOnlyQueryNormalizesToNoFilter() {
        for query in ["", " ", "\t", "  \n\t "] {
            let filter = ManagerFilter(query: query)
            XCTAssertEqual(ids(filter.apply(to: report)), Self.snapshotIDs,
                           "query '\(query)' is inert")
            XCTAssertFalse(filter.isActive, "query '\(query)' never activates the filter")
            assertPassMatchesEntryPredicate(filter)
        }
    }

    // MARK: Scope: all versus attention (sleeping stays out of attention)

    func testAllScopeKeepsEveryEntryAndAttentionKeepsOnlyBroken() {
        XCTAssertEqual(ids(ManagerFilter(scope: .all).apply(to: report)), Self.snapshotIDs)
        let attention = ManagerFilter(scope: .needsAttention).apply(to: report)
        XCTAssertEqual(ids(attention), Self.attentionIDs)
        XCTAssertEqual(attention.count, report.summary.brokenCount,
                       "attention count tracks the snapshot's own broken total")
        XCTAssertFalse(attention.contains { $0.status == .offline },
                       "a sleeping entry is offline, not attention-worthy")
        XCTAssertFalse(attention.contains { $0.status == .ok })
        assertPassMatchesEntryPredicate(ManagerFilter(scope: .all))
        assertPassMatchesEntryPredicate(ManagerFilter(scope: .needsAttention))
    }

    // MARK: Disk UUID selection (mounted, unmounted-but-tracked, vanished)

    func testMountedDiskSelectionSnapshot() {
        let filter = ManagerFilter(diskUUID: mountedDiskUUID)
        XCTAssertEqual(ids(filter.apply(to: report)), Self.mountedDiskIDs)
        XCTAssertTrue(filter.isActive)
        assertPassMatchesEntryPredicate(filter)
    }

    func testUnmountedButTrackedDiskSelectionSnapshot() {
        let filter = ManagerFilter(diskUUID: goneDiskUUID)
        XCTAssertEqual(ids(filter.apply(to: report)),
                       ["01K5ZQ00000000000000000002"],
                       "a sleeping disk's entries stay selectable under All")
        assertPassMatchesEntryPredicate(filter)
    }

    func testVanishedDiskSelectionHidesThenReconciliationRestores() {
        let filter = ManagerFilter(diskUUID: "not-in-snapshot")
        XCTAssertTrue(filter.apply(to: report).isEmpty, "stale selection hides every row")
        assertPassMatchesEntryPredicate(filter)

        let reconciled = filter.reconciled(to: report)
        XCTAssertNil(reconciled.diskUUID, "a disk the snapshot forgot clears its selection")
        XCTAssertEqual(ids(reconciled.apply(to: report)), Self.snapshotIDs,
                       "reconciliation shows the snapshot again")
        XCTAssertEqual(reconciled.scope, .all)
        XCTAssertEqual(reconciled.query, "")
    }

    func testReconciliationClearsOnlyTheDiskSelection() {
        let filter = ManagerFilter(scope: .needsAttention, diskUUID: "not-in-snapshot",
                                   query: "  Movies ")
        let reconciled = filter.reconciled(to: report)
        XCTAssertNil(reconciled.diskUUID)
        XCTAssertEqual(reconciled.scope, .needsAttention)
        XCTAssertEqual(reconciled.query, "  Movies ", "only the disk selection clears")
        XCTAssertEqual(ids(reconciled.apply(to: report)),
                       ["01K5ZQ00000000000000000003"])
        assertPassMatchesEntryPredicate(reconciled)
    }

    // MARK: Source/target literal match, case and trim identity

    func testQueryMatchesSourceOrTargetLiteralSnapshots() {
        let expectations: [(query: String, ids: [String])] = [
            ("src/Movies", ["01K5ZQ00000000000000000003"]),            // source path
            ("extmover-fixture/docs", ["01K5ZQ00000000000000000003"]), // external target path
            ("PHOTOS", ["01K5ZQ00000000000000000001"]),                // case-insensitive literal
            ("photos", ["01K5ZQ00000000000000000001"]),
            ("Gone-Disk/archive", ["01K5ZQ00000000000000000002"]),     // sleeping row via target path
            ("app06", Self.snapshotIDs),                               // source substring everywhere
            ("no/such/path/anywhere", []),                             // exact empty result
        ]
        for expectation in expectations {
            let filter = ManagerFilter(query: expectation.query)
            XCTAssertEqual(ids(filter.apply(to: report)), expectation.ids,
                           "query '\(expectation.query)'")
            XCTAssertEqual(filter.query, expectation.query,
                           "filtering never rewrites the stored query")
            assertPassMatchesEntryPredicate(filter)
        }
    }

    func testSurroundingWhitespaceTrimIdentityIsPreserved() {
        let trimmed = ManagerFilter(query: "Music")
        let padded = ManagerFilter(query: "  \t Music \n ")
        XCTAssertEqual(ids(padded.apply(to: report)), ids(trimmed.apply(to: report)),
                       "padded query normalizes to the trimmed needle")
        XCTAssertEqual(padded.query, "  \t Music \n ", "the raw query identity is untouched")
        XCTAssertTrue(padded.isActive)
        assertPassMatchesEntryPredicate(padded)
    }

    // MARK: Composed criteria and the pass/predicate agreement matrix

    func testCriteriaComposeWithExactParityAcrossTheMatrix() {
        let scopes: [ManagerScope] = [.all, .needsAttention]
        let disks: [String?] = [nil, mountedDiskUUID, goneDiskUUID, "not-in-snapshot"]
        let queries = ["", "   ", "Music", "  Music  ", "PHOTOS", "archive", "no/such/path"]
        for scope in scopes {
            for disk in disks {
                for query in queries {
                    assertPassMatchesEntryPredicate(
                        ManagerFilter(scope: scope, diskUUID: disk, query: query))
                }
            }
        }
    }

    func testComposedScopeDiskAndQuerySnapshot() {
        let filter = ManagerFilter(scope: .needsAttention, diskUUID: mountedDiskUUID,
                                   query: "Music")
        XCTAssertEqual(ids(filter.apply(to: report)), ["01K5ZQ00000000000000000004"])
        assertPassMatchesEntryPredicate(filter)
    }

    // MARK: Disk picker projection stays snapshot-bound

    func testTrackedDisksStayDistinctInSnapshotOrderRegardlessOfFilter() {
        let disks = ManagerFilter.trackedDisks(in: report)
        XCTAssertEqual(disks, [
            ManagerDisk(uuid: mountedDiskUUID, name: "extmover-fixture", isMounted: true),
            ManagerDisk(uuid: goneDiskUUID, name: "Gone-Disk", isMounted: false),
        ])
        XCTAssertEqual(disks.map(\.uuid).count, Set(disks.map(\.uuid)).count,
                       "one picker row per disk")
        XCTAssertEqual(report.entries.count, report.summary.total,
                       "the snapshot's own total is the reference")
    }
}
