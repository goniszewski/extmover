import SwiftUI

/// Settings: app lifecycle, CLI identity, and the removable-volumes
/// permission explanation (TCC prompts on first real volume access).
struct SettingsView: View {
    @EnvironmentObject private var app: AppState

    var body: some View {
        Form {
            Section("Menu bar") {
                Text("Extmover stays available from its menu-bar icon while it runs. Closing the Manager or Settings leaves monitoring active; Quit in the menu-bar popover stops the app. If macOS hides the icon, opening Extmover again from Finder brings back the Manager.")
                    .font(.caption)
                    .foregroundStyle(.secondary)
            }
            Section("Bundled CLI") {
                LabeledContent("Version", value: app.cliVersion.map { "\($0.cliVersion) (contract v1)" } ?? "checking…")
                LabeledContent("Build", value: app.cliVersion?.buildCommit ?? "—")
                LabeledContent("Runtime", value: app.cliVersion.map { "\($0.goVersion), \($0.arch)" } ?? "—")
                Text("The app runs only read-only commands (version, status, disks). The bundled CLI writes the registry — never this app.")
                    .font(.caption)
                    .foregroundStyle(.secondary)
            }
            Section("Removable volumes permission") {
                Text("The first time Extmover checks links on a removable disk, macOS asks for permission to access removable volumes. Grant it so status can be verified; without it, links on those disks read as unverified.")
                    .font(.caption)
                Text("To review or reset: System Settings ▸ Privacy & Security ▸ Files and Folders, or `tccutil reset SystemPolicyRemovableVolumes dev.goniszewski.extmover.app` in Terminal.")
                    .font(.caption)
                    .foregroundStyle(.secondary)
                    .textSelection(.enabled)
            }
        }
        .formStyle(.grouped)
        .frame(width: 460, height: 380)
    }
}
