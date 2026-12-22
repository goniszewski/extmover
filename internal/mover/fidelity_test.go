package mover

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// stubCopy replaces the copy seam with one that performs the real copy and
// then applies mutate to the destination, simulating a copy tool that
// silently corrupts, drops, or adds data before verification runs.
func stubCopy(t *testing.T, mutate func(t *testing.T, dst string)) {
	t.Helper()
	orig := copyPath
	copyPath = func(ctx context.Context, src, dst string, isDir bool, progressFn func(string)) error {
		if err := orig(ctx, src, dst, isDir, progressFn); err != nil {
			return err
		}
		mutate(t, dst)
		return nil
	}
	t.Cleanup(func() { copyPath = orig })
}

// assertFixtureIntact verifies the fixture at root still matches a manifest
// taken before the operation, and that it is a real tree — not a symlink.
func assertFixtureIntact(t *testing.T, fx fidelityFixture, before map[string]manifestEntry) {
	t.Helper()
	now, err := buildManifest(fx.root)
	if err != nil {
		t.Fatalf("manifest of original after failure: %v", err)
	}
	if diffs := compareManifests(before, now); len(diffs) > 0 {
		t.Fatalf("original was modified by a failed operation: %v", diffs)
	}
	if fi := mustLstat(t, fx.root); fi.Mode()&os.ModeSymlink != 0 {
		t.Fatal("original was replaced by a symlink")
	}
}

// copyMutations are the negative controls from the disposable copy-fidelity
// matrix, expressed as corruptions a copy tool could silently commit.
func copyMutations() map[string]func(t *testing.T, dst string) {
	return map[string]func(t *testing.T, dst string){
		"same-size byte corruption": func(t *testing.T, dst string) {
			p := filepath.Join(dst, "doc.txt")
			data, err := os.ReadFile(p)
			if err != nil {
				t.Fatalf("read: %v", err)
			}
			data[0] ^= 0xFF
			if err := os.WriteFile(p, data, 0o644); err != nil {
				t.Fatalf("write: %v", err)
			}
		},
		"missing file": func(t *testing.T, dst string) {
			if err := os.Remove(filepath.Join(dst, "sub", "nested.txt")); err != nil {
				t.Fatalf("remove: %v", err)
			}
		},
		"extra file": func(t *testing.T, dst string) {
			writeFile(t, filepath.Join(dst, "extra.txt"), "sneaked in\n")
		},
		"zero-length file omitted": func(t *testing.T, dst string) {
			if err := os.Remove(filepath.Join(dst, "empty.bin")); err != nil {
				t.Fatalf("remove: %v", err)
			}
		},
		"executable bit lost": func(t *testing.T, dst string) {
			if err := os.Chmod(filepath.Join(dst, "run.sh"), 0o644); err != nil {
				t.Fatalf("chmod: %v", err)
			}
		},
		"symlink target changed": func(t *testing.T, dst string) {
			link := filepath.Join(dst, "sub", "rel-link")
			if err := os.Remove(link); err != nil {
				t.Fatalf("remove link: %v", err)
			}
			mustSymlink(t, "../empty.bin", link)
		},
	}
}

// TestMoveRejectsInfidelityBeforeSourceDeletion proves that a Move whose
// copy fails manifest verification refuses the destructive phase: the
// original stays byte-for-byte intact, no backup remains, and only the
// operation-owned destination is cleaned up.
func TestMoveRejectsInfidelityBeforeSourceDeletion(t *testing.T) {
	mutations := copyMutations()
	if xattrsSupportedInTests {
		mutations["xattr dropped"] = func(t *testing.T, dst string) {
			removeTestXattr(t, filepath.Join(dst, "attr.txt"), "com.example.shift")
		}
	}

	for name, mutate := range mutations {
		t.Run(name, func(t *testing.T) {
			home := t.TempDir()
			t.Setenv("HOME", home)
			fx := makeFidelityFixture(t, filepath.Join(home, "src", "item"))
			before, err := buildManifest(fx.root)
			if err != nil {
				t.Fatalf("manifest source: %v", err)
			}

			stubCopy(t, mutate)

			dst := filepath.Join(home, "Volumes", "TestDisk", "item")
			entry, err := Move(MoveOptions{Source: fx.root, Destination: dst})
			if err == nil {
				t.Fatal("Move succeeded despite a corrupt copy")
			}
			if entry != nil {
				t.Fatalf("Move returned an entry on failure: %+v", entry)
			}
			var fe *FidelityError
			if !errors.As(err, &fe) {
				t.Fatalf("error is %T (%v), want *FidelityError", err, err)
			}
			if fe.Phase != "move" || fe.CopyRoot != dst {
				t.Fatalf("FidelityError context = %q/%q, want move/%s", fe.Phase, fe.CopyRoot, dst)
			}
			if len(fe.Details) == 0 {
				t.Fatal("FidelityError carries no path-level details")
			}

			assertFixtureIntact(t, fx, before)
			requireNotExist(t, fx.root+".pre-symlink-backup", "source backup")
			requireNotExist(t, dst, "operation-owned destination copy")
		})
	}
}

// TestMoveRestorePreservesFidelity is the golden path: a rich fixture
// (nested dirs, Unicode/space names, executable, symlink, zero-length
// file, xattrs) survives Move -> Restore without fidelity loss.
func TestMoveRestorePreservesFidelity(t *testing.T) {
	t.Run("keep external removed after restore", func(t *testing.T) {
		home := t.TempDir()
		t.Setenv("HOME", home)
		fx := makeFidelityFixture(t, filepath.Join(home, "src", "item"))
		before, err := buildManifest(fx.root)
		if err != nil {
			t.Fatalf("manifest source: %v", err)
		}

		dst := filepath.Join(home, "Volumes", "TestDisk", "extmover", "item")
		entry, err := Move(MoveOptions{
			Source:      fx.root,
			Destination: dst,
			DiskUUID:    "test-uuid",
			DiskName:    "TestDisk",
		})
		if err != nil {
			t.Fatalf("Move: %v", err)
		}
		if entry.ExternalPath != dst || entry.DiskUUID != "test-uuid" {
			t.Fatalf("entry = %+v", entry)
		}
		if entry.SizeBytes <= 0 {
			t.Fatalf("entry.SizeBytes = %d, want > 0", entry.SizeBytes)
		}
		if got := linkTarget(t, fx.root); got != dst {
			t.Fatalf("source link target %q, want %q", got, dst)
		}

		external, err := buildManifest(dst)
		if err != nil {
			t.Fatalf("manifest external: %v", err)
		}
		if diffs := compareManifests(before, external); len(diffs) > 0 {
			t.Fatalf("Move lost fidelity: %v", diffs)
		}

		if err := Restore(RestoreOptions{Entry: entry}); err != nil {
			t.Fatalf("Restore: %v", err)
		}

		restored, err := buildManifest(fx.root)
		if err != nil {
			t.Fatalf("manifest restored: %v", err)
		}
		if diffs := compareManifests(external, restored); len(diffs) > 0 {
			t.Fatalf("Restore lost fidelity: %v", diffs)
		}
		if fi := mustLstat(t, fx.root); !fi.IsDir() {
			t.Fatalf("restored source is %v, want a real directory", fi.Mode())
		}
		if fi := mustLstat(t, fx.execFile); fi.Mode()&0o111 == 0 {
			t.Fatal("executable bit lost across Move -> Restore")
		}
		requireNotExist(t, fx.root+".restore-tmp", "restore temp copy")
		requireNotExist(t, dst, "external copy (KeepCopy=false)")
	})

	t.Run("keep copy retains external", func(t *testing.T) {
		home := t.TempDir()
		t.Setenv("HOME", home)
		fx := makeFidelityFixture(t, filepath.Join(home, "src", "item"))

		dst := filepath.Join(home, "Volumes", "TestDisk", "extmover", "item")
		entry, err := Move(MoveOptions{Source: fx.root, Destination: dst})
		if err != nil {
			t.Fatalf("Move: %v", err)
		}
		if err := Restore(RestoreOptions{Entry: entry, KeepCopy: true}); err != nil {
			t.Fatalf("Restore: %v", err)
		}
		if _, err := os.Lstat(dst); err != nil {
			t.Fatalf("external copy removed despite KeepCopy: %v", err)
		}
	})
}

// TestRestoreRejectsInfidelityBeforeSymlinkSwap proves a Restore whose copy
// fails verification keeps the symlink and the external original untouched,
// and removes only its own temp copy.
func TestRestoreRejectsInfidelityBeforeSymlinkSwap(t *testing.T) {
	mutations := copyMutations()
	if xattrsSupportedInTests {
		mutations["xattr dropped"] = func(t *testing.T, dst string) {
			removeTestXattr(t, filepath.Join(dst, "attr.txt"), "com.example.shift")
		}
	}

	for name, mutate := range mutations {
		t.Run(name, func(t *testing.T) {
			home := t.TempDir()
			t.Setenv("HOME", home)
			fx := makeFidelityFixture(t, filepath.Join(home, "src", "item"))
			dst := filepath.Join(home, "Volumes", "TestDisk", "item")
			entry, err := Move(MoveOptions{Source: fx.root, Destination: dst})
			if err != nil {
				t.Fatalf("Move: %v", err)
			}
			externalBefore, err := buildManifest(dst)
			if err != nil {
				t.Fatalf("manifest external: %v", err)
			}

			stubCopy(t, mutate)

			err = Restore(RestoreOptions{Entry: entry})
			if err == nil {
				t.Fatal("Restore succeeded despite a corrupt copy")
			}
			var fe *FidelityError
			if !errors.As(err, &fe) {
				t.Fatalf("error is %T (%v), want *FidelityError", err, err)
			}
			if fe.Phase != "restore" {
				t.Fatalf("FidelityError phase = %q, want restore", fe.Phase)
			}

			if got := linkTarget(t, fx.root); got != dst {
				t.Fatalf("source symlink rewritten after failure: %q", got)
			}
			externalNow, err := buildManifest(dst)
			if err != nil {
				t.Fatalf("manifest external after failure: %v", err)
			}
			if diffs := compareManifests(externalBefore, externalNow); len(diffs) > 0 {
				t.Fatalf("external original was modified by a failed restore: %v", diffs)
			}
			requireNotExist(t, fx.root+".restore-tmp", "restore temp copy")
		})
	}
}

// TestMoveSingleFileFidelity covers the ditto (non-directory) path with the
// same matrix dimensions a single file can carry.
func TestMoveSingleFileFidelity(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	src := filepath.Join(home, "src", "plain file ünïcode.txt")
	writeFile(t, src, "single file payload\n")
	if xattrsSupportedInTests {
		setTestXattr(t, src, "com.example.shift", "single-file-xattr")
	}
	before, err := buildManifest(src)
	if err != nil {
		t.Fatalf("manifest source: %v", err)
	}

	dst := filepath.Join(home, "Volumes", "TestDisk", "plain file ünïcode.txt")
	entry, err := Move(MoveOptions{Source: src, Destination: dst})
	if err != nil {
		t.Fatalf("Move: %v", err)
	}
	external, err := buildManifest(dst)
	if err != nil {
		t.Fatalf("manifest external: %v", err)
	}
	if diffs := compareManifests(before, external); len(diffs) > 0 {
		t.Fatalf("Move lost fidelity for single file: %v", diffs)
	}
	if err := Restore(RestoreOptions{Entry: entry}); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	restored, err := buildManifest(src)
	if err != nil {
		t.Fatalf("manifest restored: %v", err)
	}
	if diffs := compareManifests(external, restored); len(diffs) > 0 {
		t.Fatalf("Restore lost fidelity for single file: %v", diffs)
	}
}

// TestMoveFailureDoesNotLeakPayload keeps the no-content-dump guarantee on
// the user-facing error path.
func TestMoveFailureDoesNotLeakPayload(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	fx := makeFidelityFixture(t, filepath.Join(home, "src", "item"))
	stubCopy(t, func(t *testing.T, dst string) {
		writeFile(t, filepath.Join(dst, "extra.txt"), "x\n")
	})
	_, err := Move(MoveOptions{Source: fx.root, Destination: filepath.Join(home, "Volumes", "D", "item")})
	if err == nil {
		t.Fatal("Move succeeded despite extra file")
	}
	if strings.Contains(err.Error(), fx.payload) {
		t.Fatalf("error message leaked file content: %v", err)
	}
}
