package mover

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Regression tests for the restore symlink-target concern: Restore used to
// check only that the source is *some* symlink, never that it still points
// at the recorded external copy. On a retargeted link it destroyed the
// foreign link, installed data copied from the recorded external path, and
// recursively deleted that external copy. Every sibling operation (PlanUndo,
// commitUndo, reclaimMovedOriginal) refuses in exactly this state.

// retargetLink re-points the source symlink at a foreign target, the state
// the status model classifies as a symlink conflict.
func retargetLink(t *testing.T, src, foreign string) {
	t.Helper()
	if err := os.Remove(src); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(foreign, src); err != nil {
		t.Fatal(err)
	}
}

func assertTreeUnchanged(t *testing.T, root string, before map[string]string) {
	t.Helper()
	after := snapshotTreeHashes(t, root)
	if len(after) != len(before) {
		t.Fatalf("tree at %s changed size: before %d nodes, after %d", root, len(before), len(after))
	}
	for k, v := range before {
		if after[k] != v {
			t.Errorf("tree at %s changed at %s: %q -> %q", root, k, v, after[k])
		}
	}
}

func snapshotTreeHashes(t *testing.T, root string) map[string]string {
	t.Helper()
	snap := map[string]string{}
	err := filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		if d.Type()&os.ModeSymlink != 0 {
			target, err := os.Readlink(path)
			if err != nil {
				return err
			}
			snap[rel] = "link:" + target
			return nil
		}
		if d.IsDir() {
			snap[rel] = "dir"
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		snap[rel] = "file:" + string(data)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return snap
}

func TestRestoreRefusesRetargetedSymlink(t *testing.T) {
	src, dst := cancellationFixture(t)
	entry, err := Move(MoveOptions{Source: src, Destination: dst})
	if err != nil {
		t.Fatalf("setup move: %v", err)
	}

	foreign := filepath.Join(t.TempDir(), "foreign")
	if err := os.MkdirAll(foreign, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(foreign, "foreign.txt"), []byte("foreign"), 0o600); err != nil {
		t.Fatal(err)
	}
	retargetLink(t, src, foreign)

	extBefore := snapshotTreeHashes(t, dst)
	foregroundBefore := snapshotTreeHashes(t, foreign)

	err = Restore(RestoreOptions{Entry: entry})
	if err == nil {
		t.Fatal("Restore succeeded on a retargeted symlink")
	}
	if !errors.Is(err, ErrLinkRetargeted) {
		t.Fatalf("error = %v, want it to match ErrLinkRetargeted", err)
	}

	// The foreign link is untouched, the external copy is byte-identical,
	// and no staging sibling was left behind.
	if target, rerr := os.Readlink(src); rerr != nil || target != foreign {
		t.Errorf("foreign link changed: target=%q err=%v", target, rerr)
	}
	assertTreeUnchanged(t, dst, extBefore)
	assertTreeUnchanged(t, foreign, foregroundBefore)
	if _, lerr := os.Lstat(src + RestoreTmpSuffix); !errors.Is(lerr, os.ErrNotExist) {
		t.Errorf("staging path %q left behind", src+RestoreTmpSuffix)
	}
}

func TestRestoreRefusesRetargetDuringCopy(t *testing.T) {
	src, dst := cancellationFixture(t)
	entry, err := Move(MoveOptions{Source: src, Destination: dst})
	if err != nil {
		t.Fatalf("setup move: %v", err)
	}

	// The copy runs for minutes in production; simulate a retarget landing
	// while it runs by re-pointing the link inside the copy seam.
	foreign := filepath.Join(t.TempDir(), "foreign")
	if err := os.MkdirAll(foreign, 0o755); err != nil {
		t.Fatal(err)
	}
	prev := copyPath
	copyPath = func(ctx context.Context, from, to string, isDir bool, fn func(string)) error {
		if err := prev(ctx, from, to, isDir, fn); err != nil {
			return err
		}
		retargetLink(t, src, foreign)
		return nil
	}
	t.Cleanup(func() { copyPath = prev })

	extBefore := snapshotTreeHashes(t, dst)

	err = Restore(RestoreOptions{Entry: entry})
	if err == nil {
		t.Fatal("Restore succeeded despite a retarget during the copy")
	}
	if !errors.Is(err, ErrLinkRetargeted) {
		t.Fatalf("error = %v, want it to match ErrLinkRetargeted", err)
	}
	if target, rerr := os.Readlink(src); rerr != nil || target != foreign {
		t.Errorf("foreign link changed: target=%q err=%v", target, rerr)
	}
	assertTreeUnchanged(t, dst, extBefore)
	if _, lerr := os.Lstat(src + RestoreTmpSuffix); !errors.Is(lerr, os.ErrNotExist) {
		t.Errorf("staging path %q left behind", src+RestoreTmpSuffix)
	}
}

func TestRestoreRefusesRealFileSwappedInDuringCopy(t *testing.T) {
	src, dst := cancellationFixture(t)
	entry, err := Move(MoveOptions{Source: src, Destination: dst})
	if err != nil {
		t.Fatalf("setup move: %v", err)
	}

	// Worse than a retarget: someone replaces the symlink with a real file
	// while the copy runs. The old code removed whatever sat at src
	// blindly; the re-validation must refuse and leave the file intact.
	prev := copyPath
	copyPath = func(ctx context.Context, from, to string, isDir bool, fn func(string)) error {
		if err := prev(ctx, from, to, isDir, fn); err != nil {
			return err
		}
		if err := os.Remove(src); err != nil {
			return err
		}
		return os.WriteFile(src, []byte("user data"), 0o600)
	}
	t.Cleanup(func() { copyPath = prev })

	extBefore := snapshotTreeHashes(t, dst)

	err = Restore(RestoreOptions{Entry: entry})
	if err == nil {
		t.Fatal("Restore succeeded despite a real file swapped in during the copy")
	}
	if !errors.Is(err, ErrLinkRetargeted) {
		t.Fatalf("error = %v, want it to match ErrLinkRetargeted", err)
	}
	data, rerr := os.ReadFile(src)
	if rerr != nil || string(data) != "user data" {
		t.Errorf("swapped-in file not preserved: data=%q err=%v", data, rerr)
	}
	assertTreeUnchanged(t, dst, extBefore)
	if _, lerr := os.Lstat(src + RestoreTmpSuffix); !errors.Is(lerr, os.ErrNotExist) {
		t.Errorf("staging path %q left behind", src+RestoreTmpSuffix)
	}
}

func TestRestoreRefusesOperationMarkers(t *testing.T) {
	markers := map[string]string{
		"restore staging": RestoreTmpSuffix,
		"undo staging":    undoTempSuffix,
	}
	for name, suffix := range markers {
		t.Run(name, func(t *testing.T) {
			src, dst := cancellationFixture(t)
			entry, err := Move(MoveOptions{Source: src, Destination: dst})
			if err != nil {
				t.Fatalf("setup move: %v", err)
			}

			marker := src + suffix
			if err := os.MkdirAll(marker, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(marker, "partial"), []byte("x"), 0o600); err != nil {
				t.Fatal(err)
			}

			extBefore := snapshotTreeHashes(t, dst)
			linkBefore, rerr := os.Readlink(src)
			if rerr != nil {
				t.Fatal(rerr)
			}

			err = Restore(RestoreOptions{Entry: entry})
			if err == nil {
				t.Fatalf("Restore succeeded with %s present", marker)
			}
			if !strings.Contains(err.Error(), "operation marker") {
				t.Fatalf("error = %v, want it to name the operation marker", err)
			}
			// The marker, the link, and the external copy are untouched:
			// a crashed operation's residue is never cleaned up silently.
			if _, lerr := os.Lstat(filepath.Join(marker, "partial")); lerr != nil {
				t.Errorf("marker residue removed: %v", lerr)
			}
			if target, rerr := os.Readlink(src); rerr != nil || target != linkBefore {
				t.Errorf("link changed: target=%q err=%v", target, rerr)
			}
			assertTreeUnchanged(t, dst, extBefore)
		})
	}
}

// Control: a healthy recorded link still restores end to end, so the new
// gates refuse only the conflict states, not the normal path.
func TestRestoreHealthyLinkStillSucceeds(t *testing.T) {
	src, dst := cancellationFixture(t)
	entry, err := Move(MoveOptions{Source: src, Destination: dst})
	if err != nil {
		t.Fatalf("setup move: %v", err)
	}
	if err := Restore(RestoreOptions{Entry: entry}); err != nil {
		t.Fatalf("Restore on a healthy link: %v", err)
	}
	fi, err := os.Lstat(src)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode()&os.ModeSymlink != 0 || !fi.IsDir() {
		t.Errorf("source was not restored to a real directory: %v", fi.Mode())
	}
	if _, err := os.Lstat(dst); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("external copy not removed after restore: %v", err)
	}
}
