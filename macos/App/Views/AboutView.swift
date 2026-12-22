import SwiftUI

/// The About window's content: app identity and version, the author,
/// the source repository, and the license. Every fact comes from
/// AboutInfo — one source of truth shared with the tests.
///
/// Presented by AboutWindowController (AppKit-owned, like the Manager
/// window), never by a SwiftUI scene, so opening it cannot disturb the
/// launch sequence or auto-open at startup.
struct AboutView: View {
    @ObservedObject var app: AppState

    var body: some View {
        VStack(spacing: 14) {
            VStack(spacing: 6) {
                Image(nsImage: NSImage(named: NSImage.applicationIconName) ?? NSImage())
                    .resizable()
                    .frame(width: 64, height: 64)
                Text(AboutInfo.appName)
                    .font(DesignSystem.display(20))
                Text("Version \(AboutInfo.versionString)")
                    .font(.caption)
                    .foregroundStyle(.secondary)
                if let cli = app.cliVersion {
                    Text("Bundled CLI \(cli.cliVersion) (contract v\(Contract.supportedVersion))")
                        .font(.caption2)
                        .foregroundStyle(.tertiary)
                }
                Text(AboutInfo.tagline)
                    .font(.caption)
                    .foregroundStyle(.secondary)
                    .multilineTextAlignment(.center)
                    .fixedSize(horizontal: false, vertical: true)
            }

            Divider()

            VStack(alignment: .leading, spacing: 10) {
                LabeledContent("Author") {
                    Text(AboutInfo.author)
                }
                LabeledContent("Source") {
                    Link(AboutInfo.repositoryDisplay, destination: AboutInfo.repositoryURL)
                }
                LabeledContent("License") {
                    VStack(alignment: .leading, spacing: 2) {
                        Text(AboutInfo.licenseName)
                        Link("Full license text", destination: AboutInfo.licenseURL)
                            .font(.caption)
                    }
                }
            }
            .font(.callout)

            Text(AboutInfo.copyright)
                .font(.caption2)
                .foregroundStyle(.tertiary)
        }
        .padding(20)
        .frame(width: 400)
        .fixedSize(horizontal: false, vertical: true)
    }
}
