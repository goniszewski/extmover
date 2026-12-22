import XCTest
@testable import Extmover

/// Q01 — verify/history truth under absent counts/times and malformed
/// nested records. Every scenario named by the hunt was reproduced against
/// this decoder and, for the envelope shapes, against the real CLI run in
/// an owned temporary HOME (2026-10-02, extmover built from 55adbcc plus
/// the working tree): a missing optional timestamp, zero events, a
/// malformed identity, unexpected additive fields, the differences exit and
/// unknown verification statuses. All were already safe — the decoder
/// refuses malformed records, carries absence as absence and never reads
/// uncertainty as success — so no product change was made and this file is
/// the retained regression coverage. Envelopes below marked "captured" are
/// verbatim CLI output from that run; their /tmp paths are dead fixture
/// roots. Exit-status handling for the drift exit (stdout carried at exit 1)
/// is pinned by DiagnosticRunnerTests; here the truth in the payload bytes
/// is what is under test.
final class Q01DiagnosticDecodeOptionalFieldsTests: XCTestCase {
    // MARK: - Missing optional timestamp

    /// A match envelope reduced to the three required members: no
    /// manifest_written_at, no paths, no drift lists. Absence decodes as
    /// absence — no timestamp, path, reason or baseline fact is invented,
    /// and the outcome is still the match the envelope itself claims.
    func testBareMatchEnvelopeInventsNoOptionalFacts() throws {
        let verify = try Contract.decodeVerify(Data("""
        {"v":1,"cmd":"verify","generated_at":"2026-10-02T09:00:00Z",
         "ok":true,"verifiable":true,"files_matched":2}
        """.utf8))
        XCTAssertEqual(verify.outcome, .match)
        XCTAssertTrue(verify.ok)
        XCTAssertTrue(verify.verifiable)
        XCTAssertNil(verify.manifestWrittenAt, "no timestamp is invented for an envelope that omits it")
        XCTAssertNil(verify.manifestPath)
        XCTAssertNil(verify.externalPath)
        XCTAssertTrue(verify.changed.isEmpty)
        XCTAssertTrue(verify.missing.isEmpty)
        XCTAssertTrue(verify.unexpected.isEmpty)
        XCTAssertFalse(verify.baselineWritten)
        XCTAssertEqual(verify.filesHashed, 0)
        XCTAssertNil(verify.error)
    }

    /// Captured shape of a verify whose source is not tracked: the CLI
    /// supplies source, files_matched and an error, and omits every path
    /// and the manifest timestamp. The decoder carries exactly that —
    /// no external or manifest fact is filled in.
    func testUntrackedSourceEnvelopeCarriesAbsenceAsAbsence() throws {
        let verify = try Contract.decodeVerify(Data("""
        {"v":1,"cmd":"verify","generated_at":"2026-10-01T23:56:23Z",
         "ok":false,"verifiable":false,
         "source":"/tmp/extmover-q01-repro-83442/home/src/NotTracked",
         "files_matched":0,
         "error":"no registry entry for /tmp/extmover-q01-repro-83442/home/src/NotTracked"}
        """.utf8))
        XCTAssertEqual(verify.outcome, .unverifiable)
        XCTAssertFalse(verify.ok)
        XCTAssertNotNil(verify.source, "the one path the CLI supplied is carried")
        XCTAssertNil(verify.externalPath, "the CLI supplied none, so none appears")
        XCTAssertNil(verify.manifestPath)
        XCTAssertNil(verify.manifestWrittenAt)
        XCTAssertEqual(verify.filesMatched, 0)
    }

    /// The runner fixture's real drift bytes have no baseline timestamp:
    /// drift is still differences, and still not an error member, without
    /// one — the missing optional timestamp never changes the outcome.
    func testDriftWithoutBaselineTimestampIsStillDifferences() throws {
        let verify = try Contract.decodeVerify(Data("""
        {"v":1,"cmd":"verify","generated_at":"2026-09-30T00:00:00Z",
         "ok":false,"verifiable":true,"source":"/tmp/extmover-src",
         "files_matched":1,
         "changed":[{"path":"lake.txt","details":["lake.txt: content changed"]}]}
        """.utf8))
        XCTAssertEqual(verify.outcome, .differences)
        XCTAssertFalse(verify.ok)
        XCTAssertTrue(verify.verifiable)
        XCTAssertNil(verify.manifestWrittenAt)
        XCTAssertNil(verify.error, "drift travels in the lists, not as an error member")
        XCTAssertEqual(verify.changed.map(\.path), ["lake.txt"])
    }

    // MARK: - Zero events

    /// Captured zero-history envelope from a fresh HOME: `events` is an
    /// empty array, and the decoded report is an empty journal — an
    /// absence of records, never an error and never invented ones. The
    /// members appear in the CLI's own order (events last).
    func testZeroEventsEnvelopeDecodesAsEmptyJournal() throws {
        let history = try Contract.decodeHistory(Data("""
        {"v":1,"cmd":"history","generated_at":"2026-10-01T23:56:23Z","events":[]}
        """.utf8))
        XCTAssertTrue(history.events.isEmpty)
    }

    /// The same truth with the payload member ahead of the envelope
    /// members: member order is not part of the contract, and an empty
    /// events list decodes the same regardless of interleaving.
    func testZeroEventsDecodeTheSameInAnyMemberOrder() throws {
        let history = try Contract.decodeHistory(Data("""
        {"events":[],"generated_at":"2026-10-01T23:56:23Z","cmd":"history","v":1}
        """.utf8))
        XCTAssertTrue(history.events.isEmpty)
    }

    // MARK: - Malformed identity

    /// Captured refusal for a stored manifest naming a different entry:
    /// ok false, verifiable false, no source member at all, and the
    /// refusal detail in error. It decodes as unverifiable — no
    /// comparison happened — and never as a pass.
    func testIdentityMismatchEnvelopeDecodesAsUnverifiableRefusal() throws {
        let verify = try Contract.decodeVerify(Data(#"""
        {"v":1,"cmd":"verify","generated_at":"2026-10-01T23:56:48Z",
         "ok":false,"verifiable":false,"files_matched":0,
         "error":"stored manifest belongs to a different entry: /tmp/extmover-q01-repro2/home/Library/Application Support/extmover/manifests/E1Q01.json\n  entry_id: manifest \"FOREIGN-E2\", registry \"E1Q01\"\n  source: manifest \"/tmp/extmover-q01-repro2/home/src/Other\", registry \"/tmp/extmover-q01-repro2/home/src/Photos\"\n  external_path: manifest \"/tmp/extmover-q01-repro2/ext/Other\", registry \"/tmp/extmover-q01-repro2/ext/Photos\"\nrefusing to hold this copy to another entry's baseline. If the current pairing is right, write a fresh baseline: extmover verify <source> --baseline"}
        """#.utf8))
        XCTAssertEqual(verify.outcome, .unverifiable)
        XCTAssertFalse(verify.ok, "an identity refusal is never a pass")
        XCTAssertNil(verify.source, "the refusal envelope carries no paths; none are invented")
        XCTAssertEqual(verify.filesMatched, 0)
        let error = try XCTUnwrap(verify.error)
        XCTAssertTrue(error.contains("belongs to a different entry"))
    }

    /// A journal record whose identity members are malformed — a
    /// non-string entry_id, or a null source — is refused outright, never
    /// coerced into invented history.
    func testJournalRecordWithMalformedIdentityIsRefused() {
        let wrongTypedID = Data("""
        {"v":1,"cmd":"history","generated_at":"2026-10-02T09:01:00Z",
         "events":[{"at":"2026-10-02T09:00:00Z","event":"move","entry_id":42,
                    "source":"/s","external_path":"/e"}]}
        """.utf8)
        XCTAssertThrowsError(try Contract.decodeHistory(wrongTypedID)) { error in
            guard case DecodingError.typeMismatch = error else {
                return XCTFail("expected typeMismatch, got \(error)")
            }
        }
        let nullSource = Data("""
        {"v":1,"cmd":"history","generated_at":"2026-10-02T09:01:01Z",
         "events":[{"at":"2026-10-02T09:00:00Z","event":"move","entry_id":"E1",
                    "source":null,"external_path":"/e"}]}
        """.utf8)
        XCTAssertThrowsError(try Contract.decodeHistory(nullSource)) { error in
            guard case DecodingError.valueNotFound = error else {
                return XCTFail("expected valueNotFound, got \(error)")
            }
        }
    }

    /// A verify difference record missing its per-node reasons is
    /// malformed, not a silently empty one — the refusal names details.
    func testVerifyDifferenceWithoutDetailsIsRefused() {
        let noDetails = Data("""
        {"v":1,"cmd":"verify","generated_at":"2026-10-02T09:02:00Z",
         "ok":false,"verifiable":true,"files_matched":0,
         "changed":[{"path":"lake.txt"}]}
        """.utf8)
        XCTAssertThrowsError(try Contract.decodeVerify(noDetails)) { error in
            guard case DecodingError.keyNotFound(let key, _) = error else {
                return XCTFail("expected keyNotFound, got \(error)")
            }
            XCTAssertEqual(key.stringValue, "details")
        }
    }

    // MARK: - Unexpected additive fields

    /// Unknown members at every nesting level — envelope, verify payload,
    /// difference record, history record — decode away, and a future event
    /// kind keeps decoding because event values are additive too.
    func testAdditiveFieldsAndEventValuesDecodeAway() throws {
        let verify = try Contract.decodeVerify(Data("""
        {"v":1,"cmd":"verify","generated_at":"2026-10-02T09:03:00Z","future_envelope_member":1,
         "ok":true,"verifiable":true,"files_matched":1,
         "source":"/s","external_path":"/e","manifest_path":"/m",
         "manifest_written_at":"2026-10-02T09:00:00Z",
         "future_payload_member":{"note":"additive"},
         "changed":[{"path":"a.txt","details":["a.txt: content changed"],
                     "future_difference_member":true}]}
        """.utf8))
        XCTAssertEqual(verify.outcome, .match)
        XCTAssertEqual(verify.changed.count, 1)
        XCTAssertEqual(verify.changed[0].details, ["a.txt: content changed"])

        let history = try Contract.decodeHistory(Data("""
        {"v":1,"cmd":"history","generated_at":"2026-10-02T09:03:01Z","future_envelope_member":2,
         "events":[{"at":"2026-10-02T09:00:00Z","event":"relocate","entry_id":"E1",
                    "source":"/s","external_path":"/e","future_record_member":7}]}
        """.utf8))
        XCTAssertEqual(history.events.count, 1)
        XCTAssertEqual(history.events[0].event, "relocate", "future event kinds keep decoding")
        XCTAssertEqual(history.events[0].entryID, "E1")
    }

    // MARK: - Unknown verification status

    /// Statuses the v1 CLI never emits but a v1 envelope can carry: a
    /// true ok beside a false verifiable, and a false ok with neither
    /// verifiable nor an error. Both stay in the non-success buckets —
    /// uncertainty is never converted into a match.
    func testContradictoryStatusesNeverReadAsSuccess() throws {
        let okWithoutVerifiable = Data("""
        {"v":1,"cmd":"verify","generated_at":"2026-10-02T09:04:00Z",
         "ok":true,"verifiable":false,"files_matched":0}
        """.utf8)
        let first = try Contract.decodeVerify(okWithoutVerifiable)
        XCTAssertEqual(first.outcome, .unverifiable,
                       "verifiable false refuses the match ok claims")

        let noAnswerAtAll = Data("""
        {"v":1,"cmd":"verify","generated_at":"2026-10-02T09:04:01Z",
         "ok":false,"verifiable":false,"files_matched":0}
        """.utf8)
        let second = try Contract.decodeVerify(noAnswerAtAll)
        XCTAssertEqual(second.outcome, .unverifiable,
                       "no comparison and no reason is still not a pass")
    }
}
