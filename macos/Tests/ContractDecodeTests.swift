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

    /// Fail closed: an envelope with no `cmd` member at all is refused,
    /// exactly like a missing `v` — a payload with no command identity
    /// must never decode as anything. (This failed open before: the old
    /// `if let cmd = …` check skipped validation when the key was absent.)
    func testMissingCmdFailsClosed() throws {
        let data = Data("{\"v\":1,\"generated_at\":\"2026-09-15T12:00:00Z\",\"entries\":[],\"summary\":{\"total\":0,\"ok\":0,\"offline\":0,\"broken_symlink\":0,\"broken_external\":0,\"broken_both\":0}}".utf8)
        XCTAssertThrowsError(try Contract.decodeStatus(data)) { error in
            XCTAssertEqual(error as? ContractError, .missingField("cmd"))
        }
    }

    /// Fail closed: a non-string `cmd` is malformed, never silently
    /// accepted.
    func testNonStringCmdFailsClosed() throws {
        let data = Data("{\"v\":1,\"cmd\":42,\"generated_at\":\"2026-09-15T12:00:00Z\"}".utf8)
        XCTAssertThrowsError(try Contract.decodeVersion(data)) { error in
            guard case .malformed(let message) = error as? ContractError else {
                return XCTFail("expected malformed, got \(error)")
            }
            XCTAssertTrue(message.contains("cmd"))
        }
    }

    // MARK: - Undo target selection (registry Latest())

    /// The undo confirmation dialog must name the entry the CLI will
    /// actually reverse: the registry's `Latest()` — greatest `movedAt`,
    /// ties broken by the greatest `id` — not the first entry in registry
    /// append order. The fixture pins append order != movedAt order (an
    /// older move appended last, e.g. an imported entry recorded after
    /// the fact), so `.entries.first` would name the WRONG entry.
    func testLatestEntryMatchesCLILatestSelection() throws {
        let json = """
        {"v":1,"cmd":"status","generated_at":"2026-09-15T12:00:00Z",
         "entries":[
           {"id":"01K5ZQ00000000000000000001","status":"ok","source":"/h/src/Older","source_kind":"symlink",
            "external_path":"/Volumes/d/Older","read_target":"/Volumes/d/Older",
            "disk_uuid":"u","disk_name":"d","disk_mounted":true,
            "recorded_size_bytes":1,"moved_at":"2026-09-01T12:00:00Z","imported":false,
            "checked_at":"2026-09-15T12:00:00Z","repair_safe":false,"restore_safe":false},
           {"id":"01K5ZQ00000000000000000002","status":"ok","source":"/h/src/Newest","source_kind":"symlink",
            "external_path":"/Volumes/d/Newest","read_target":"/Volumes/d/Newest",
            "disk_uuid":"u","disk_name":"d","disk_mounted":true,
            "recorded_size_bytes":1,"moved_at":"2026-09-10T12:00:00Z","imported":false,
            "checked_at":"2026-09-15T12:00:00Z","repair_safe":false,"restore_safe":false}],
         "summary":{"total":2,"ok":2,"offline":0,"broken_symlink":0,"broken_external":0,"broken_both":0}}
        """
        let report = try Contract.decodeStatus(Data(json.utf8))
        XCTAssertEqual(report.entries.first?.id, "01K5ZQ00000000000000000001",
                       "fixture pins append order: the OLDER move is appended first")
        XCTAssertEqual(report.latestEntry?.id, "01K5ZQ00000000000000000002",
                       "Latest() picks the greatest movedAt, not the first appended")
        XCTAssertEqual(report.latestEntry?.source, "/h/src/Newest",
                       "the dialog names the entry undo will reverse")
    }

    /// Tie-break: equal `movedAt` is resolved by the lexicographically
    /// greatest `id` (ULIDs encode creation time), exactly like the CLI's
    /// `Latest()`.
    func testLatestEntryTieBreakUsesGreatestID() throws {
        let json = """
        {"v":1,"cmd":"status","generated_at":"2026-09-15T12:00:00Z",
         "entries":[
           {"id":"01K5ZQ00000000000000000002","status":"ok","source":"/h/src/B","source_kind":"symlink",
            "external_path":"/Volumes/d/B","read_target":"/Volumes/d/B",
            "disk_uuid":"u","disk_name":"d","disk_mounted":true,
            "recorded_size_bytes":1,"moved_at":"2026-09-10T12:00:00Z","imported":false,
            "checked_at":"2026-09-15T12:00:00Z","repair_safe":false,"restore_safe":false},
           {"id":"01K5ZQ00000000000000000001","status":"ok","source":"/h/src/A","source_kind":"symlink",
            "external_path":"/Volumes/d/A","read_target":"/Volumes/d/A",
            "disk_uuid":"u","disk_name":"d","disk_mounted":true,
            "recorded_size_bytes":1,"moved_at":"2026-09-10T12:00:00Z","imported":false,
            "checked_at":"2026-09-15T12:00:00Z","repair_safe":false,"restore_safe":false}],
         "summary":{"total":2,"ok":2,"offline":0,"broken_symlink":0,"broken_external":0,"broken_both":0}}
        """
        let report = try Contract.decodeStatus(Data(json.utf8))
        XCTAssertEqual(report.latestEntry?.id, "01K5ZQ00000000000000000002",
                       "equal movedAt: the greater ULID is the later-issued entry")
    }

    /// An empty registry has no undo target — the dialog shows "No moves
    /// to undo" and the button stays disabled.
    func testLatestEntryIsNilForEmptyRegistry() throws {
        let json = """
        {"v":1,"cmd":"status","generated_at":"2026-09-15T12:00:00Z","entries":[],
         "summary":{"total":0,"ok":0,"offline":0,"broken_symlink":0,"broken_external":0,"broken_both":0}}
        """
        let report = try Contract.decodeStatus(Data(json.utf8))
        XCTAssertNil(report.latestEntry)
    }

    func testGoldenDisksEnvelopeDecodes() throws {
        let disks = try Contract.decodeDisks(Fixtures.data("disks_v1"))
        XCTAssertEqual(disks.disks.count, 1)
        XCTAssertEqual(disks.disks[0].name, "extmover-fixture")
        XCTAssertEqual(disks.disks[0].mountPoint, "/Volumes/extmover-fixture")
        XCTAssertEqual(disks.disks[0].totalBytes, 8347648)
    }

    func testGoldenDisksEnvelopeDecodesInternalStorage() throws {
        let disks = try Contract.decodeDisks(Fixtures.data("disks_v1"))
        let internalVolume = try XCTUnwrap(disks.internalVolume)
        XCTAssertEqual(internalVolume.name, "Macintosh HD")
        XCTAssertEqual(internalVolume.mountPoint, "/")
        XCTAssertEqual(internalVolume.freeBytes, 250_000_000_000)
        XCTAssertEqual(internalVolume.totalBytes, 500_000_000_000)
        XCTAssertEqual(internalVolume.usedBytes, 250_000_000_000)
        // The internal volume never appears among the move targets.
        XCTAssertFalse(disks.disks.contains { $0.mountPoint == "/" })
    }

    func testDisksEnvelopeWithoutInternalDecodesAdditively() throws {
        // A CLI that predates the additive "internal" field: the report
        // decodes with internalVolume nil, never a decode failure.
        let json = """
        {"v":1,"cmd":"disks","generated_at":"2026-09-15T21:12:20Z","disks":[
          {"uuid":"U1","name":"ext","mount_point":"/Volumes/ext",
           "free_bytes":100,"total_bytes":200}
        ]}
        """
        let disks = try Contract.decodeDisks(Data(json.utf8))
        XCTAssertNil(disks.internalVolume)
        XCTAssertEqual(disks.disks.count, 1)
    }

    // MARK: - Verify (diagnostic contracts)

    /// Golden match envelope captured from the real CLI. The fixture also
    /// carries one hand-crafted unknown payload member (`future_payload_field`)
    /// so the golden itself pins additive tolerance.
    func testGoldenVerifyMatchEnvelopeDecodes() throws {
        let verify = try Contract.decodeVerify(Fixtures.data("verify-match"))
        XCTAssertEqual(verify.outcome, .match)
        XCTAssertTrue(verify.ok)
        XCTAssertTrue(verify.verifiable)
        XCTAssertEqual(verify.filesMatched, 3)
        XCTAssertEqual(verify.source, "/tmp/extmover-q30f.Mn317b/home/src/Photos")
        XCTAssertEqual(verify.externalPath, "/Volumes/extmover-fixture/extmover/Photos")
        XCTAssertNotNil(verify.manifestPath, "a match names the baseline it matched")
        XCTAssertNotNil(verify.manifestWrittenAt)
        XCTAssertTrue(verify.changed.isEmpty)
        XCTAssertTrue(verify.missing.isEmpty)
        XCTAssertTrue(verify.unexpected.isEmpty)
        XCTAssertNil(verify.error)
        XCTAssertFalse(verify.baselineWritten)
        XCTAssertEqual(verify.filesHashed, 0)
    }

    /// Golden drift envelope: changed (with per-node reasons), missing and
    /// unexpected are all named, and the outcome is a difference, never a
    /// pass and never an error member.
    func testGoldenVerifyDifferencesEnvelopeDecodes() throws {
        let verify = try Contract.decodeVerify(Fixtures.data("verify-differences"))
        XCTAssertEqual(verify.outcome, .differences)
        XCTAssertFalse(verify.ok)
        XCTAssertTrue(verify.verifiable)
        XCTAssertNil(verify.error, "drift travels in the lists, not as an error member")
        XCTAssertEqual(verify.changed.count, 1)
        XCTAssertEqual(verify.changed[0].path, "lake.txt")
        XCTAssertEqual(verify.changed[0].details, [
            "lake.txt: size changed 18 -> 36 bytes",
            "lake.txt: content changed",
        ])
        XCTAssertEqual(verify.missing, ["beach.txt"])
        XCTAssertEqual(verify.unexpected, ["stray.dat"])
        XCTAssertEqual(verify.filesMatched, 1)
        XCTAssertNotNil(verify.manifestWrittenAt, "drift still names the baseline it was compared against")
    }

    /// Golden unverifiable envelope: an imported entry has no stored
    /// manifest, so verify refuses — a failure, never a pass, and no
    /// manifest facts are invented.
    func testGoldenVerifyUnverifiableEnvelopeDecodes() throws {
        let verify = try Contract.decodeVerify(Fixtures.data("verify-unverifiable"))
        XCTAssertEqual(verify.outcome, .unverifiable)
        XCTAssertFalse(verify.ok, "unverifiable is a failure, never a pass")
        XCTAssertFalse(verify.verifiable)
        XCTAssertEqual(verify.filesMatched, 0)
        XCTAssertNil(verify.manifestPath, "no manifest exists, so none is named")
        XCTAssertNil(verify.manifestWrittenAt)
        XCTAssertTrue(verify.changed.isEmpty)
        XCTAssertTrue(verify.missing.isEmpty)
        XCTAssertTrue(verify.unexpected.isEmpty)
        let error = try XCTUnwrap(verify.error)
        XCTAssertTrue(error.contains("--baseline"), "the CLI's --baseline hint travels in error")
    }

    /// Real captured envelope for a verify whose external disk was detached:
    /// the CLI supplies an explicit error and no paths at all. The decoder
    /// carries that absence instead of inventing values, and the outcome is
    /// an explicit failure — never a pass, never "differences".
    func testVerifyExternalMissingDecodesAsExplicitFailure() throws {
        let verify = try Contract.decodeVerify(Data(Self.offlineVerifyEnvelope.utf8))
        XCTAssertEqual(verify.outcome, .failed)
        XCTAssertFalse(verify.ok)
        XCTAssertTrue(verify.verifiable, "the copy is missing, not unbaseline-d: a comparison was intended")
        XCTAssertNil(verify.source)
        XCTAssertNil(verify.externalPath, "the CLI supplies no paths here; none are invented")
        XCTAssertEqual(verify.filesMatched, 0)
        let error = try XCTUnwrap(verify.error)
        XCTAssertTrue(error.contains("external copy not found"))
    }

    /// The `--baseline` envelope (shape per the CLI's runVerifyBaseline)
    /// records a baseline and reports what was hashed; it is ok and
    /// verifiable, but baseline_written is what tells it apart from an
    /// integrity verdict.
    func testVerifyBaselineEnvelopeDecodes() throws {
        let data = Data("""
        {"v":1,"cmd":"verify","generated_at":"2026-09-30T19:09:00Z","ok":true,"verifiable":true,
         "source":"/tmp/extmover-q30f.Mn317b/home/src/Photos",
         "external_path":"/Volumes/extmover-fixture/extmover/Photos",
         "manifest_path":"/tmp/extmover-q30f.Mn317b/home/Library/Application Support/extmover/manifests/E1.json",
         "manifest_written_at":"2026-09-30T19:09:00.5Z","files_matched":0,
         "baseline_written":true,"files_hashed":3}
        """.utf8)
        let verify = try Contract.decodeVerify(data)
        XCTAssertEqual(verify.outcome, .match)
        XCTAssertTrue(verify.baselineWritten)
        XCTAssertEqual(verify.filesHashed, 3)
        XCTAssertEqual(verify.filesMatched, 0)
        XCTAssertNil(verify.error)
    }

    /// Truthfulness: an envelope that carries an error member is never
    /// classified as a match, even when ok is true — uncertainty is never
    /// converted into success.
    func testVerifyWithErrorMemberIsNeverAMatch() throws {
        let data = Data("""
        {"v":1,"cmd":"verify","generated_at":"2026-09-30T19:09:01Z","ok":true,"verifiable":true,
         "files_matched":0,"error":"registry read failed"}
        """.utf8)
        XCTAssertEqual(try Contract.decodeVerify(data).outcome, .failed)
    }

    /// Fail closed: wrong cmd and wrong version are refused for both new
    /// commands, exactly as for the existing ones — including envelopes
    /// crossed between the two new decoders.
    func testVerifyAndHistoryRejectWrongCmdAndVersion() {
        let wrongCmd = Data("{\"v\":1,\"cmd\":\"status\",\"ok\":true,\"verifiable\":true,\"files_matched\":0}".utf8)
        XCTAssertThrowsError(try Contract.decodeVerify(wrongCmd)) { error in
            guard case .malformed(let message) = error as? ContractError else {
                return XCTFail("expected malformed, got \(error)")
            }
            XCTAssertTrue(message.contains("verify"))
        }
        let wrongVersion = Data("{\"v\":2,\"cmd\":\"history\",\"events\":[]}".utf8)
        XCTAssertThrowsError(try Contract.decodeHistory(wrongVersion)) { error in
            guard case let .versionMismatch(expected, received) = error as! ContractError else {
                return XCTFail("expected versionMismatch, got \(error)")
            }
            XCTAssertEqual(expected, 1)
            XCTAssertEqual(received, 2)
        }
        XCTAssertThrowsError(try Contract.decodeVerify(Fixtures.data("history"))) { error in
            guard case .malformed = error as? ContractError else {
                return XCTFail("expected malformed, got \(error)")
            }
        }
        XCTAssertThrowsError(try Contract.decodeHistory(Fixtures.data("verify-match"))) { error in
            guard case .malformed = error as? ContractError else {
                return XCTFail("expected malformed, got \(error)")
            }
        }
    }

    /// Malformed required fields are refused: ok, verifiable and
    /// files_matched must be present with the right types in every verify
    /// payload; a document that omits or mistypes them never decodes.
    func testVerifyMalformedRequiredFieldsAreRefused() throws {
        func variant(_ mutate: (inout [String: Any]) -> Void) throws -> Data {
            var obj = try JSONSerialization.jsonObject(with: Fixtures.data("verify-match")) as! [String: Any]
            mutate(&obj)
            return try JSONSerialization.data(withJSONObject: obj)
        }
        let removals: [(String, (inout [String: Any]) -> Void)] = [
            ("ok removed", { $0.removeValue(forKey: "ok") }),
            ("ok wrong type", { $0["ok"] = "yes" }),
            ("verifiable removed", { $0.removeValue(forKey: "verifiable") }),
            ("verifiable wrong type", { $0["verifiable"] = 1 }),
            ("files_matched removed", { $0.removeValue(forKey: "files_matched") }),
            ("files_matched wrong type", { $0["files_matched"] = "3" }),
        ]
        for (name, mutate) in removals {
            XCTAssertThrowsError(try Contract.decodeVerify(try variant(mutate)), name) { error in
                XCTAssertTrue(error is DecodingError, "\(name): expected DecodingError, got \(error)")
            }
        }
        XCTAssertThrowsError(try Contract.decodeVerify(try variant { $0.removeValue(forKey: "ok") })) { error in
            guard case DecodingError.keyNotFound(let key, _) = error else {
                return XCTFail("expected keyNotFound, got \(error)")
            }
            XCTAssertEqual(key.stringValue, "ok")
        }
        XCTAssertThrowsError(try Contract.decodeVerify(Data("not json".utf8))) { error in
            guard case .malformed = error as? ContractError else {
                return XCTFail("expected malformed, got \(error)")
            }
        }
    }

    // MARK: - History (diagnostic contracts)

    /// Golden history: the journal's own append order (oldest first) is the
    /// decoded order — four real event kinds from one live session, never
    /// re-sorted, re-grouped or filled in.
    func testGoldenHistoryEnvelopeDecodesInJournalOrder() throws {
        let history = try Contract.decodeHistory(Fixtures.data("history"))
        XCTAssertEqual(history.events.map(\.event), ["move", "import", "repair", "undo"])
        let times = history.events.map(\.at)
        XCTAssertEqual(times, times.sorted(), "journal order is time order for these records")
        let move = history.events[0]
        XCTAssertEqual(move.source, "/tmp/extmover-q30f.Mn317b/home/src/Photos")
        XCTAssertEqual(move.externalPath, "/Volumes/extmover-fixture/extmover/Photos")
        XCTAssertEqual(move.entryID, "01M3SVESM83YQXAW030V98N1Z2")
        XCTAssertEqual(history.events[1].entryID, history.events[2].entryID, "import, repair and undo name the imported entry")
        XCTAssertEqual(history.events[2].entryID, history.events[3].entryID)
        XCTAssertNotEqual(move.entryID, history.events[1].entryID, "the move record names a different entry than the import")
    }

    /// Zero history is an empty events array — it decodes without inventing
    /// records.
    func testGoldenHistoryEmptyDecodes() throws {
        let data = Data("{\"v\":1,\"cmd\":\"history\",\"generated_at\":\"2026-09-30T19:09:02Z\",\"events\":[]}".utf8)
        let history = try Contract.decodeHistory(data)
        XCTAssertTrue(history.events.isEmpty)
    }

    /// Additive tolerance for the new payloads: unknown members at envelope
    /// and record level decode away.
    func testHistoryAdditiveFieldsAreIgnored() throws {
        let data = Data("""
        {"v":1,"cmd":"history","generated_at":"2026-09-30T19:09:05Z","future_envelope_field":42,
         "events":[{"at":"2026-09-30T19:00:00Z","event":"move","entry_id":"E1","source":"/s",
                    "external_path":"/e","future_record_field":true}]}
        """.utf8)
        let history = try Contract.decodeHistory(data)
        XCTAssertEqual(history.events.count, 1)
        XCTAssertEqual(history.events[0].event, "move")
        XCTAssertEqual(history.events[0].entryID, "E1")
    }

    /// Malformed records fail explicitly: a record missing a required member
    /// or carrying an undecodable timestamp never becomes invented history.
    func testHistoryMalformedRecordsFailExplicitly() {
        let missingEntryID = Data("""
        {"v":1,"cmd":"history","generated_at":"2026-09-30T19:09:03Z",
         "events":[{"at":"2026-09-30T19:00:00Z","event":"move","source":"/s","external_path":"/e"}]}
        """.utf8)
        XCTAssertThrowsError(try Contract.decodeHistory(missingEntryID)) { error in
            guard case DecodingError.keyNotFound(let key, _) = error else {
                return XCTFail("expected keyNotFound, got \(error)")
            }
            XCTAssertEqual(key.stringValue, "entry_id")
        }
        let badDate = Data("""
        {"v":1,"cmd":"history","generated_at":"2026-09-30T19:09:04Z",
         "events":[{"at":"yesterday","event":"move","entry_id":"E","source":"/s","external_path":"/e"}]}
        """.utf8)
        XCTAssertThrowsError(try Contract.decodeHistory(badDate)) { error in
            guard case DecodingError.dataCorrupted = error else {
                return XCTFail("expected dataCorrupted, got \(error)")
            }
        }
    }

    // MARK: - Repair plan (`repair --plan --json`)

    /// Golden-shape plan envelope (per the CLI's runRepairPlan): v1, cmd
    /// "repair", dry_run true, one entry carrying the full read model —
    /// state, recorded and live paths, offered actions with exact paths and
    /// byte counts, interrupted-operation residue, the last journal event
    /// and warnings. Only the envelope's own members decode; nothing is
    /// inferred beyond them.
    func testGoldenRepairPlanEnvelopeDecodes() throws {
        let plan = try Contract.decodeRepairPlan(Data(TestEnvelopes.repairPlanFull.utf8))
        XCTAssertTrue(plan.dryRun, "the read-only form is always marked dry_run")
        XCTAssertEqual(plan.entries.count, 1)
        let entry = plan.entries[0]
        XCTAssertEqual(entry.id, TestEnvelopes.photosID)
        XCTAssertEqual(entry.state, "link-broken")
        XCTAssertEqual(entry.status, "broken_symlink")
        XCTAssertEqual(entry.source, TestEnvelopes.photosSource)
        XCTAssertEqual(entry.externalPath, "/Volumes/extmover-fixture/extmover/Photos")
        XCTAssertEqual(entry.linkTarget, "/Volumes/Gone-Disk/extmover/Photos")
        XCTAssertEqual(entry.diskName, "extmover-fixture")
        XCTAssertTrue(entry.diskMounted)
        XCTAssertEqual(entry.actions.count, 4)
        let relink = entry.actions[0]
        XCTAssertEqual(relink.action, "recreate-link")
        XCTAssertTrue(relink.available)
        XCTAssertEqual(relink.paths,
                       [TestEnvelopes.photosSource, "/Volumes/extmover-fixture/extmover/Photos"])
        XCTAssertEqual(relink.note,
                       "relinks the source to the verified live copy")
        let restore = entry.actions[1]
        XCTAssertEqual(restore.action, "restore-source")
        XCTAssertTrue(restore.available)
        XCTAssertEqual(restore.paths,
                       ["/Volumes/extmover-fixture/extmover/Photos", TestEnvelopes.photosSource])
        XCTAssertEqual(restore.bytes, 4096)
        XCTAssertEqual(entry.actions[2].action, "reveal")
        XCTAssertTrue(entry.actions[2].available)
        XCTAssertEqual(entry.actions[3].action, "forget-entry")
        XCTAssertFalse(entry.actions[3].available)
        XCTAssertEqual(entry.residue.count, 1)
        XCTAssertEqual(entry.residue[0].kind, "repair-tmp")
        XCTAssertEqual(entry.residue[0].path, "\(TestEnvelopes.photosSource).repair-tmp")
        XCTAssertEqual(entry.residue[0].bytes, 18)
        let last = try XCTUnwrap(entry.lastEvent)
        XCTAssertEqual(last.event, "move")
        XCTAssertEqual(last.externalPath, "/Volumes/extmover-fixture/extmover/Photos")
        XCTAssertEqual(entry.warningTexts,
                       ["Disk slept during the last move; the copy could not be re-checked."])
    }

    /// Additive tolerance on the plan: unknown members at envelope, entry
    /// and action level decode away, and an unrecognized `state` string
    /// from a newer CLI keeps its verbatim value — the decoder never
    /// translates an unknown state into a known verdict.
    func testRepairPlanAdditiveFieldsAndUnknownStateDecode() throws {
        let data = Data("""
        {"v":1,"cmd":"repair","generated_at":"2026-09-30T19:09:12Z","dry_run":true,"future_envelope_field":1,
         "entries":[{"id":"E1","state":"newer-source","status":"ok","source":"/s",
                     "external_path":"/e","disk_uuid":"u","disk_name":"d","disk_mounted":true,
                     "actions":[{"action":"future-action","available":true,"future_action_field":true}],
                     "future_entry_field":true}]}
        """.utf8)
        let plan = try Contract.decodeRepairPlan(data)
        XCTAssertEqual(plan.entries.count, 1)
        XCTAssertEqual(plan.entries[0].state, "newer-source")
        XCTAssertEqual(plan.entries[0].actions.count, 1)
        XCTAssertEqual(plan.entries[0].actions[0].action, "future-action")
        XCTAssertTrue(plan.entries[0].actions[0].available)
        XCTAssertTrue(plan.entries[0].residue.isEmpty, "omitted residue decodes as empty, never invented")
        XCTAssertNil(plan.entries[0].lastEvent)
    }

    /// Fail closed: wrong cmd and wrong version are refused exactly as for
    /// the other diagnostic envelopes, and the decoders refuse crossed
    /// payloads both ways.
    func testRepairPlanRejectsWrongCmdAndVersion() {
        let wrongCmd = Data("{\"v\":1,\"cmd\":\"status\",\"dry_run\":true,\"entries\":[]}".utf8)
        XCTAssertThrowsError(try Contract.decodeRepairPlan(wrongCmd)) { error in
            guard case .malformed(let message) = error as? ContractError else {
                return XCTFail("expected malformed, got \(error)")
            }
            XCTAssertTrue(message.contains("repair"))
        }
        let wrongVersion = Data("{\"v\":2,\"cmd\":\"repair\",\"dry_run\":true,\"entries\":[]}".utf8)
        XCTAssertThrowsError(try Contract.decodeRepairPlan(wrongVersion)) { error in
            guard case let .versionMismatch(expected, received) = error as! ContractError else {
                return XCTFail("expected versionMismatch, got \(error)")
            }
            XCTAssertEqual(expected, 1)
            XCTAssertEqual(received, 2)
        }
        XCTAssertThrowsError(try Contract.decodeRepairPlan(Fixtures.data("history"))) { error in
            guard case .malformed = error as? ContractError else {
                return XCTFail("expected malformed, got \(error)")
            }
        }
    }

    /// Required members: dry_run and entries (and the entry's identity and
    /// state fields) are present in every v1 plan payload the CLI writes;
    /// their absence or a wrong type never decodes into a plan.
    func testRepairPlanMalformedRequiredFieldsAreRefused() throws {
        func variant(_ mutate: (inout [String: Any]) -> Void) throws -> Data {
            var obj = try JSONSerialization.jsonObject(with: Data(TestEnvelopes.repairPlanFull.utf8)) as! [String: Any]
            mutate(&obj)
            return try JSONSerialization.data(withJSONObject: obj)
        }
        let removals: [(String, (inout [String: Any]) -> Void)] = [
            ("dry_run removed", { $0.removeValue(forKey: "dry_run") }),
            ("dry_run wrong type", { $0["dry_run"] = "yes" }),
            ("entries removed", { $0.removeValue(forKey: "entries") }),
            ("entries wrong type", { $0["entries"] = "none" }),
        ]
        for (name, mutate) in removals {
            XCTAssertThrowsError(try Contract.decodeRepairPlan(try variant(mutate)), name) { error in
                XCTAssertTrue(error is DecodingError, "\(name): expected DecodingError, got \(error)")
            }
        }
        let sparseEntry = try variant {
            $0["entries"] = [["id": "E1", "state": "healthy", "status": "ok"]]
        }
        XCTAssertThrowsError(try Contract.decodeRepairPlan(sparseEntry)) { error in
            guard case DecodingError.keyNotFound(let key, _) = error else {
                return XCTFail("expected keyNotFound, got \(error)")
            }
            XCTAssertEqual(key.stringValue, "source")
        }
        let noEntries = try variant { $0["entries"] = [] }
        XCTAssertNoThrow(try Contract.decodeRepairPlan(noEntries),
                         "an empty entries array is a well-formed plan the consumer must gate on")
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

private extension ContractDecodeTests {
    /// Real captured envelope: `verify --json` after the external disk was
    /// detached. Kept inline because the named fixture slots are the three
    /// verify goldens and history; these bytes are unmodified CLI output.
    static let offlineVerifyEnvelope = """
    {
      "v": 1,
      "cmd": "verify",
      "generated_at": "2026-09-30T19:08:58Z",
      "ok": false,
      "verifiable": true,
      "files_matched": 0,
      "error": "external copy not found: /Volumes/extmover-fixture/extmover/Photos"
    }
    """
}

/// Write-contract decoding for the outcome/warning fields the CLI added
/// (fresh-review findings F5 and F21): retained-copy outcomes and engine
/// warnings must reach the app instead of dying on the CLI's stderr, and
/// an interrupted write's envelope must decode as a clean failure rather
/// than a decoding error.
final class WriteOutcomeContractTests: XCTestCase {
    private func envelope(_ cmd: String, _ fields: String) -> Data {
        Data("""
        {
          "v": 1,
          "cmd": "\(cmd)",
          "generated_at": "2026-12-27T12:00:00Z"
          \(fields)
        }
        """.utf8)
    }

    func testRestoreReportDecodesWarningsAndOutcomeKeptCopy() throws {
        let data = envelope("restore", """
          ,
          "admissible": true,
          "entry_id": "E1",
          "source": "/Users/demo/item",
          "external_path": "/Volumes/ext/item",
          "kept_copy": true,
          "warnings": ["external copy retained at /Volumes/ext/item per --keep; the entry is now untracked"]
        """)
        let report = try Contract.decodeRestore(data)
        XCTAssertTrue(report.succeeded)
        XCTAssertTrue(report.keptCopy, "kept_copy is the outcome, not the --keep request")
        XCTAssertEqual(report.warnings.count, 1)
        XCTAssertTrue(report.warnings[0].contains("retained"))
    }

    func testRestoreReportWithoutWarningsDecodesEmpty() throws {
        // Additive tolerance: envelopes from before the warnings field
        // must still decode.
        let data = envelope("restore", """
          ,
          "admissible": true,
          "kept_copy": false
        """)
        let report = try Contract.decodeRestore(data)
        XCTAssertTrue(report.succeeded)
        XCTAssertFalse(report.keptCopy)
        XCTAssertEqual(report.warnings, [])
    }

    func testUndoReportDecodesKeptCopyAndWarnings() throws {
        let data = envelope("undo", """
          ,
          "dry_run": false,
          "admissible": true,
          "source": "/Users/demo/item",
          "destination": "/Volumes/ext/item",
          "kept_copy": true,
          "warnings": ["external copy /Volumes/ext/item changed during the undo; leaving it in place"]
        """)
        let report = try Contract.decodeUndo(data)
        XCTAssertTrue(report.succeeded)
        XCTAssertTrue(report.keptCopy)
        XCTAssertEqual(report.warnings.count, 1)
    }

    func testInterruptedEnvelopeDecodesAsCleanFailure() throws {
        // The CLI's interrupted() envelope carries admissible: false so
        // the strict decoders decode it; without that member decoding
        // threw and the app reported a confusing "no envelope" error
        // (fresh-review finding F21).
        let data = envelope("move", """
          ,
          "error": "interrupted: context canceled",
          "admissible": false
        """)
        let report = try Contract.decodeMove(data)
        XCTAssertFalse(report.succeeded)
        XCTAssertEqual(report.error, "interrupted: context canceled")
        XCTAssertFalse(report.admissible)
    }
}
