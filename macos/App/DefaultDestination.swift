import Foundation

/// The default destination for Quick move from the Home suggestions.
/// Pure selection logic plus the UserDefaults key — no SwiftUI, so the
/// fallback rules are unit-testable.
enum DefaultDestination {
    /// UserDefaults key holding the chosen disk UUID; empty or absent
    /// means automatic. Shared by SettingsView and QuickMovePopover via
    /// @AppStorage, mirroring CLIPathHealth.overrideDefaultsKey.
    static let defaultsKey = "defaultDestinationDiskUUID"

    /// Picks the destination disk for a quick move, in order:
    /// 1. the stored default, when that disk is still mounted;
    /// 2. otherwise the only mounted disk;
    /// 3. otherwise the mounted disk with the most free space.
    ///
    /// Returns nil when no external disk is mounted — the UI then
    /// disables Quick move truthfully rather than guessing.
    static func pick(storedUUID: String?, disks: [DiskVolume]) -> DiskVolume? {
        guard !disks.isEmpty else { return nil }
        if let storedUUID, !storedUUID.isEmpty,
           let stored = disks.first(where: { $0.uuid == storedUUID }) {
            return stored
        }
        if disks.count == 1 { return disks[0] }
        return disks.max { $0.freeBytes < $1.freeBytes }
    }
}
