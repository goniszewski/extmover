import XCTest
@testable import Extmover

/// Golden-fixture contract tests: the app must decode the real CLI's v1
/// envelopes (captured from this shift's binary), tolerate unknown additive
/// fields everywhere, and fail closed naming both versions on any other `v`.
final class ContractDecodeTests: XCTestCase {
    func testGoldenVersionEnvelopeDecodes() throws {
        let version = try Contract.decodeVersion(Fixtures.data("version_v1"))
        XCTAssertEqual(version.cliVersion, "e69dd57-dirty-app06")
        XCTAssertEqual(version.arch, "arm64")
        XCTAssertEqual(version.buildCommit, "e69dd57")
        XCTAssertEqual(version.goVersion, "go1.26.6")
    }

    /// All five statuses from the real CLI: ok, offline, broken_symlink,
    /// broken_external, broken_both — plus summary counts.
    func testGoldenStatusEnvelopeRendersAllFiveStates() throws {
        let status = try Contract.decodeStatus(Fixtures.data("status_five_states"))
        XCTAssertEqual(status.entries.map(\.status.rawValue),
                       ["ok", "offline", "broken_symlink", "broken_external", "broken_both"])
        XCTAssertEqual(status.summary.total, 5)
        XCTAssertEqual(status.summary.ok, 1)
        XCTAssertEqual(status.summary.offline, 1)
        XCTAssertEqual(status.summary.brokenSymlink, 1)
        XCTAssertEqual(status.summary.brokenExternal, 1)
        XCTAssertEqual(status.summary.brokenBoth, 1)
        let photos = status.entries[0]
        XCTAssertEqual(photos.sourceName, "Photos")
        XCTAssertTrue(photos.diskMounted)
        XCTAssertEqual(photos.diskName, "extmover-fixture")
        XCTAssertEqual(photos.diskMountPoint, "/Volumes/extmover-fixture", "mounted entry reports its mount point")
        XCTAssertNil(status.entries[1].diskMountPoint, "offline entry reports no mount point")
        XCTAssertFalse(photos.imported)
        let archive = status.entries[1]
        XCTAssertFalse(archive.diskMounted)
        XCTAssertFalse(archive.warningTexts.isEmpty, "offline entries carry the 'external copy not verified' warning")
    }

    /// Additive tolerance: unknown fields at envelope, entry, and summary
    /// level must be ignored without error.
    func testUnknownAdditiveFieldsAreIgnored() throws {
        let status = try Contract.decodeStatus(Fixtures.data("status_additive_fields"))
        XCTAssertEqual(status.entries.count, 5)
        XCTAssertEqual(status.summary.total, 5)
        XCTAssertEqual(status.entries.map(\.status.rawValue),
                       ["ok", "offline", "broken_symlink", "broken_external", "broken_both"])
    }

    /// Fail closed: any `v` other than 1 is refused with both versions named.
    func testVersionMismatchFailsClosedNamingBothVersions() {
        XCTAssertThrowsError(try Contract.decodeVersion(Fixtures.data("version_v2_mismatch"))) { error in
            guard case let .versionMismatch(expected, received) = error as! ContractError else {
                return XCTFail("expected versionMismatch, got \(error)")
            }
            XCTAssertEqual(expected, 1)
            XCTAssertEqual(received, 2)
            XCTAssertTrue(error.localizedDescription.contains("v1"), "message names expected version")
            XCTAssertTrue(error.localizedDescription.contains("v2"), "message names received version")
        }
    }

    func testMissingVersionFieldFailsClosed() throws {
        let data = Data("{\"cmd\":\"version\",\"cli_version\":\"x\"}".utf8)
        XCTAssertThrowsError(try Contract.decodeVersion(data)) { error in
            XCTAssertEqual(error as? ContractError, .missingField("v"))
        }
    }

    func testWrongCmdFailsClosed() throws {
        let data = try Contract.encodeForTest(cmd: "surprise")
        XCTAssertThrowsError(try Contract.decodeStatus(data)) { error in
            guard case .malformed(let message) = error as? ContractError else {
                return XCTFail("expected malformed, got \(error)")
            }
            XCTAssertTrue(message.contains("status"))
        }
    }

    func testGoldenDisksEnvelopeDecodes() throws {
        let disks = try Contract.decodeDisks(Fixtures.data("disks_v1"))
        XCTAssertEqual(disks.disks.count, 1)
        XCTAssertEqual(disks.disks[0].name, "extmover-fixture")
        XCTAssertEqual(disks.disks[0].mountPoint, "/Volumes/extmover-fixture")
        XCTAssertEqual(disks.disks[0].totalBytes, 8347648)
    }
}

private extension Contract {
    /// Builds a well-formed envelope with an arbitrary cmd for negative tests.
    static func encodeForTest(cmd: String) throws -> Data {
        var obj: [String: Any] = ["v": 1, "cmd": cmd, "generated_at": "2026-09-15T12:00:00Z"]
        if cmd == "surprise" { obj["entries"] = [] }
        return try JSONSerialization.data(withJSONObject: obj)
    }
}
