package monitor

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"extmover/internal/fsevents"
)

// Backend identifies how a Monitor detects changes.
type Backend string

const (
	// BackendPolling rescans the registry at a fixed interval.
	BackendPolling Backend = "polling"
	// BackendFSEvents rescans within milliseconds of a native filesystem
	// event on a watched path (macOS only; see internal/fsevents).
	BackendFSEvents Backend = "fsevents"
)

// fseventsAvailable and newWatcher are seams so tests can exercise the
// fallback path without depending on the host platform.
var (
	fseventsAvailable = fsevents.Available
	newWatcher        = fsevents.NewWatcher
)

// fsEventsLatency is the FSEvents delivery latency requested for monitor
// streams. Combined with the debounce delay in eventLoop, a symlink
// replacement is typically detected well under a second after it happens.
const fsEventsLatency = 100 * time.Millisecond

// eventDebounce coalesces bursts of FSEvents events into one rescan. A
// replaced symlink usually produces several events (remove + create);
// rescanning once per burst keeps the monitor cheap on busy directories.
const eventDebounce = 150 * time.Millisecond

// NewAuto creates a Monitor on the best available backend: FSEvents when
// the platform provides it, polling otherwise. The returned Backend says
// which one was chosen; Start can still fall back to polling at runtime if
// the FSEvents stream cannot be created (Backend then reports polling).
func NewAuto(opts ...Option) (*Monitor, Backend) {
	m := New(opts...)
	if fseventsAvailable() {
		m.backend = BackendFSEvents
		return m, BackendFSEvents
	}
	return m, BackendPolling
}

// Backend reports the monitor's current backend. Before Start it is the
// configured backend; after Start it reflects a runtime fallback to polling
// if the FSEvents stream could not be created.
func (m *Monitor) Backend() Backend { return m.backend }

// buildWatcher creates an FSEvents stream over the current watch roots and
// returns it with the registry signature the roots were derived from.
func (m *Monitor) buildWatcher() (*fsevents.Watcher, string, error) {
	roots, sig, err := m.watchRoots()
	if err != nil {
		return nil, "", err
	}
	w, err := newWatcher(roots, fsEventsLatency)
	if err != nil {
		return nil, "", err
	}
	return w, sig, nil
}

// watchRoots computes the directories to subscribe to and a signature of
// the registry state they were derived from. Roots are the parent
// directories of every entry's source and external path (FSEvents watches
// recursively and reports a replaced directory in its parent's stream, so
// the parent — not the entry path itself — is the right subscription), plus
// /Volumes so mount and unmount events rescan immediately. Roots that do
// not exist are skipped: an external path on an unmounted disk must not
// kill the whole stream, and a later /Volumes event triggers a rebuild that
// picks the root up once it appears.
func (m *Monitor) watchRoots() ([]string, string, error) {
	reg, err := m.loadReg()
	if err != nil {
		return nil, "", fmt.Errorf("load registry: %w", err)
	}
	seen := make(map[string]bool)
	var roots []string
	add := func(p string) {
		if p == "" || p == "." || p == "/" || seen[p] {
			return
		}
		if _, err := os.Lstat(p); err != nil {
			return // vanished or never existed; skip, rebuild picks it up later
		}
		seen[p] = true
		roots = append(roots, p)
	}
	var sigParts []string
	for _, e := range reg.Entries {
		add(filepath.Dir(e.Source))
		add(filepath.Dir(e.ExternalPath))
		sigParts = append(sigParts, e.ID+":"+e.Source+":"+e.ExternalPath)
	}
	add("/Volumes")
	if len(roots) == 0 {
		return nil, "", fmt.Errorf("no existing watch roots")
	}
	return roots, strings.Join(sigParts, "\n"), nil
}

// eventLoop is the FSEvents backend: rescan on every debounced burst of
// filesystem events, reusing ScanOnce so detection logic is identical to
// the polling backend. When the registry changes (entries added or removed
// while watching), the stream is rebuilt over the new roots.
func (m *Monitor) eventLoop(ctx context.Context, ch chan []Conflict, w *fsevents.Watcher, sig string) {
	defer close(ch)
	defer func() { w.Close() }()

	send := func(conflicts []Conflict) bool {
		select {
		case ch <- conflicts:
			return true
		case <-ctx.Done():
			return false
		}
	}

	// Scan immediately on start, like the polling backend.
	if conflicts, err := m.ScanOnce(); err == nil && len(conflicts) > 0 {
		if !send(conflicts) {
			return
		}
	}

	var debounce *time.Timer
	var debounceC <-chan time.Time
	schedule := func() {
		if debounce == nil {
			debounce = time.NewTimer(eventDebounce)
		} else {
			debounce.Reset(eventDebounce)
		}
		debounceC = debounce.C
	}
	defer func() {
		if debounce != nil {
			debounce.Stop()
		}
	}()

	for {
		select {
		case <-ctx.Done():
			return
		case _, ok := <-w.C():
			if !ok {
				return // watcher closed underneath us
			}
			schedule()
		case <-debounceC:
			debounceC = nil

			// Rebuild the stream when the registry changed so new
			// entries are covered. A failed rebuild keeps the old
			// stream; the next event tries again.
			if newRoots, newSig, err := m.watchRoots(); err == nil && newSig != sig {
				if nw, err := newWatcher(newRoots, fsEventsLatency); err == nil {
					w.Close()
					w = nw
					sig = newSig
				}
			}

			conflicts, err := m.ScanOnce()
			if err != nil {
				continue // transient registry error; keep watching
			}
			if len(conflicts) > 0 {
				if !send(conflicts) {
					return
				}
			}
		}
	}
}
