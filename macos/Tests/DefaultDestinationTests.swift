import XCTest
@testable import Extmover

/// Default destination selection invariants: the stored default wins
/// while mounted, stale stores fall back truthfully, and the automatic
/// rules (only disk, then fullest) hold. Pure computation.
final class DefaultDestinationTests: XCTestCase {
    private func disk(_ uuid: String, free: Int64) -> DiskVolume {
        DiskVolume(uuid: uuid, name: uuid, mountPoint: "/Volumes/\(uuid)",
                   freeBytes: free, totalBytes: 1_000)
    }

    func testStoredDefaultWinsWhileMounted() {
        let disks = [disk("A", free: 100), disk("B", free: 9_000)]
        // B is fuller, but the stored default A must win.
        XCTAssertEqual(DefaultDestination.pick(storedUUID: "A", disks: disks)?.uuid, "A")
    }

    func testStaleStoredDefaultFallsBackToFullest() {
        let disks = [disk("A", free: 100), disk("B", free: 9_000)]
        XCTAssertEqual(DefaultDestination.pick(storedUUID: "UNPLUGGED", disks: disks)?.uuid, "B",
                       "a default whose disk is no longer mounted must not block Quick move")
    }

    func testEmptyOrNilStoreMeansAutomatic() {
        let disks = [disk("A", free: 100), disk("B", free: 9_000)]
        XCTAssertEqual(DefaultDestination.pick(storedUUID: "", disks: disks)?.uuid, "B")
        XCTAssertEqual(DefaultDestination.pick(storedUUID: nil, disks: disks)?.uuid, "B")
    }

    func testSingleDiskIsPickedWithoutAStore() {
        let disks = [disk("ONLY", free: 5)]
        XCTAssertEqual(DefaultDestination.pick(storedUUID: nil, disks: disks)?.uuid, "ONLY")
        XCTAssertEqual(DefaultDestination.pick(storedUUID: "", disks: disks)?.uuid, "ONLY")
    }

    func testAutomaticPickIsTheFullestDisk() {
        let disks = [disk("A", free: 100), disk("B", free: 9_000), disk("C", free: 500)]
        XCTAssertEqual(DefaultDestination.pick(storedUUID: nil, disks: disks)?.uuid, "B")
    }

    func testNoDisksMeansNil() {
        XCTAssertNil(DefaultDestination.pick(storedUUID: "A", disks: []))
        XCTAssertNil(DefaultDestination.pick(storedUUID: nil, disks: []))
    }
}
