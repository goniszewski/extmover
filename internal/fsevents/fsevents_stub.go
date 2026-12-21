//go:build !darwin || !cgo

package fsevents

import "time"

// Available reports whether FSEvents can be used in this build. It is false
// here: this file compiles on non-darwin platforms and on darwin builds
// without cgo (e.g. the cross-compiled GOARCH=amd64 release build).
func Available() bool { return false }

// Watcher is the non-FSEvents stub. NewWatcher always fails with
// ErrUnavailable; the methods exist so callers compile unchanged and can
// fall back to polling.
type Watcher struct{}

// NewWatcher returns ErrUnavailable on platforms without FSEvents.
func NewWatcher(paths []string, latency time.Duration) (*Watcher, error) {
	return nil, ErrUnavailable
}

// C returns nil; no events are ever delivered.
func (w *Watcher) C() <-chan Event { return nil }

// Dropped always returns 0.
func (w *Watcher) Dropped() uint64 { return 0 }

// Close is a no-op.
func (w *Watcher) Close() error { return nil }
