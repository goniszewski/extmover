//go:build darwin && cgo

package fsevents

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestAvailableOnDarwinCgo(t *testing.T) {
	if !Available() {
		t.Fatal("Available() = false on a darwin+cgo build")
	}
}

func TestNewWatcherValidatesPaths(t *testing.T) {
	if _, err := NewWatcher(nil, 0); err == nil {
		t.Fatal("expected error for empty path list")
	}
	missing := filepath.Join(t.TempDir(), "does-not-exist")
	if _, err := NewWatcher([]string{missing}, 0); err == nil {
		t.Fatal("expected error for nonexistent watch path")
	}
}

// canonicalTempDir returns t.TempDir() with symlinks resolved, so paths
// derived from it match the canonical spellings FSEvents reports.
func canonicalTempDir(t *testing.T) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestWatcherDeliversCreateEvent(t *testing.T) {
	dir := canonicalTempDir(t)
	w, err := NewWatcher([]string{dir}, 50*time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()

	created := filepath.Join(dir, "new-file.txt")
	if err := os.WriteFile(created, []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}

	deadline := time.After(10 * time.Second)
	for {
		select {
		case e := <-w.C():
			if e.Path == created {
				if e.Flags&FlagItemCreated == 0 {
					t.Fatalf("event for %s missing ItemCreated flag: %#x", created, e.Flags)
				}
				return
			}
		case <-deadline:
			t.Fatalf("no event for created file %s within 10s", created)
		}
	}
}

// TestWatcherSymlinkReplacementLatency is the acceptance test for
// event-driven conflict detection: replacing a symlink with a real
// directory must produce an event for that path within one second.
func TestWatcherSymlinkReplacementLatency(t *testing.T) {
	dir := canonicalTempDir(t)
	target := filepath.Join(dir, "target")
	if err := os.Mkdir(target, 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "link")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}

	w, err := NewWatcher([]string{dir}, 50*time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()

	start := time.Now()
	// An app update replacing the symlink: remove it, write real data.
	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(link, 0o755); err != nil {
		t.Fatal(err)
	}

	deadline := time.After(10 * time.Second)
	for {
		select {
		case e := <-w.C():
			if e.Path != link {
				continue
			}
			latency := time.Since(start)
			t.Logf("symlink replacement detected after %v (flags %#x)", latency, e.Flags)
			if latency > time.Second {
				t.Fatalf("detection latency %v exceeds the 1s budget", latency)
			}
			return
		case <-deadline:
			t.Fatalf("no event for replaced symlink %s within 10s", link)
		}
	}
}

func TestWatcherCloseIsIdempotentAndClosesChannel(t *testing.T) {
	dir := t.TempDir()
	w, err := NewWatcher([]string{dir}, 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatalf("second Close must be a no-op, got %v", err)
	}
	if _, ok := <-w.C(); ok {
		t.Fatal("event channel must be closed after Close")
	}
}

func TestEventFlagHelpers(t *testing.T) {
	e := Event{Flags: FlagMount | FlagItemIsDir}
	if !e.IsMount() || e.IsUnmount() || e.MayHaveDropped() {
		t.Fatalf("flag helpers wrong for mount event: %+v", e)
	}
	d := Event{Flags: FlagKernelDropped}
	if !d.MayHaveDropped() {
		t.Fatal("kernel-dropped event must report MayHaveDropped")
	}
}
