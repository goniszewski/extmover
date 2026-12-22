//go:build darwin && cgo

package fsevents

import (
	"errors"
	"fmt"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"
)

// Available reports whether FSEvents can be used in this build: true on
// macOS builds with cgo enabled, false everywhere else.
func Available() bool { return true }

// nextID hands out watcher ids; ids are process-unique and never reused, so
// a late callback for a destroyed watcher can never alias a new one.
var nextID atomic.Uint64

// Watcher subscribes to FSEvents on a set of paths (each watched
// recursively) and delivers events on a channel. A Watcher is created with
// NewWatcher; Close stops delivery and releases the underlying stream.
//
// Events are delivered best-effort: when the consumer falls behind, events
// are dropped (counted in Dropped) rather than blocking FSEvents dispatch
// threads. Consumers that rescan state on any event — like the monitor —
// stay correct under drops.
type Watcher struct {
	mu      sync.Mutex
	events  chan Event
	id      uint64
	stream  *stream
	closed  bool
	dropped atomic.Uint64
}

// NewWatcher creates and starts a stream over paths. Every path must exist
// at creation time; paths that vanish later keep reporting events (with
// RootChanged flags) until Close. latency is the FSEvents delivery latency;
// values ≤ 0 default to 100ms. File-level granularity and no-defer delivery
// are always requested, so a symlink replacement typically arrives within a
// few hundred milliseconds.
//
// Paths are canonicalized (symlinks resolved) before subscribing: FSEvents
// neither resolves symlinked watch roots nor reports the symlinked
// spelling, so without this a watch on /var/... or /tmp/... would silently
// never fire. Event.Path values are therefore canonical too — consumers
// comparing paths against their own (possibly symlinked) spellings must
// resolve them the same way.
func NewWatcher(paths []string, latency time.Duration) (*Watcher, error) {
	if len(paths) == 0 {
		return nil, errors.New("fsevents: at least one watch path is required")
	}
	canonical := make([]string, len(paths))
	for i, p := range paths {
		resolved, err := filepath.EvalSymlinks(p)
		if err != nil {
			return nil, fmt.Errorf("fsevents: watch path %s: %w", p, err)
		}
		canonical[i] = resolved
	}
	if latency <= 0 {
		latency = 100 * time.Millisecond
	}
	w := &Watcher{
		events: make(chan Event, 256),
		id:     nextID.Add(1),
	}
	s, err := streamCreate(w.id, canonical, latency.Seconds())
	if err != nil {
		return nil, err
	}
	if !streamStart(s) {
		streamDestroy(s)
		return nil, errors.New("fsevents: FSEventStreamStart failed")
	}
	w.stream = s
	watchers.Store(w.id, w)
	return w, nil
}

// C returns the event channel. The channel is closed by Close; until then
// events arrive in delivery order per dispatch queue (concurrent queues may
// interleave events from different paths).
func (w *Watcher) C() <-chan Event { return w.events }

// Dropped returns how many events were dropped because the consumer fell
// behind. Consumers that rescan on any event can ignore this; it is exposed
// for diagnostics and tests.
func (w *Watcher) Dropped() uint64 { return w.dropped.Load() }

// deliver routes one event to the channel. Called from FSEvents dispatch
// threads via the exported callback; serialized with Close through mu.
func (w *Watcher) deliver(e Event) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed {
		return
	}
	select {
	case w.events <- e:
	default:
		w.dropped.Add(1)
	}
}

// Close stops the stream, unregisters the watcher, and closes the event
// channel. It is idempotent. Ordering matters: the watcher is unregistered
// before the stream is destroyed so late callbacks find no route, and the
// channel is closed only under mu after closed is set, so no deliver can be
// mid-send when the close happens.
func (w *Watcher) Close() error {
	w.mu.Lock()
	if w.closed {
		w.mu.Unlock()
		return nil
	}
	w.closed = true
	w.mu.Unlock()

	watchers.Delete(w.id)
	streamDestroy(w.stream)

	w.mu.Lock()
	close(w.events)
	w.mu.Unlock()
	return nil
}
