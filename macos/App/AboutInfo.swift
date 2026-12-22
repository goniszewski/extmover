import Foundation

/// The facts the About window displays — author, source repository, and
/// license. One source of truth: the view renders from here and the
/// tests pin these values, so the window can never drift from the
/// repository's actual LICENSE and remote.
enum AboutInfo {
    static let appName = "Extmover"
    static let tagline = "Move files to an external disk, leave symlinks behind."

    /// Matches the LICENSE file's copyright line.
    static let author = "Robert Goniszewski"
    static let copyright = "Copyright (c) 2026 Robert Goniszewski"

    /// The repository's origin remote.
    static let repositoryURL = URL(string: "https://github.com/goniszewski/extmover")!
    static let repositoryDisplay = "github.com/goniszewski/extmover"

    /// Matches the repository's LICENSE file (MIT).
    static let licenseName = "MIT License"
    static let licenseURL = URL(string: "https://github.com/goniszewski/extmover/blob/main/LICENSE")!

    /// "0.1.0 (1)" from the bundle's version keys; em-dashes when the
    /// keys are absent (unit-test hosts without a full bundle).
    static var versionString: String {
        let info = Bundle.main.infoDictionary
        let short = info?["CFBundleShortVersionString"] as? String ?? "—"
        let build = info?["CFBundleVersion"] as? String ?? "—"
        return "\(short) (\(build))"
    }
}
