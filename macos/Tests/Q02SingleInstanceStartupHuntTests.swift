import AppKit
import XCTest
@testable import Extmover

/// Q02 single-instance startup hunt: launch-ownership boundaries around
/// stale and dying owners. The guard must never hand a launch off to an
/// entry that is no longer running — the duplicate would exit while no
/// live instance exists, and a reopen request aimed at a dead bundle makes
/// LaunchServices start yet another process. Every fixture uses an
/// isolated bundle identifier and injected running applications, so no
/// test here touches the installed app, real LaunchServices state, or any
/// process outside the test host.
@MainActor
final class Q02SingleInstanceStartupHuntTests: XCTestCase {
    /// Deliberately NOT the installed app's bundle identifier.
    private static let huntBundleID = "dev.goniszewski.extmover.q02-hunt"

    private final class HuntApp: SingleInstance.RunningAppLike {
        let bundleIdentifier: String?
        let processIdentifier: pid_t
        let bundleURL: URL?
        var isTerminated: Bool
        /// Simulates the matched owner dying while the hand-off activation
        /// runs (the listing-to-activation interleaving window).
        var terminatesOnActivation = false
        private(set) var activationAttempts = 0

        init(bundleIdentifier: String?, processIdentifier: pid_t,
             bundleURL: URL? = nil, isTerminated: Bool = false) {
            self.bundleIdentifier = bundleIdentifier
            self.processIdentifier = processIdentifier
            self.bundleURL = bundleURL
            self.isTerminated = isTerminated
        }

        func activateApp() {
            activationAttempts += 1
            if terminatesOnActivation { isTerminated = true }
        }
    }

    // MARK: Stale owner

    /// A terminated entry can linger in the workspace's running list. It
    /// must never be treated as the owner: the duplicate would activate a
    /// dead app, ask LaunchServices to open a dead bundle — starting a
    /// third process — and exit, leaving the user's launch with nothing.
    func testTerminatedSameBundleEntryIsNeverAnOwner() {
        let stale = HuntApp(bundleIdentifier: Self.huntBundleID, processIdentifier: 4100,
                            bundleURL: URL(fileURLWithPath: "/tmp/Q02 Stale.app"), isTerminated: true)
        var reopens: [URL] = []

        let found = SingleInstance.existingInstance(bundleID: Self.huntBundleID,
                                                    currentPID: 4200, runningApps: [stale])
        let shouldExit = SingleInstance.enforce(bundleID: Self.huntBundleID, currentPID: 4200,
                                                runningApps: [stale], requestReopen: { reopens.append($0) })

        XCTAssertNil(found, "a terminated entry must never be matched as the live owner")
        XCTAssertFalse(shouldExit, "with no live owner this launch must proceed as the owner")
        XCTAssertTrue(reopens.isEmpty, "a reopen request aimed at a dead bundle starts a third process")
        XCTAssertEqual(stale.activationAttempts, 0, "a dead owner is never activated")
    }

    /// A terminated same-identifier entry next to a live one: the live
    /// instance is the owner the launch hands off to.
    func testLiveInstancePreferredOverTerminatedSameBundleEntry() {
        let terminated = HuntApp(bundleIdentifier: Self.huntBundleID, processIdentifier: 4100, isTerminated: true)
        let live = HuntApp(bundleIdentifier: Self.huntBundleID, processIdentifier: 4101,
                           bundleURL: URL(fileURLWithPath: "/tmp/Q02 Live.app"))
        let unrelatedDead = HuntApp(bundleIdentifier: "com.q02.unrelated", processIdentifier: 4102, isTerminated: true)

        let found = SingleInstance.existingInstance(bundleID: Self.huntBundleID, currentPID: 4200,
                                                    runningApps: [terminated, unrelatedDead, live])

        XCTAssertEqual(found?.processIdentifier, 4101, "the live same-identifier instance is the owner")
    }

    /// Interleaving: the matched owner dies between the listing and the
    /// activation. The half-done hand-off must be cancelled — no reopen
    /// request — and this launch proceeds as the owner.
    func testOwnerDyingDuringActivationCancelsHandOff() {
        let dying = HuntApp(bundleIdentifier: Self.huntBundleID, processIdentifier: 4100,
                            bundleURL: URL(fileURLWithPath: "/tmp/Q02 Dying.app"))
        dying.terminatesOnActivation = true
        var reopens: [URL] = []

        let shouldExit = SingleInstance.enforce(bundleID: Self.huntBundleID, currentPID: 4200,
                                                runningApps: [dying], requestReopen: { reopens.append($0) })

        XCTAssertFalse(shouldExit, "when the owner dies during the hand-off this launch must proceed as the owner")
        XCTAssertTrue(reopens.isEmpty, "a reopen request aimed at a dead bundle starts a third process")
        XCTAssertEqual(dying.activationAttempts, 1, "the hand-off did attempt activation before the owner died")
    }

    // MARK: Distinct identifier

    /// Distinct-identifier neighbors — live or terminated — are never
    /// matched, never activated, and never reopened; this launch proceeds.
    func testDistinctIdentifierEntriesNeverOwnTheLaunch() {
        let others = [
            HuntApp(bundleIdentifier: "com.q02.other", processIdentifier: 4100, isTerminated: true),
            HuntApp(bundleIdentifier: "com.q02.other2", processIdentifier: 4101),
        ]
        var reopens: [URL] = []

        let shouldExit = SingleInstance.enforce(bundleID: Self.huntBundleID, currentPID: 4200,
                                                runningApps: others, requestReopen: { reopens.append($0) })

        XCTAssertFalse(shouldExit)
        XCTAssertTrue(reopens.isEmpty)
        XCTAssertEqual(others.map(\.activationAttempts), [0, 0], "no other app is touched")
    }

    // MARK: Failed activation (no-change boundary, pinned)

    /// A live owner whose activation attempt fails to foreground it: the
    /// ownership hand-off still completes. Exiting remains correct — the
    /// running instance keeps mount-watcher ownership, and the reopen
    /// request (with activation re-attempted by LaunchServices) brings its
    /// Manager back. The guard must not branch on activation outcome.
    func testFailedActivationStillHandsOffToLiveOwner() {
        let live = HuntApp(bundleIdentifier: Self.huntBundleID, processIdentifier: 4100,
                           bundleURL: URL(fileURLWithPath: "/tmp/Q02 Live.app"))
        var reopens: [URL] = []

        let shouldExit = SingleInstance.enforce(bundleID: Self.huntBundleID, currentPID: 4200,
                                                runningApps: [live], requestReopen: { reopens.append($0) })

        XCTAssertTrue(shouldExit, "the live instance stays the owner; the duplicate still exits")
        XCTAssertEqual(reopens, [live.bundleURL!], "exactly one reopen request brings the Manager back")
        XCTAssertEqual(live.activationAttempts, 1, "the live owner is activated once")
    }
}
