import SwiftUI

/// Confirmation dialog before ejecting an external disk. Shows which disk
/// will be ejected and warns about tracked links on it. The eject only
/// proceeds after explicit confirmation.
struct EjectConfirmationDialog: View {
    let volume: DiskVolume
    let onConfirm: () -> Void
    let onCancel: () -> Void

    @Environment(\.dismiss) private var dismiss

    var body: some View {
        VStack(alignment: .leading, spacing: 16) {
            Label("Eject \(volume.name)?", systemImage: "eject")
                .font(.title2)
                .fontWeight(.semibold)

            VStack(alignment: .leading, spacing: 8) {
                HStack {
                    Text("Mount point:")
                        .foregroundStyle(.secondary)
                    MonoText(volume.mountPoint, size: MonoSize.caption, color: .primary)
                        .textSelection(.enabled)
                }
                HStack {
                    Text("Free space:")
                        .foregroundStyle(.secondary)
                    MonoText(DiskCard.bytes(volume.freeBytes), size: MonoSize.caption, color: .primary)
                }
            }

            Label {
                Text("Any tracked links on this disk will show as sleeping until it is reconnected. Apps using offloaded data will not be able to access it while the disk is ejected.")
            } icon: {
                Image(systemName: "exclamationmark.triangle.fill")
            }
            .foregroundStyle(DesignSystem.warning)
            .font(.caption)

            Divider()

            HStack {
                Button("Cancel") {
                    onCancel()
                    dismiss()
                }
                .keyboardShortcut(.cancelAction)
                Spacer()
                Button("Eject") {
                    onConfirm()
                    dismiss()
                }
                .keyboardShortcut(.defaultAction)
                .buttonStyle(.borderedProminent)
            }
        }
        .padding(24)
        .frame(minWidth: 400)
    }
}
