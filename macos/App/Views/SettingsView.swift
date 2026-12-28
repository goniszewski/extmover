import SwiftUI

/// Settings: app lifecycle, CLI identity (version, path health, and the
/// recovery affordance for a broken CLI path override), and the
/// removable-volumes permission explanation (TCC prompts on first real
/// volume access).
struct SettingsView: View {
    @EnvironmentObject private var app: AppState
    /// The stored CLI path override — the same UserDefaults key
    /// `ProcessCLIRunner.bundled()` reads; an empty string means the
    /// bundled CLI (the runner treats empty and absent identically).
    @AppStorage(CLIPathHealth.overrideDefaultsKey) private var cliPathOverride = ""
    /// The Quick move default destination — the same UserDefaults key
    /// QuickMovePopover reads; empty means automatic (fullest disk).
    @AppStorage(DefaultDestination.defaultsKey) private var defaultDestinationUUID = ""
    /// Whether the quick tutorial opens at launch — the same key
    /// TutorialLaunch reads in the app delegate; absent means show.
    @AppStorage(TutorialLaunch.defaultsKey) private var showTutorialOnStartup = true

    var body: some View {
        Form {
            Section("Menu bar") {
                Text("Extmover stays available from the Dock, app menu, and menu-bar icon while it runs. Closing the Manager or Settings leaves monitoring active; use Quit to stop the app. If macOS hides the icon, reopen the Manager from the Dock or File menu.")
                    .font(.caption)
                    .foregroundStyle(.secondary)
            }
            Section("Bundled CLI") {
                LabeledContent("Version", value: versionRow)
                LabeledContent("Build", value: app.cliVersion?.buildCommit ?? "—")
                LabeledContent("Runtime", value: app.cliVersion.map { "\($0.goVersion), \($0.arch)" } ?? "—")
                CLIPathSection(health: CLIPathHealth.evaluate(override: cliPathOverride),
                               phase: app.phase,
                               useBundledCLI: { cliPathOverride = "" })
                Text("The app never writes the registry directly. Read-only commands (version, status, disks, verify, history) run freely; mutating operations (move, restore, repair, undo) run only through the bundled CLI, one at a time, after your explicit confirmation. Eject runs the system diskutil through the same bounded, cancellable child machinery — also only after confirmation, and refused while another operation is in flight.")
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
            Section("Quick move") {
                Picker("Default destination", selection: $defaultDestinationUUID) {
                    Text("Automatic — fullest disk").tag("")
                    ForEach(app.disks?.disks ?? [], id: \.uuid) { disk in
                        Text("\(disk.name) · \(DiskCard.bytes(disk.freeBytes)) free").tag(disk.uuid)
                    }
                }
                .pickerStyle(.menu)
                Text("Preselected destination for Move… on the Home suggestions. A different disk can always be picked for a single move — or set as the new default right in the Move… popover.")
                    .font(.caption)
                    .foregroundStyle(.secondary)
            }
            Section("Tutorial") {
                Toggle("Show tutorial on startup", isOn: $showTutorialOnStartup)
                Button("Show Tutorial Now") {
                    AppDelegate.openTutorialWindow()
                }
                Text("The quick tutorial introduces the move-and-link loop and the Manager's views. Turning the toggle off stops it opening at every launch; it can always be reopened here.")
                    .font(.caption)
                    .foregroundStyle(.secondary)
            }
        }
        .formStyle(.grouped)
        .frame(width: 460)
        .frame(minHeight: 380)
    }

    /// Truthful placeholder: "checking…" only while the handshake is still
    /// running; once it has answered, the version is either known or the
    /// CLI is unavailable.
    private var versionRow: String {
        if let version = app.cliVersion { return "\(version.cliVersion) (contract v1)" }
        return app.phase == .handshaking ? "checking…" : "unavailable"
    }
}

/// Why the app would fail to spawn its CLI, derived read-only from the
/// stored override and the bundled location: existence and executability
/// only — nothing is ever spawned from here, and no shell ever sees a path.
enum CLIPathHealth: Equatable {
    /// The UserDefaults key `ProcessCLIRunner.bundled()` reads. Pinned here
    /// because this file owns the only UI that writes it; an empty string
    /// means "use the bundled CLI".
    static let overrideDefaultsKey = "cliPathOverride"

    case bundled(path: String)
    case bundledMissing(path: String)
    case overrideValid(path: String)
    case overrideMissing(path: String)
    case overrideNotExecutable(path: String)

    /// Emptiness uses the same rule as `ProcessCLIRunner.bundled()` (plain
    /// `isEmpty`, no trimming) so the pane can never disagree with the
    /// runner about which binary will run.
    static func evaluate(override: String,
                         resourcesURL: URL? = Bundle.main.resourceURL,
                         fileManager: FileManager = .default) -> CLIPathHealth {
        let bundledPath = resourcesURL.map { $0.appendingPathComponent("cli/extmover").path }
            ?? "(bundled CLI path unknown)"
        guard !override.isEmpty else {
            return spawnableFile(at: bundledPath, fileManager: fileManager)
                ? .bundled(path: bundledPath)
                : .bundledMissing(path: bundledPath)
        }
        let path = (override as NSString).expandingTildeInPath
        var isDirectory: ObjCBool = false
        guard fileManager.fileExists(atPath: path, isDirectory: &isDirectory) else {
            return .overrideMissing(path: path)
        }
        guard !isDirectory.boolValue, fileManager.isExecutableFile(atPath: path) else {
            return .overrideNotExecutable(path: path)
        }
        return .overrideValid(path: path)
    }

    private static func spawnableFile(at path: String, fileManager: FileManager) -> Bool {
        var isDirectory: ObjCBool = false
        return fileManager.fileExists(atPath: path, isDirectory: &isDirectory)
            && !isDirectory.boolValue
            && fileManager.isExecutableFile(atPath: path)
    }
}

/// The path half of the "Bundled CLI" section: where the binary the app
/// will spawn lives, and the recovery card when that identity is broken.
/// Rendered from plain inputs so every branch is testable without touching
/// real defaults.
struct CLIPathSection: View {
    let health: CLIPathHealth
    let phase: AppState.Phase
    let useBundledCLI: () -> Void

    var body: some View {
        switch health {
        case let .bundled(path):
            LabeledContent("Path", value: path)
                .textSelection(.enabled)
            if phase != .ready {
                Text("If the CLI path was changed, quit and reopen Extmover to apply it.")
                    .font(.caption)
                    .foregroundStyle(.secondary)
            }
        case let .bundledMissing(path):
            CLIRecoveryCard(icon: "xmark.shield.fill",
                            tint: .red,
                            title: "Bundled CLI is missing",
                            status: "Reinstall Extmover to restore the CLI.",
                            path: path)
        case let .overrideValid(path):
            LabeledContent("Path", value: path)
                .textSelection(.enabled)
            Text("Using the CLI path override; the bundled CLI is ignored.")
                .font(.caption)
                .foregroundStyle(.secondary)
        case let .overrideMissing(path):
            brokenOverrideCard(path: path, problem: "does not exist")
        case let .overrideNotExecutable(path):
            brokenOverrideCard(path: path, problem: "is not an executable file")
        }
    }

    @ViewBuilder
    private func brokenOverrideCard(path: String, problem: String) -> some View {
        CLIRecoveryCard(icon: "exclamationmark.triangle.fill",
                        tint: .orange,
                        title: "CLI path override is broken",
                        status: "The override path \(problem), so every CLI check fails.",
                        path: path,
                        actionTitle: "Use Bundled CLI",
                        action: useBundledCLI,
                        explanation: "The change applies the next time Extmover starts.")
    }
}

/// The recovery card for a CLI identity/path failure, laid out in scan
/// order: the status headline, then one concise sentence naming the problem
/// and its consequence, then the concrete path on its own selectable line
/// (visually bounded, fully exposed to accessibility), then the single
/// in-app action when the app can actually fix something, and only after
/// that the optional explanation. The children stay individually reachable
/// so the action remains keyboard-activatable. The panel's and manager's
/// gates keep the shared `GateCard`; this pane needs the separated reading
/// order because its recovery copy carries a path.
struct CLIRecoveryCard: View {
    let icon: String
    let tint: Color
    let title: String
    let status: String
    let path: String
    var actionTitle: String? = nil
    var action: (() -> Void)? = nil
    var explanation: String? = nil

    var body: some View {
        VStack(alignment: .leading, spacing: 6) {
            Label(title, systemImage: icon)
                .font(.headline)
                .foregroundStyle(tint)
            Text(status)
                .font(.caption)
                .foregroundStyle(.secondary)
            Text(path)
                .font(.caption2)
                .foregroundStyle(.secondary)
                .textSelection(.enabled)
                .lineLimit(2)
                .truncationMode(.middle)
                .accessibilityLabel(path)
            if let actionTitle, let action {
                Button(actionTitle, action: action)
            }
            if let explanation {
                Text(explanation)
                    .font(.caption2)
                    .foregroundStyle(.tertiary)
            }
        }
        .padding(10)
        .frame(maxWidth: .infinity, alignment: .leading)
        .background(tint.opacity(0.08), in: RoundedRectangle(cornerRadius: 8))
    }
}
