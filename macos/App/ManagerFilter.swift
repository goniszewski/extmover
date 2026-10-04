import Foundation

/// Scope of the Manager's link list: everything, or only entries that need
/// a decision. "Needs attention" means a broken link state (`broken_symlink`,
/// `broken_external`, `broken_both`) — an offline disk only sleeps its links,
/// so `offline` entries stay out of this scope and remain visible under All.
enum ManagerScope: String, CaseIterable, Identifiable, Equatable {
    case all
    case needsAttention

    var id: String { rawValue }

    /// The segmented control's caption; also what the accessibility label
    /// reads for the scope choices.
    var label: String {
        switch self {
        case .all: return "All"
        case .needsAttention: return "Needs attention"
        }
    }

    /// Whether an entry with this status belongs in the scope.
    static func includes(_ status: EntryStatus, in scope: ManagerScope) -> Bool {
        switch scope {
        case .all:
            return true
        case .needsAttention:
            switch status {
            case .brokenSymlink, .brokenExternal, .brokenBoth: return true
            case .ok, .offline: return false
            }
        }
    }
}

/// One disk as the Manager's disk picker sees it: distinct by UUID over the
/// status snapshot (which keeps unmounted disks selectable), named and
/// mounted-flagged by its entries.
struct ManagerDisk: Identifiable, Equatable {
    let uuid: String
    let name: String
    let isMounted: Bool

    var id: String { uuid }
}

/// Both disk surfaces the Manager renders, from one pass over a snapshot:
/// `disks` feeds the picker's rows and `linkCount(forDiskUUID:)` feeds the
/// disk cards. The counts are full-snapshot totals — deliberately not
/// narrowed by any filter — while the picker keeps unmounted disks
/// selectable.
struct ManagerDiskProjection: Equatable {
    /// Distinct disks in first-seen snapshot order (the picker's rows).
    let disks: [ManagerDisk]
    /// Tracked-link totals per disk UUID over the full snapshot.
    let linkCountsByUUID: [String: Int]

    /// Tracked links recorded on this disk UUID across the full snapshot;
    /// 0 for a mounted disk that carries no tracked links.
    func linkCount(forDiskUUID uuid: String) -> Int {
        linkCountsByUUID[uuid] ?? 0
    }

    /// The projection for a missing snapshot: no picker rows, no counts.
    static let empty = ManagerDiskProjection(disks: [], linkCountsByUUID: [:])
}

/// A pure lens over one already-decoded StatusReport snapshot. It holds no
/// runner and performs no I/O: applying it never spawns the CLI or touches
/// the filesystem, so keystrokes in the Manager's filter bar cost nothing
/// but in-memory work and can never change registry or entry state.
struct ManagerFilter: Equatable {
    var scope: ManagerScope = .all
    /// Recorded disk UUID from the snapshot; nil means every disk.
    var diskUUID: String?
    /// Literal (case-insensitive) substring matched against the source path
    /// and the external target path. Surrounding whitespace is ignored.
    var query: String = ""

    init(scope: ManagerScope = .all, diskUUID: String? = nil, query: String = "") {
        self.scope = scope
        self.diskUUID = diskUUID
        self.query = query
    }

    /// True when the filter narrows the list at all; drives the Reset
    /// affordance and the empty-state copy.
    var isActive: Bool {
        scope != .all || diskUUID != nil || !trimmedQuery.isEmpty
    }

    /// Entries in snapshot order — filtering never reorders, so row identity
    /// (the entry id) stays stable while filter criteria change. The query
    /// normalizes once per pass: `query` is immutable for the whole pass,
    /// so per-row re-trimming would recompute the same needle for every
    /// entry on each keystroke.
    func apply(to entries: [StatusEntry]) -> [StatusEntry] {
        let needle = trimmedQuery
        return entries.filter { includes($0, needle: needle) }
    }

    func apply(to report: StatusReport) -> [StatusEntry] {
        apply(to: report.entries)
    }

    func includes(_ entry: StatusEntry) -> Bool {
        includes(entry, needle: trimmedQuery)
    }

    private func includes(_ entry: StatusEntry, needle: String) -> Bool {
        guard ManagerScope.includes(entry.status, in: scope) else { return false }
        if let diskUUID, entry.diskUUID != diskUUID { return false }
        if !needle.isEmpty,
           !entry.source.localizedStandardContains(needle),
           !entry.externalPath.localizedStandardContains(needle) {
            return false
        }
        return true
    }

    /// Refresh/remount/removal reconciliation: a selected disk that no
    /// longer appears in the latest snapshot would hide every row forever,
    /// so its selection clears back to "every disk". All other criteria
    /// (scope, query) carry over unchanged.
    func reconciled(to report: StatusReport) -> ManagerFilter {
        guard let diskUUID else { return self }
        let known = Set(report.entries.map(\.diskUUID))
        guard !known.contains(diskUUID) else { return self }
        var next = self
        next.diskUUID = nil
        return next
    }

    /// One pass over the snapshot serving the picker and the disk cards
    /// together (see `ManagerDiskProjection`); counting rides the same
    /// distinct-by-UUID walk the picker rows already need.
    static func diskProjection(in report: StatusReport) -> ManagerDiskProjection {
        var order: [String] = []
        var disksByUUID: [String: ManagerDisk] = [:]
        var linkCounts: [String: Int] = [:]
        for entry in report.entries {
            linkCounts[entry.diskUUID, default: 0] += 1
            if var disk = disksByUUID[entry.diskUUID] {
                if entry.diskMounted, !disk.isMounted {
                    disk = ManagerDisk(uuid: disk.uuid, name: disk.name, isMounted: true)
                    disksByUUID[disk.uuid] = disk
                }
            } else {
                order.append(entry.diskUUID)
                disksByUUID[entry.diskUUID] = ManagerDisk(
                    uuid: entry.diskUUID, name: entry.diskName, isMounted: entry.diskMounted)
            }
        }
        return ManagerDiskProjection(
            disks: order.compactMap { disksByUUID[$0] },
            linkCountsByUUID: linkCounts)
    }

    /// Distinct disks in first-seen snapshot order, so the picker's order is
    /// deterministic for an identical snapshot. A mounted entry wins the
    /// mounted flag for its disk (a disk can hold both while unmounting).
    static func trackedDisks(in report: StatusReport) -> [ManagerDisk] {
        diskProjection(in: report).disks
    }

    private var trimmedQuery: String {
        query.trimmingCharacters(in: .whitespacesAndNewlines)
    }
}
