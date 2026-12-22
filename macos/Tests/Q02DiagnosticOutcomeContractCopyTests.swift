import XCTest
@testable import Extmover

/// The verify outcome contract, pinned to what the v1 envelope actually
/// emits for the cases a registry problem produces. The classification
/// doc on `VerifyOutcome` used to claim an unreadable registry is a
/// `.failed`; every real registry-unreadable envelope carries
/// `verifiable: false` and is therefore `.unverifiable` — these envelopes
/// were captured from the bundled CLI (contract v1, built at 9a4213a)
/// against an owned temporary registry, with only the volatile absolute
/// fixture path normalized. The classifier itself never changed: the pin
/// keeps the corrected doc and the behavior from drifting apart again.
final class Q02DiagnosticOutcomeContractCopyTests: XCTestCase {
    /// `registry.Load` failed to parse the registry file: the CLI reports
    /// the parse error with `verifiable: false` — no comparison happened,
    /// so the outcome is unverifiable, never an explicit failure.
    func testRegistryParseFailureIsUnverifiable() throws {
        let verify = try Contract.decodeVerify(Data(Self.registryParseFailure.utf8))
        XCTAssertEqual(verify.outcome, .unverifiable)
        XCTAssertFalse(verify.ok, "a registry parse failure is never a pass")
        XCTAssertFalse(verify.verifiable, "the registry could not be read, so nothing was compared")
        let error = try XCTUnwrap(verify.error)
        XCTAssertTrue(error.contains("parse registry"), "error names the registry failure: \(error)")
    }

    /// A registry file that cannot be opened at all (here: permission
    /// denied) is the same bucket: `verifiable: false`, `error` names the
    /// read failure. Unreadable is unverifiable, not failed.
    func testRegistryReadFailureIsUnverifiable() throws {
        let verify = try Contract.decodeVerify(Data(Self.registryReadFailure.utf8))
        XCTAssertEqual(verify.outcome, .unverifiable)
        XCTAssertFalse(verify.verifiable)
        let error = try XCTUnwrap(verify.error)
        XCTAssertTrue(error.contains("read registry"), "error names the registry failure: \(error)")
        XCTAssertTrue(error.contains("permission denied"))
    }

    /// The readable-registry control from the same capture: an untracked
    /// source is refused with `verifiable: false` — the pre-existing
    /// unverifiable bucket the corrected doc also names.
    func testUntrackedSourceIsUnverifiable() throws {
        let verify = try Contract.decodeVerify(Data(Self.untrackedSource.utf8))
        XCTAssertEqual(verify.outcome, .unverifiable)
        XCTAssertFalse(verify.verifiable)
        let error = try XCTUnwrap(verify.error)
        XCTAssertTrue(error.contains("no registry entry for"), "error names the refusal: \(error)")
    }

    /// Serialized behavior is unchanged by the doc correction: the real
    /// parse-failure envelope decodes field-for-field, with no manifest
    /// facts or drift lists invented around the failure.
    func testRegistryParseFailureEnvelopeDecodesFieldForField() throws {
        let verify = try Contract.decodeVerify(Data(Self.registryParseFailure.utf8))
        XCTAssertFalse(verify.ok)
        XCTAssertFalse(verify.verifiable)
        XCTAssertEqual(verify.source, "/tmp/extmover-q02/home/src/Anything")
        XCTAssertNil(verify.externalPath, "the CLI names no external path before the registry is read")
        XCTAssertNil(verify.manifestPath)
        XCTAssertNil(verify.manifestWrittenAt)
        XCTAssertEqual(verify.filesMatched, 0)
        XCTAssertTrue(verify.changed.isEmpty)
        XCTAssertTrue(verify.missing.isEmpty)
        XCTAssertTrue(verify.unexpected.isEmpty)
        XCTAssertFalse(verify.baselineWritten)
        XCTAssertEqual(verify.filesHashed, 0)
        XCTAssertEqual(
            verify.error,
            "parse registry: invalid character 't' looking for beginning of object key string")
    }

    /// Additive tolerance holds on the failure envelope too: an unknown
    /// member decodes away and the outcome is still unverifiable.
    func testAdditiveFieldOnRegistryFailureStaysUnverifiable() throws {
        var obj = try JSONSerialization.jsonObject(with: Data(Self.registryParseFailure.utf8))
            as! [String: Any]
        obj["future_envelope_field"] = 42
        let data = try JSONSerialization.data(withJSONObject: obj)
        let verify = try Contract.decodeVerify(data)
        XCTAssertEqual(verify.outcome, .unverifiable)
        XCTAssertEqual(verify.filesMatched, 0)
    }

    /// The other three buckets from minimal real-shape envelopes, so this
    /// file is the complete outcome table the corrected docs describe: a
    /// match is ok without error, drift is !ok without an error member,
    /// and a failed comparison is a `verifiable` envelope whose error says
    /// the external copy is gone.
    func testMatchDifferencesAndFailedBuckets() throws {
        let match = try Contract.decodeVerify(Data("""
        {"v":1,"cmd":"verify","generated_at":"2026-10-03T00:08:55Z","ok":true,"verifiable":true,
         "source":"/tmp/extmover-q02/home/src/Photos","files_matched":3}
        """.utf8))
        XCTAssertEqual(match.outcome, .match)

        let differences = try Contract.decodeVerify(Data("""
        {"v":1,"cmd":"verify","generated_at":"2026-10-03T00:08:56Z","ok":false,"verifiable":true,
         "source":"/tmp/extmover-q02/home/src/Photos","files_matched":2,
         "changed":[{"path":"lake.txt","details":["lake.txt: content changed"]}]}
        """.utf8))
        XCTAssertEqual(differences.outcome, .differences)

        let failed = try Contract.decodeVerify(Data(Self.offlineCopy.utf8))
        XCTAssertEqual(failed.outcome, .failed)
        XCTAssertTrue(failed.verifiable, "the comparison ran; the copy is what failed")
    }
}

private extension Q02DiagnosticOutcomeContractCopyTests {
    /// Captured `verify --json` with a registry file containing invalid
    /// JSON (`{ this is not json`), owned temporary HOME.
    static let registryParseFailure = """
    {
      "v": 1,
      "cmd": "verify",
      "generated_at": "2026-10-03T00:08:51Z",
      "ok": false,
      "verifiable": false,
      "source": "/tmp/extmover-q02/home/src/Anything",
      "files_matched": 0,
      "error": "parse registry: invalid character 't' looking for beginning of object key string"
    }
    """

    /// Captured with the registry file's permissions removed (chmod 000);
    /// the fixture-home path in the error is normalized.
    static let registryReadFailure = """
    {
      "v": 1,
      "cmd": "verify",
      "generated_at": "2026-10-03T00:09:04Z",
      "ok": false,
      "verifiable": false,
      "source": "/tmp/extmover-q02/home/src/Anything",
      "files_matched": 0,
      "error": "read registry: open /tmp/extmover-q02/home/Library/Application Support/extmover/registry.json: permission denied"
    }
    """

    /// Captured with a readable empty registry and an unregistered source.
    static let untrackedSource = """
    {
      "v": 1,
      "cmd": "verify",
      "generated_at": "2026-10-03T00:09:04Z",
      "ok": false,
      "verifiable": false,
      "source": "/tmp/extmover-q02/home/src/Anything",
      "files_matched": 0,
      "error": "no registry entry for /tmp/extmover-q02/home/src/Anything"
    }
    """

    /// Shape of the captured disk-detached envelope (the comparison ran:
    /// the registry was read and the manifest loaded, the external copy
    /// itself is missing).
    static let offlineCopy = """
    {
      "v": 1,
      "cmd": "verify",
      "generated_at": "2026-10-03T00:09:10Z",
      "ok": false,
      "verifiable": true,
      "files_matched": 0,
      "error": "external copy not found: /Volumes/extmover-fixture/extmover/Photos"
    }
    """
}
