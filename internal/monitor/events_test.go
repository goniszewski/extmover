package monitor

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"extmover/internal/fsevents"
	"extmover/internal/registry"
)

// pinSeams replaces the FSEvents seams for the duration of a test.
func pinSeams(t *testing.T, available bool, watcherErr error) {
	t.Helper()
	origAvail, origNew := fseventsAvailable, newWatcher
	fseventsAvailable = func() bool { return available }
	newWatcher = func(paths []string, latency time.Duration) (*fsevents.Watcher, error) {
		if watcherErr != nil {
			return nil, watcherErr
		}
		return fsevents.NewWatcher(paths, latency)
	}
	t.Cleanup(func() { fseventsAvailable, newWatcher = origAvail, origNew })
}

func TestNewAutoPicksBestBackend(t *testing.T) {
	pinSeams(t, true, nil)
	m, b := NewAuto()
	if b != BackendFSEvents || m.Backend() != BackendFSEvents {
		t.Fatalf("with FSEvents available, got backend %q", b)
	}

	pinSeams(t, false, nil)
	m, b = NewAuto()
	if b != BackendPolling || m.Backend() != BackendPolling {
		t.Fatalf("without FSEvents, got backend %q", b)
	}
}

func TestNewAlwaysPolls(t *testing.T) {
	pinSeams(t, true, nil)
	if m := New(); m.Backend() != BackendPolling {
		t.Fatalf("New must stay on polling, got %q", m.Backend())
	}
}

func TestStartFallsBackToPollingWhenStreamFails(t *testing.T) {
	pinSeams(t, true, errors.New("stream refused"))

	dir := t.TempDir()
	extDir := filepath.Join(dir, "external")
	if err := os.MkdirAll(extDir, 0o755); err != nil {
		t.Fatal(err)
	}
	// Source holds a real directory where the registry recorded a symlink:
	// a conflict the fallback polling must still find.
	srcDir := filepath.Join(dir, "source")
	if err := os.MkdirAll(srcDir, 0o755); err != nil {
		t.Fatal(err)
	}
	entry := &registry.Entry{ID: "t1", Source: srcDir, ExternalPath: extDir}

	m, b := NewAuto(WithRegistryLoader(testRegistry(entry)), WithInterval(20*time.Millisecond))
	if b != BackendFSEvents {
		t.Fatalf("expected fsevents backend, got %q", b)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ch := m.Start(ctx)
	if m.Backend() != BackendPolling {
		t.Fatalf("Start must fall back to polling when the stream fails, got %q", m.Backend())
	}
	select {
	case conflicts := <-ch:
		if len(conflicts) != 1 || conflicts[0].Type != ConflictSymlinkReplaced {
			t.Fatalf("fallback polling delivered wrong conflicts: %+v", conflicts)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("polling fallback delivered no conflict within 5s")
	}
}

// TestEventLoopDetectsSymlinkReplacement is the end-to-end acceptance
// test: with the real FSEvents backend, replacing a managed symlink with
// real data must surface a conflict within one second.
func TestEventLoopDetectsSymlinkReplacement(t *testing.T) {
	if runtime.GOOS != "darwin" || !fsevents.Available() {
		t.Skip("FSEvents backend requires macOS with cgo")
	}
	// Pin HOME: the entry starts healthy, so the initial scan reaches
	// the stored-manifest drift check, which must never read the real
	// registry dir.
	t.Setenv("HOME", t.TempDir())
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	extDir := filepath.Join(dir, "external")
	if err := os.MkdirAll(extDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(extDir, "file.txt"), []byte("data"), 0o644); err != nil {
		t.Fatal(err)
	}
	srcDir := filepath.Join(dir, "source")
	if err := os.Symlink(extDir, srcDir); err != nil {
		t.Fatal(err)
	}
	entry := &registry.Entry{ID: "t1", Source: srcDir, ExternalPath: extDir}

	m, b := NewAuto(WithRegistryLoader(testRegistry(entry)))
	if b != BackendFSEvents {
		t.Skipf("FSEvents backend not selected: %q", b)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ch := m.Start(ctx)
	if m.Backend() != BackendFSEvents {
		t.Fatalf("stream creation failed, fell back to %q", m.Backend())
	}

	// Let the eventLoop's initial scan (which runs in its goroutine) finish
	// before mutating, so the mutation is observed as an event-driven
	// rescan rather than racing the startup scan.
	time.Sleep(300 * time.Millisecond)

	// The entry starts healthy, so nothing has been sent yet.
	start := time.Now()
	if err := os.Remove(srcDir); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(srcDir, 0o755); err != nil {
		t.Fatal(err)
	}

	select {
	case conflicts := <-ch:
		latency := time.Since(start)
		t.Logf("conflict detected after %v", latency)
		if latency > time.Second {
			t.Errorf("detection latency %v exceeds the 1s budget", latency)
		}
		if len(conflicts) != 1 || conflicts[0].Type != ConflictSymlinkReplaced {
			t.Fatalf("wrong conflicts: %+v", conflicts)
		}
		if conflicts[0].Entry.ID != "t1" {
			t.Fatalf("conflict for wrong entry: %+v", conflicts[0].Entry)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("no conflict detected within 10s")
	}
}

func TestWatchRootsSkipsMissingPaths(t *testing.T) {
	dir := t.TempDir()
	existing := filepath.Join(dir, "existing")
	if err := os.MkdirAll(existing, 0o755); err != nil {
		t.Fatal(err)
	}
	entry := &registry.Entry{
		ID:           "t1",
		Source:       filepath.Join(existing, "src"),
		ExternalPath: filepath.Join(dir, "unmounted", "ext"),
	}
	m := New(WithRegistryLoader(testRegistry(entry)))
	roots, sig, err := m.watchRoots()
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range roots {
		if r == filepath.Join(dir, "unmounted") {
			t.Fatalf("missing external parent must be skipped, roots: %v", roots)
		}
	}
	found := false
	for _, r := range roots {
		if r == existing {
			found = true
		}
	}
	if !found {
		t.Fatalf("existing source parent missing from roots: %v", roots)
	}
	if runtime.GOOS == "darwin" {
		found = false
		for _, r := range roots {
			if r == "/Volumes" || r == "/private/Volumes" {
				found = true
			}
		}
		if !found {
			t.Fatalf("/Volumes must be watched for mount events, roots: %v", roots)
		}
	}
	if sig == "" {
		t.Fatal("signature must be non-empty")
	}
}

func TestWatchRootsSignatureTracksRegistry(t *testing.T) {
	dir := t.TempDir()
	entry := &registry.Entry{ID: "t1", Source: filepath.Join(dir, "a"), ExternalPath: filepath.Join(dir, "b")}
	loader := testRegistry(entry)
	m := New(WithRegistryLoader(loader))
	_, sig1, err := m.watchRoots()
	if err != nil {
		t.Fatal(err)
	}

	m2 := New(WithRegistryLoader(testRegistry(entry,
		&registry.Entry{ID: "t2", Source: filepath.Join(dir, "c"), ExternalPath: filepath.Join(dir, "d")})))
	_, sig2, err := m2.watchRoots()
	if err != nil {
		t.Fatal(err)
	}
	if sig1 == sig2 {
		t.Fatal("signature must change when the registry gains an entry")
	}
}

func TestWatchRootsEmptyRegistryStillWatchesVolumes(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("/Volumes exists only on macOS")
	}
	m := New(WithRegistryLoader(testRegistry()))
	roots, _, err := m.watchRoots()
	if err != nil {
		t.Fatal(err)
	}
	if len(roots) == 0 {
		t.Fatal("empty registry must still watch /Volumes on macOS")
	}
}
