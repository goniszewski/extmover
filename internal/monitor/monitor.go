// Package monitor provides opt-in, cancellable monitoring of registered
// entries for symlink health and conflict detection. When an application
// update replaces a managed symlink with real data, the monitor detects
// the conflict and reports it — preserving both sides. It never auto-
// heals by deleting data; resolution is always explicit.
//
// The monitor is strictly opt-in: nothing runs unless Start is called.
// Two interchangeable backends detect changes (see Backend):
//
//   - polling (default): scans the registry at a configurable interval.
//   - FSEvents (macOS, via NewAuto): subscribes to native filesystem
//     events on the entries' parent directories and /Volumes, rescanning
//     within milliseconds of a change. Falls back to polling whenever
//     FSEvents is unavailable or a stream cannot be created.
//
// Both backends share ScanOnce and the Conflict type, so detection and
// resolution logic is identical no matter which backend fired.
package monitor

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"extmover/internal/mover"
	"extmover/internal/registry"
)

// ConflictType classifies a detected symlink health issue.
type ConflictType string

const (
	// ConflictSymlinkReplaced means the source path held a symlink but now
	// holds a real file or directory (e.g. an app update wrote new data).
	ConflictSymlinkReplaced ConflictType = "symlink-replaced"
	// ConflictSymlinkRetargeted means the source is still a symlink but
	// points to a different target than the registered external path.
	ConflictSymlinkRetargeted ConflictType = "symlink-retargeted"
	// ConflictSymlinkMissing means the source path no longer exists.
	ConflictSymlinkMissing ConflictType = "symlink-missing"
	// ConflictExternalMissing means the external copy is gone (disk
	// offline or data deleted).
	ConflictExternalMissing ConflictType = "external-missing"
	// ConflictExternalDrift means the external copy's content differs from
	// the stored move-time manifest. The difference is real but its cause
	// is not knowable from here: edits made THROUGH the managed symlink
	// (the link exists precisely so apps keep working through the original
	// path, and every such write lands in the external tree) are
	// indistinguishable from changes made directly on the volume, so this
	// conflict fires on ordinary use as well as on tampering. The detail
	// and resolution plan say exactly that instead of claiming the data
	// changed "behind the user's back" (fresh-review finding F6).
	ConflictExternalDrift ConflictType = "external-drift"
)

// Conflict describes a detected symlink health issue. Both sides are
// preserved — the monitor never deletes or modifies data.
type Conflict struct {
	Entry         *registry.Entry `json:"entry"`
	Type          ConflictType    `json:"type"`
	SourceState   string          `json:"source_state"`   // what's at the source now
	ExternalState string          `json:"external_state"` // what's at the external path
	Detail        string          `json:"detail,omitempty"`
	DetectedAt    time.Time       `json:"detected_at"`
}

// Monitor watches registered entries for symlink health. It is opt-in:
// creating a Monitor has no side effects; Start begins watching. The
// backend (polling or FSEvents) is chosen at construction — New always
// polls, NewAuto prefers FSEvents — and Start falls back to polling if an
// FSEvents stream cannot be created.
type Monitor struct {
	interval time.Duration
	loadReg  func() (*registry.Registry, error)
	backend  Backend
}

// Option configures a Monitor.
type Option func(*Monitor)

// WithInterval sets the polling interval. Default: 30 seconds. The
// interval must be positive: time.NewTicker panics otherwise, so the CLI
// refuses non-positive values at its construction chokepoint
// (newMonitorForBackend) before a Monitor is ever built.
func WithInterval(d time.Duration) Option {
	return func(m *Monitor) { m.interval = d }
}

// WithRegistryLoader sets a custom registry loader (for testing).
func WithRegistryLoader(fn func() (*registry.Registry, error)) Option {
	return func(m *Monitor) { m.loadReg = fn }
}

// New creates a polling Monitor. No goroutines are started.
func New(opts ...Option) *Monitor {
	m := &Monitor{
		interval: 30 * time.Second,
		loadReg:  registry.Load,
		backend:  BackendPolling,
	}
	for _, o := range opts {
		o(m)
	}
	return m
}

// ScanOnce checks all registered entries for conflicts and returns them.
// It is read-only: no files, symlinks, or registry entries are modified.
func (m *Monitor) ScanOnce() ([]Conflict, error) {
	reg, err := m.loadReg()
	if err != nil {
		return nil, fmt.Errorf("load registry: %w", err)
	}

	var conflicts []Conflict
	now := time.Now().UTC()
	for _, e := range reg.Entries {
		if c := checkEntry(e, now); c != nil {
			conflicts = append(conflicts, *c)
		}
	}
	return conflicts, nil}

// Start begins watching with the configured backend. It returns a channel
// that receives conflict batches. The channel is closed when ctx is
// cancelled. Start is non-blocking; the watching runs in a goroutine.
//
// With the FSEvents backend, Start tries to create the event stream
// synchronously; if that fails (a watch root vanished, FSEvents refused),
// the monitor falls back to polling and Backend reports BackendPolling
// after Start returns.
//
// The monitor is strictly read-only. It never modifies files, symlinks,
// or the registry.
func (m *Monitor) Start(ctx context.Context) <-chan []Conflict {
	ch := make(chan []Conflict, 1)
	if m.backend == BackendFSEvents {
		if w, sig, err := m.buildWatcher(); err == nil {
			go m.eventLoop(ctx, ch, w, sig)
			return ch
		}
		// Graceful fallback: FSEvents could not start; poll instead.
		m.backend = BackendPolling
	}
	go m.pollLoop(ctx, ch)
	return ch
}

// pollLoop is the polling backend: scan immediately, then at every
// interval tick. It runs until ctx is cancelled.
func (m *Monitor) pollLoop(ctx context.Context, ch chan []Conflict) {
	defer close(ch)
	ticker := time.NewTicker(m.interval)
	defer ticker.Stop()

	// Scan immediately on start.
	if conflicts, err := m.ScanOnce(); err == nil && len(conflicts) > 0 {
		select {
		case ch <- conflicts:
		case <-ctx.Done():
			return
		}
	}

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			conflicts, err := m.ScanOnce()
			if err != nil {
				continue // transient registry error; keep polling
			}
			if len(conflicts) > 0 {
				select {
				case ch <- conflicts:
				case <-ctx.Done():
					return
				}
			}
		}
	}
}

// checkEntry examines one registry entry for conflicts. Returns nil if
// the entry is healthy.
func checkEntry(e *registry.Entry, now time.Time) *Conflict {
	// Check external copy first — if it's gone, that's the most severe issue.
	if _, err := os.Lstat(e.ExternalPath); err != nil {
		return &Conflict{
			Entry:         e,
			Type:          ConflictExternalMissing,
			SourceState:   describePath(e.Source),
			ExternalState: "missing",
			Detail:        fmt.Sprintf("external copy not found: %v", err),
			DetectedAt:    now,
		}
	}

	// Check the source symlink.
	fi, err := os.Lstat(e.Source)
	switch {
	case err != nil && os.IsNotExist(err):
		return &Conflict{
			Entry:         e,
			Type:          ConflictSymlinkMissing,
			SourceState:   "missing",
			ExternalState: "present",
			Detail:        "source path no longer exists",
			DetectedAt:    now,
		}
	case err != nil:
		return &Conflict{
			Entry:         e,
			Type:          ConflictSymlinkMissing,
			SourceState:   "unreadable",
			ExternalState: "present",
			Detail:        fmt.Sprintf("cannot stat source: %v", err),
			DetectedAt:    now,
		}
	case fi.Mode()&fs.ModeSymlink == 0:
		// Source is a real file/dir — an app replaced the symlink.
		kind := "file"
		if fi.IsDir() {
			kind = "directory"
		}
		return &Conflict{
			Entry:         e,
			Type:          ConflictSymlinkReplaced,
			SourceState:   kind,
			ExternalState: "present",
			Detail:        fmt.Sprintf("source is now a real %s, not a symlink (app update?)", kind),
			DetectedAt:    now,
		}
	}

	// Source is a symlink — check it points to the right place.
	target, err := os.Readlink(e.Source)
	if err != nil {
		return &Conflict{
			Entry:         e,
			Type:          ConflictSymlinkRetargeted,
			SourceState:   "symlink-unreadable",
			ExternalState: "present",
			Detail:        fmt.Sprintf("cannot read symlink: %v", err),
			DetectedAt:    now,
		}
	}
	// Resolve relative targets.
	if !filepath.IsAbs(target) {
		target = filepath.Join(filepath.Dir(e.Source), target)
	}
	target = filepath.Clean(target)
	expected := filepath.Clean(e.ExternalPath)
	if target != expected {
		return &Conflict{
			Entry:         e,
			Type:          ConflictSymlinkRetargeted,
			SourceState:   "symlink -> " + target,
			ExternalState: "present at " + expected,
			Detail:        fmt.Sprintf("symlink points to %s, expected %s", target, expected),
			DetectedAt:    now,
		}
	}

	// Symlink and external copy are otherwise healthy: compare the
	// external copy's current content against the entry's stored
	// manifest. A difference is external-drift — but note what that does
	// and does not mean: the managed symlink exists so applications keep
	// working through the original path, and every write through it lands
	// in the external tree, so ordinary use diverges from the move-time
	// baseline exactly like a change made directly on the volume would.
	// The two are indistinguishable from here, so the conflict reports
	// the observable fact (content differs from the baseline) and the
	// resolution plan says so, rather than claiming the data changed
	// behind the user's back (fresh-review finding F6).
	//
	// Any error means the comparison could not be performed (no stored
	// manifest, foreign or corrupt manifest, unreadable copy). That is
	// not drift, and the monitor stays silent rather than mislabeling an
	// unperformed comparison: extmover verify surfaces those conditions
	// when the user inspects the entry, and restore/undo refuse on them,
	// so no destructive operation proceeds on an unassessable baseline.
	// Emitting a conflict here would also cry wolf on every imported or
	// pre-manifest entry, which has no baseline to drift from.
	//
	// Cost: the check hashes the whole external tree on every scan of
	// every healthy entry (SHA-256 per file), like extmover verify does
	// on demand. A size/mtime pre-filter was rejected — a same-size
	// content change with a preserved mtime is exactly the silent drift
	// this check exists to catch. The monitor is opt-in, the interval is
	// user-configurable, and the FSEvents backend rescans only on
	// events, so the cost is proportionate to the guarantee.
	drifted, summary, err := mover.CheckExternalDrift(e)
	if err != nil {
		return nil
	}
	if drifted {
		return &Conflict{
			Entry:         e,
			Type:          ConflictExternalDrift,
			SourceState:   "symlink -> " + expected,
			ExternalState: "present, content differs from stored manifest",
			Detail:        summary,
			DetectedAt:    now,
		}
	}

	return nil // healthy
}

// describePath returns a short description of what's at a path.
func describePath(path string) string {
	fi, err := os.Lstat(path)
	if err != nil {
		return "missing"
	}
	if fi.Mode()&fs.ModeSymlink != 0 {
		return "symlink"
	}
	if fi.IsDir() {
		return "directory"
	}
	return "file"
}

// ResolutionPlan describes how to resolve a conflict while preserving
// both sides. It is advisory — the caller decides whether to execute.
type ResolutionPlan struct {
	Conflict    Conflict `json:"conflict"`
	Steps       []string `json:"steps"`
	PreservesBoth bool   `json:"preserves_both"`
	Command     string   `json:"command,omitempty"`
}

// PlanResolution generates a conflict resolution plan that preserves
// both sides. It never recommends deleting data.
func PlanResolution(c Conflict) ResolutionPlan {
	plan := ResolutionPlan{
		Conflict:     c,
		PreservesBoth: true,
	}

	switch c.Type {
	case ConflictSymlinkReplaced:
		plan.Steps = []string{
			fmt.Sprintf("1. Move the new data at %s aside (e.g. to %s.conflict-backup)", c.Entry.Source, c.Entry.Source),
			fmt.Sprintf("2. Recreate the symlink: ln -s %s %s", c.Entry.ExternalPath, c.Entry.Source),
			"3. Compare the new data with the external copy and merge manually",
			"4. Remove the conflict backup only after verifying the merge",
		}
		plan.Command = fmt.Sprintf("extmover repair %s", c.Entry.Source)

	case ConflictSymlinkRetargeted:
		plan.Steps = []string{
			fmt.Sprintf("1. Verify the new target (%s) is intentional", c.SourceState),
			fmt.Sprintf("2. If not, recreate the symlink: ln -sf %s %s", c.Entry.ExternalPath, c.Entry.Source),
			"3. If yes, update the registry entry to match the new target",
		}
		plan.Command = fmt.Sprintf("extmover repair %s", c.Entry.Source)

	case ConflictSymlinkMissing:
		plan.Steps = []string{
			fmt.Sprintf("1. Recreate the symlink: ln -s %s %s", c.Entry.ExternalPath, c.Entry.Source),
			"2. Verify the external copy is intact before recreating",
		}
		plan.Command = fmt.Sprintf("extmover repair %s", c.Entry.Source)

	case ConflictExternalMissing:
		plan.Steps = []string{
			"1. Reconnect or remount the external drive",
			"2. If the drive is permanently gone, restore from backup",
			"3. Do NOT delete the symlink — it may be the only reference to the data location",
		}
		plan.PreservesBoth = false // external data is already gone

	case ConflictExternalDrift:
		// Manual-only: there is no safe one-command resolution, so
		// Command stays empty and auto-resolve never applies (the CLI
		// only auto-resolves symlink-missing). A human must judge
		// whether the new external content is intentional before any
		// re-baseline; both sides are preserved either way. The steps
		// say plainly that through-symlink edits — normal use — are the
		// common cause, because the monitor cannot tell them apart from
		// changes made directly on the volume (fresh-review finding F6).
		plan.Steps = []string{
			"Note: edits made through the managed symlink land in the external tree and show up here — that is ordinary use, not necessarily tampering; the monitor cannot tell the two apart",
			fmt.Sprintf("1. Inspect the drift: extmover verify %s", c.Entry.Source),
			fmt.Sprintf("2. If the changes are intentional (including your own through-link edits), re-baseline: extmover verify %s --baseline", c.Entry.Source),
			"3. If the changes are unexpected, investigate before proceeding — do not delete either side",
		}
	}
	return plan
}
