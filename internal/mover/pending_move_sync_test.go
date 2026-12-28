package mover

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// runWithWatchdog runs fn in a goroutine and fails the test if it does not
// return within the timeout: the property under test is termination, so a
// regression must fail the test rather than hang the suite.
func runWithWatchdog(t *testing.T, what string, fn func() error) error {
	t.Helper()
	done := make(chan error, 1)
	go func() { done <- fn() }()
	select {
	case err := <-done:
		return err
	case <-time.After(15 * time.Second):
		t.Fatalf("%s did not terminate within 15s", what)
		return nil
	}
}

// TestSyncStateHierarchyTerminatesWhenHomeIsNotAncestor pins the
// termination fix for the recovery-state ancestor walk: when the state
// dir is not under home, the walk must stop at the filesystem root
// instead of looping forever (filepath.Dir("/") == "/"). The temp root is
// resolved through EvalSymlinks so the walk to "/" crosses only real
// directories (on macOS /var is a symlink, which would stop the walk
// early with the not-a-directory refusal and never reach the root
// branch). Syncing the ancestors up to root is read-only.
func TestSyncStateHierarchyTerminatesWhenHomeIsNotAncestor(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	stateDir := filepath.Join(root, "state", "deep")
	home := filepath.Join(root, "unrelated-home") // not an ancestor of stateDir
	if err := os.MkdirAll(stateDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(home, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := runWithWatchdog(t, "syncStateHierarchy with home outside the state dir",
		func() error { return syncStateHierarchy(stateDir, home) }); err != nil {
		t.Fatalf("syncStateHierarchy: %v", err)
	}
}

// TestSyncStateHierarchyAnchoredAtHome pins the normal path: a state dir
// under home walks up to home and returns nil.
func TestSyncStateHierarchyAnchoredAtHome(t *testing.T) {
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	stateDir := filepath.Join(home, "Library", "Application Support", "extmover", "pending-moves")
	if err := os.MkdirAll(stateDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := runWithWatchdog(t, "syncStateHierarchy anchored at home",
		func() error { return syncStateHierarchy(stateDir, home) }); err != nil {
		t.Fatalf("syncStateHierarchy: %v", err)
	}
}

// TestSyncStateHierarchyRefusesNonDirectory preserves the original guard:
// any path on the walk that is not a real directory refuses.
func TestSyncStateHierarchyRefusesNonDirectory(t *testing.T) {
	root := t.TempDir()
	home := filepath.Join(root, "home")
	stateDir := filepath.Join(root, "state")
	if err := os.MkdirAll(home, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(stateDir, 0o700); err != nil {
		t.Fatal(err)
	}
	// A regular file where the walk expects a directory.
	if err := os.WriteFile(filepath.Join(root, "blocker"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	blocked := filepath.Join(root, "blocker", "state")
	if err := runWithWatchdog(t, "syncStateHierarchy across a regular file",
		func() error { return syncStateHierarchy(blocked, home) }); err == nil {
		t.Fatal("syncStateHierarchy crossed a regular file without refusing")
	}
}
