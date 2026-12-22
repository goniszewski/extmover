import Foundation

/// One page of the quick tutorial. Pure content model — no SwiftUI —
/// so the copy's invariants (unique ids, non-empty text) are
/// unit-testable and the view stays a dumb renderer.
struct TutorialPage: Identifiable, Equatable {
    let id: String
    let icon: String
    let title: String
    let bullets: [String]

    /// The tutorial's pages, in order. Facts pinned to the app's real
    /// behavior: move leaves a symlink, Restore lives in the Manager
    /// toolbar, Review surveys in the Space tab, drops land in Transfer.
    static let all: [TutorialPage] = [
        TutorialPage(
            id: "welcome",
            icon: "externaldrive.badge.plus",
            title: "Free up space on your Mac",
            bullets: [
                "Extmover moves large folders to an external disk to reclaim space on your internal drive.",
                "A symlink stays at the original path, so apps and scripts keep working unchanged.",
                "Nothing is deleted — your data moves, and Restore brings it back anytime.",
            ]),
        TutorialPage(
            id: "home",
            icon: "house",
            title: "Home — see what you can reclaim",
            bullets: [
                "Home estimates how much space known caches and data folders could free, with a chart of reclaimable vs. used space.",
                "Move… quickly relocates a suggestion to your default external disk, leaving a link behind.",
                "Review opens the Space survey for that folder so you can look before moving anything.",
            ]),
        TutorialPage(
            id: "links",
            icon: "link",
            title: "Links — everything you've moved",
            bullets: [
                "Every moved item appears here with its original path, new location, and size; filter by category with the tabs.",
                "The external disk must stay mounted — unplug it and the symlinks break until it is back.",
                "Select an entry to Verify it and see its history; the toolbar's Restore moves it back to the internal disk.",
            ]),
        TutorialPage(
            id: "transfer-space",
            icon: "arrow.right.circle",
            title: "Transfer & Space — move and survey",
            bullets: [
                "Transfer moves new files or folders to an external disk — drop them onto the panel or pick them with Move….",
                "Space surveys any folder to show what consumes the most room.",
                "Extmover keeps watching disks from the menu bar while it runs; Quit stops it.",
            ]),
    ]
}
