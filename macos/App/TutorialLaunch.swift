import Foundation

/// Whether the quick tutorial window opens at launch. Pure decision
/// plus the UserDefaults key — no SwiftUI, so the default-true rule is
/// unit-testable. Mirrors DefaultDestination's pattern.
///
/// The tutorial is first-run onboarding, so an absent key means SHOW;
/// only an explicit opt-out (stored false) suppresses it.
enum TutorialLaunch {
    /// UserDefaults key holding the opt-out; absent means show.
    /// Shared by TutorialView and SettingsView via @AppStorage.
    static let defaultsKey = "showTutorialOnStartup"

    /// The launch decision from the stored preference. Nil (the user
    /// never toggled anything) means show.
    static func shouldShowOnLaunch(storedValue: Bool?) -> Bool {
        storedValue ?? true
    }

    /// The AppDelegate's launch path: reads the standard defaults.
    /// `object(forKey:)` returns nil for an absent key, which is what
    /// distinguishes "never toggled" (show) from a stored false (hide).
    static func shouldShowOnLaunch(defaults: UserDefaults = .standard) -> Bool {
        shouldShowOnLaunch(storedValue: defaults.object(forKey: defaultsKey) as? Bool)
    }
}
