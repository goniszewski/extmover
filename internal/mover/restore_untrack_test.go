package mover

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"extmover/internal/registry"
)

// TestRestoreUntracksInsideTransaction pins the atomic untrack: with
// RestoreOptions.Untrack set, a successful restore removes the entry inside
// the engine's own registry transaction — the CLI no longer untracks in a
// separate step after the external copy may already be deleted.
func TestRestoreUntracksInsideTransaction(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	regPath := filepath.Join(home, "registry.json")
	swapCommit(t, regPath)

	fx := makeFidelityFixture(t, filepath.Join(home, "src", "item"))
	dst := filepath.Join(home, "Volumes", "TestDisk", "item")
	entry, err := Move(MoveOptions{Source: fx.root, Destination: dst})
	if err != nil {
		t.Fatalf("Move: %v", err)
	}
	seedRegistry(t, regPath, entry)

	if err := Restore(RestoreOptions{Entry: entry, Untrack: true}); err != nil {
		t.Fatalf("Restore: %v", err)
	}

	onDisk, err := registry.MutatePath(regPath, func(*registry.Registry) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	if len(onDisk.Entries) != 0 {
		t.Errorf("entry still registered after untracking restore: %+v", onDisk.Entries)
	}
	requireNotExist(t, dst, "external copy")
	if fi := mustLstat(t, fx.root); fi.Mode()&os.ModeSymlink != 0 {
		t.Error("source still a symlink after restore")
	}
}

// TestRestoreUntrackFailureRollsBack is the P1 regression test for the
// non-atomic untrack: previously runRestore removed the entry in a separate
// transaction after mover.Restore had already deleted the external copy, so
// a persist failure exited 1 with the restore fully done and a stale entry
// pointing at a deleted path — unrecoverable without hand-editing the
// registry. Now the untrack happens inside Restore before the external
// deletion, and a failure rolls the swap back: symlink restored, external
// copy intact, registry byte-identical, no residue.
func TestRestoreUntrackFailureRollsBack(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	regPath := filepath.Join(home, "registry.json")
	swapCommit(t, regPath)

	fx := makeFidelityFixture(t, filepath.Join(home, "src", "item"))
	dst := filepath.Join(home, "Volumes", "TestDisk", "item")
	entry, err := Move(MoveOptions{Source: fx.root, Destination: dst})
	if err != nil {
		t.Fatalf("Move: %v", err)
	}
	seedRegistry(t, regPath, entry)
	regBefore, err := os.ReadFile(regPath)
	if err != nil {
		t.Fatal(err)
	}
	extBefore, err := buildManifest(dst)
	if err != nil {
		t.Fatalf("manifest external: %v", err)
	}

	// Simulate saveAtomic failing after the transaction body ran: the body
	// executes against a shadow copy of the registry (performing the real
	// untrack), then the persist fails, leaving the real registry file
	// untouched.
	orig := seamCommit
	seamCommit = func(fn func(*registry.Registry) error) (*registry.Registry, error) {
		shadow := regPath + ".shadow"
		data, rerr := os.ReadFile(regPath)
		if rerr != nil {
			return nil, rerr
		}
		if werr := os.WriteFile(shadow, data, 0o644); werr != nil {
			return nil, werr
		}
		defer os.Remove(shadow)
		if _, merr := registry.MutatePath(shadow, fn); merr != nil {
			return nil, merr
		}
		return nil, errors.New("simulated registry persist failure")
	}
	t.Cleanup(func() { seamCommit = orig })

	err = Restore(RestoreOptions{Entry: entry, Untrack: true})
	if err == nil {
		t.Fatal("Restore succeeded despite the untrack persist failure")
	}
	if !strings.Contains(err.Error(), "simulated registry persist failure") {
		t.Fatalf("error = %v, want the persist failure", err)
	}
	if !strings.Contains(err.Error(), "rolled back") {
		t.Fatalf("error = %v, want it to report the rollback", err)
	}

	// The filesystem is back to its pre-restore state.
	if got := linkTarget(t, fx.root); got != dst {
		t.Errorf("source is not the recorded symlink after rollback: %q", got)
	}
	if fi := mustLstat(t, fx.root); fi.Mode()&os.ModeSymlink == 0 {
		t.Error("source holds a real file after rollback — swap not rolled back")
	}
	extNow, err := buildManifest(dst)
	if err != nil {
		t.Fatalf("manifest external after rollback: %v", err)
	}
	if diffs := compareManifests(extBefore, extNow); len(diffs) > 0 {
		t.Errorf("external copy modified by the failed restore: %v", diffs)
	}
	regAfter, err := os.ReadFile(regPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(regBefore) != string(regAfter) {
		t.Error("registry changed despite the failed untrack")
	}
	requireNotExist(t, fx.root+RestoreTmpSuffix, "restore marker")
}

// TestRestoreKeepCopyWarnsAboutUnmanagedCopy pins the --keep honesty
// warning: with KeepCopy and Untrack, the retained external copy is no
// longer managed by any registry entry, and the restore says so instead
// of letting the copy look like tracked data. Without Untrack the entry
// still manages the copy, so no warning is emitted.
func TestRestoreKeepCopyWarnsAboutUnmanagedCopy(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	regPath := filepath.Join(home, "registry.json")
	swapCommit(t, regPath)

	fx := makeFidelityFixture(t, filepath.Join(home, "src", "item"))
	dst := filepath.Join(home, "Volumes", "TestDisk", "item")
	entry, err := Move(MoveOptions{Source: fx.root, Destination: dst})
	if err != nil {
		t.Fatalf("Move: %v", err)
	}
	seedRegistry(t, regPath, entry)

	stderr := captureStderr(t, func() {
		if err := Restore(RestoreOptions{Entry: entry, KeepCopy: true, Untrack: true}); err != nil {
			t.Fatalf("Restore: %v", err)
		}
	})
	if !strings.Contains(stderr, "no longer managed") {
		t.Fatalf("stderr %q does not warn that the retained copy is unmanaged", stderr)
	}
	// The copy is retained and the entry is gone (from the seeded registry).
	if _, err := os.Stat(dst); err != nil {
		t.Fatalf("external copy not retained: %v", err)
	}
	reg, err := registry.MutatePath(regPath, func(*registry.Registry) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	if reg.FindByID(entry.ID) != nil {
		t.Error("entry still registered after untracking keep-copy restore")
	}

	// Without Untrack the entry still manages the copy: no warning.
	fx2 := makeFidelityFixture(t, filepath.Join(home, "src", "item2"))
	dst2 := filepath.Join(home, "Volumes", "TestDisk", "item2")
	entry2, err := Move(MoveOptions{Source: fx2.root, Destination: dst2})
	if err != nil {
		t.Fatalf("Move 2: %v", err)
	}
	stderr2 := captureStderr(t, func() {
		if err := Restore(RestoreOptions{Entry: entry2, KeepCopy: true}); err != nil {
			t.Fatalf("Restore 2: %v", err)
		}
	})
	if strings.Contains(stderr2, "no longer managed") {
		t.Fatalf("warning emitted although the entry still manages the copy: %q", stderr2)
	}
}

// TestUntrackRemovesStoredManifest pins that a successful untrack (restore
// with Untrack, or undo) removes the entry's stored manifest — previously
// the manifest outlived its entry forever, accumulating orphaned baselines
// keyed by dead entry IDs in the state dir.
func TestUntrackRemovesStoredManifest(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	regPath := filepath.Join(home, "registry.json")
	swapCommit(t, regPath)

	// Restore with Untrack.
	fx := makeFidelityFixture(t, filepath.Join(home, "src", "item"))
	dst := filepath.Join(home, "Volumes", "TestDisk", "item")
	entry, err := Move(MoveOptions{Source: fx.root, Destination: dst})
	if err != nil {
		t.Fatalf("Move: %v", err)
	}
	seedRegistry(t, regPath, entry)
	if _, err := os.Lstat(ManifestPath(entry.ID)); err != nil {
		t.Fatalf("manifest missing before restore: %v", err)
	}
	if err := Restore(RestoreOptions{Entry: entry, Untrack: true}); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if _, err := os.Lstat(ManifestPath(entry.ID)); !errors.Is(err, os.ErrNotExist) {
		t.Error("stored manifest left behind after untracking restore")
	}

	// Undo.
	fx2 := makeFidelityFixture(t, filepath.Join(home, "src", "item2"))
	dst2 := filepath.Join(home, "Volumes", "TestDisk", "item2")
	entry2, err := Move(MoveOptions{Source: fx2.root, Destination: dst2})
	if err != nil {
		t.Fatalf("Move 2: %v", err)
	}
	seedRegistry(t, regPath, entry2)
	if err := Undo(UndoOptions{Entry: entry2}); err != nil {
		t.Fatalf("Undo: %v", err)
	}
	if _, err := os.Lstat(ManifestPath(entry2.ID)); !errors.Is(err, os.ErrNotExist) {
		t.Error("stored manifest left behind after undo")
	}
}
