import Foundation
import XCTest
@testable import Extmover

/// Contract tests for the `analyze` payload and the allowlist shape of
/// the new diagnostic commands: argv assembled in exactly one place,
/// flag-shaped paths refused before spawn, and bounded depth/node caps.
final class AnalyzeContractTests: XCTestCase {

    // MARK: - Envelope decoding

    func testAnalyzeEnvelopeDecodes() throws {
        let json = """
        {"v":1,"cmd":"analyze","generated_at":"2026-12-20T21:00:00Z",
         "path":"/Users/test/Library","logical_bytes":1000,"file_count":3,
         "dir_count":2,"symlink_count":1,"truncated":true,
         "errs":["/nope: permission denied"],
         "tree":{"name":"Library","path":"/Users/test/Library","kind":"directory",
                 "size_bytes":1000,"other_bytes":250,"other_count":4,
                 "children":[
                   {"name":"Caches","path":"/Users/test/Library/Caches","kind":"directory",
                    "size_bytes":750,"children":[
                      {"name":"big.bin","path":"/Users/test/Library/Caches/big.bin",
                       "kind":"file","size_bytes":750}
                    ]},
                   {"name":"link","path":"/Users/test/Library/link","kind":"symlink",
                    "size_bytes":0}
                 ]}}
        """
        let report = try Contract.decodeAnalyze(Data(json.utf8))
        XCTAssertEqual(report.path, "/Users/test/Library")
        XCTAssertEqual(report.logicalBytes, 1000)
        XCTAssertEqual(report.fileCount, 3)
        XCTAssertEqual(report.dirCount, 2)
        XCTAssertEqual(report.symlinkCount, 1)
        XCTAssertTrue(report.truncated)
        XCTAssertEqual(report.errs, ["/nope: permission denied"])
        XCTAssertEqual(report.tree.sizeBytes, 1000)
        XCTAssertEqual(report.tree.otherBytes, 250)
        XCTAssertEqual(report.tree.otherCount, 4)
        XCTAssertEqual(report.tree.children.count, 2)
        // Children arrive in the CLI's order (size-desc); decoding never
        // re-sorts.
        XCTAssertEqual(report.tree.children[0].name, "Caches")
        XCTAssertEqual(report.tree.children[0].children[0].sizeBytes, 750)
        XCTAssertEqual(report.tree.children[1].kind, "symlink")
    }

    func testAnalyzeEnvelopeOmitsOptionalMembers() throws {
        let json = """
        {"v":1,"cmd":"analyze","generated_at":"2026-12-20T21:00:00Z",
         "path":"/tmp/x","logical_bytes":0,"file_count":0,"dir_count":1,
         "symlink_count":0,
         "tree":{"name":"x","path":"/tmp/x","kind":"directory","size_bytes":0}}
        """
        let report = try Contract.decodeAnalyze(Data(json.utf8))
        XCTAssertFalse(report.truncated)
        XCTAssertTrue(report.errs.isEmpty)
        XCTAssertTrue(report.tree.children.isEmpty)
        XCTAssertEqual(report.tree.otherBytes, 0)
        XCTAssertEqual(report.tree.otherCount, 0)
        // No aggregated remainder means segments are exactly the children.
        XCTAssertTrue(report.tree.segments.isEmpty)
    }

    func testSegmentsAppendAggregatedOther() throws {
        let node = AnalyzeNode(name: "d", path: "/d", kind: "directory", sizeBytes: 10,
                               children: [AnalyzeNode(name: "a", path: "/d/a", kind: "file",
                                                      sizeBytes: 6, children: [],
                                                      otherBytes: 0, otherCount: 0)],
                               otherBytes: 4, otherCount: 2)
        let segments = node.segments
        XCTAssertEqual(segments.count, 2)
        XCTAssertEqual(segments[1].name, "Other")
        XCTAssertEqual(segments[1].sizeBytes, 4)
        XCTAssertEqual(segments[1].otherCount, 2)
    }

    func testWrongCommandEnvelopeFailsClosed() {
        let json = """
        {"v":1,"cmd":"status","generated_at":"2026-12-20T21:00:00Z","entries":[],"summary":{}}
        """
        XCTAssertThrowsError(try Contract.decodeAnalyze(Data(json.utf8)))
    }

    func testUnsupportedVersionFailsClosed() {
        let json = """
        {"v":99,"cmd":"analyze","generated_at":"2026-12-20T21:00:00Z",
         "path":"/tmp/x","logical_bytes":0,"tree":{"name":"x","path":"/tmp/x","kind":"directory","size_bytes":0}}
        """
        XCTAssertThrowsError(try Contract.decodeAnalyze(Data(json.utf8))) { error in
            guard case let ContractError.versionMismatch(expected, received) = error else {
                return XCTFail("expected versionMismatch, got \(error)")
            }
            XCTAssertEqual(expected, 1)
            XCTAssertEqual(received, 99)
        }
    }

    // MARK: - Allowlist shape

    func testAnalyzeArgvAssembly() {
        let command = DiagnosticCommand.analyze(path: "/Users/test/Library", depth: 3, maxNodes: 20_000)
        XCTAssertEqual(command.arguments,
                       ["analyze", "/Users/test/Library", "--depth", "3", "--max-nodes", "20000", "--json"])
    }

    func testAnalyzeClampsDepthAndNodeCap() {
        let wild = DiagnosticCommand.analyze(path: "/x", depth: 999, maxNodes: 9_999_999)
        XCTAssertEqual(wild.arguments, ["analyze", "/x", "--depth", "10", "--max-nodes", "100000", "--json"])
        let tiny = DiagnosticCommand.analyze(path: "/x", depth: 0, maxNodes: 1)
        XCTAssertEqual(tiny.arguments, ["analyze", "/x", "--depth", "1", "--max-nodes", "100", "--json"])
    }

    func testFlagShapedPathIsRefusedBeforeSpawn() {
        let command = DiagnosticCommand.analyze(path: "--json", depth: 3, maxNodes: 100)
        XCTAssertEqual(command.refusedSource, "--json")
        let ok = DiagnosticCommand.analyze(path: "/Users/test", depth: 3, maxNodes: 100)
        XCTAssertNil(ok.refusedSource)
    }

    func testNewReadOnlyCommandsCarryNoUserFlags() {
        XCTAssertEqual(DiagnosticCommand.historyAll.arguments, ["history", "--json"])
        XCTAssertNil(DiagnosticCommand.historyAll.refusedSource)
        XCTAssertEqual(DiagnosticCommand.presetsWithSizes.arguments,
                       ["presets", "--json", "--detected", "--sizes", "--progress-json"])
        XCTAssertNil(DiagnosticCommand.presetsWithSizes.refusedSource)
    }

    func testAnalyzeGetsALongerDeadline() {
        XCTAssertEqual(DiagnosticCommand.analyze(path: "/x", depth: 3, maxNodes: 100).timeoutOverride, 120)
        XCTAssertEqual(DiagnosticCommand.presetsWithSizes.timeoutOverride, 120)
        XCTAssertNil(DiagnosticCommand.verify(source: "/x").timeoutOverride)
        XCTAssertNil(DiagnosticCommand.historyAll.timeoutOverride)
    }
}
