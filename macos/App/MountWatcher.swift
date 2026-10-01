import AppKit

/// Observes NSWorkspace mount/unmount/volume-rename notifications and calls
/// `onEvent` once per delivered notification. The debouncing itself does not
/// live here — bursts, duplicates, and unmount/remount pairs are coalesced
/// by the single debounce window in `AppState.requestRefresh()`, the only
/// production callback. No polling: the app process is the watcher, the CLI
/// child stays one-shot.
///
/// Shutdown ownership: `stop()` removes the observers and drops the stored
/// callback, and releasing the watcher stops it too (`deinit`). Deliveries
/// route through the watcher, never straight to the stored callback, so a
/// notification the center had already handed out when teardown happened
/// finds neither observers nor callback and is dropped.
final class MountWatcher {
    private let center: NotificationCenter
    private var onEvent: (() -> Void)?
    private var observers: [NSObjectProtocol] = []

    private static let watchedNames = [
        NSWorkspace.didMountNotification,
        NSWorkspace.didUnmountNotification,
        NSWorkspace.didRenameVolumeNotification,
    ]

    /// `center` is injectable so tests can deliver synthetic notifications
    /// deterministically; production keeps the NSWorkspace center.
    init(center: NotificationCenter = NSWorkspace.shared.notificationCenter,
         onEvent: @escaping () -> Void) {
        self.center = center
        self.onEvent = onEvent
        for name in Self.watchedNames {
            observers.append(center.addObserver(forName: name, object: nil, queue: .main) { [weak self] _ in
                self?.onEvent?()
            })
        }
    }

    /// Explicit teardown: unsubscribes and releases the callback. Idempotent,
    /// and the deinit path as well, so an owner that merely releases the
    /// watcher is equally clean.
    func stop() {
        for observer in observers {
            center.removeObserver(observer)
        }
        observers.removeAll()
        onEvent = nil
    }

    deinit {
        stop()
    }
}
