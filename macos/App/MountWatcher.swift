import AppKit

/// Observes NSWorkspace mount/unmount/volume-rename notifications and turns
/// each into a (debounced) refresh request. No polling: the app process is
/// the watcher, the CLI child stays one-shot.
final class MountWatcher {
    private let onEvent: () -> Void
    private var observers: [NSObjectProtocol] = []

    init(onEvent: @escaping () -> Void) {
        self.onEvent = onEvent
        let center = NSWorkspace.shared.notificationCenter
        let names = [
            NSWorkspace.didMountNotification,
            NSWorkspace.didUnmountNotification,
            NSWorkspace.didRenameVolumeNotification,
        ]
        for name in names {
            observers.append(center.addObserver(forName: name, object: nil, queue: .main) { [onEvent] _ in
                onEvent()
            })
        }
    }

    deinit {
        let center = NSWorkspace.shared.notificationCenter
        observers.forEach { center.removeObserver($0) }
    }
}
