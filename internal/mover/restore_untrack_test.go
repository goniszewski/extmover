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
