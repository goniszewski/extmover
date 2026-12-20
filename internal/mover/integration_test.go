package mover

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"extmover/internal/registry"
)

// integrationFixture builds an isolated source tree and destination volume
// with HOME pinned and copyPath replaced by a fast in-process copy. This
// avoids depending on rsync/ditto being present on the test machine.
func integrationFixture(t *testing.T) (src, dst, volumeRoot string) {
	t.Helper()
	root := t.TempDir()
	t.Setenv("HOME", filepath.Join(root, "home"))
	src = filepath.Join(root, "src")
	volumeRoot = filepath.Join(root, "volume")
	dst = filepath.Join(volumeRoot, "copy")
	if err := os.MkdirAll(src, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "file.txt"), []byte("hello world"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(src, "subdir"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "subdir", "nested.txt"), []byte("nested"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(volumeRoot, 0o755); err != nil {
		t.Fatal(err)
	}

	prev := copyPath
	copyPath = func(_ context.Context, src, dst string, isDir bool, _ func(string)) error {
		if isDir {
			return copyDirFast(src, dst)
		}
		data, err := os.ReadFile(src)
		if err != nil {
			return err
		}
		return os.WriteFile(dst, data, 0o600)
	}
	t.Cleanup(func() { copyPath = prev })
	return src, dst, volumeRoot
}

// TestIntegration_MoveHappyPath covers backlog 001: move a directory to an
// external volume, verify the symlink is left behind and the registry entry
// is recorded with the correct size.
func TestIntegration_MoveHappyPath(t *testing.T) {
	src, dst, _ := integrationFixture(t)

	entry, err := Move(MoveOptions{
		Source:      src,
		Destination: dst,
		DiskUUID:    "test-uuid",
		DiskName:    "test-volume",
	})
	if err != nil {
		t.Fatalf("Move: %v", err)
	}
	if entry == nil {
		t.Fatal("Move returned nil entry")
	}

	// Source should now be a symlink pointing at the destination.
	info, err := os.Lstat(src)
	if err != nil {
		t.Fatalf("Lstat(src): %v", err)
	}
	if info.Mode()&os.ModeSymlink == 0 {
		t.Error("source is not a symlink after move")
	}
	target, err := os.Readlink(src)
	if err != nil {
		t.Fatalf("Readlink(src): %v", err)
	}
	if target != dst {
		t.Errorf("symlink target = %q, want %q", target, dst)
	}

	// Destination should have the copied files.
	if _, err := os.Stat(filepath.Join(dst, "file.txt")); err != nil {
		t.Errorf("destination file.txt missing: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dst, "subdir", "nested.txt")); err != nil {
		t.Errorf("destination nested.txt missing: %v", err)
	}

	// Registry should have the entry with a non-zero size.
	reg, err := registry.Load()
	if err != nil {
		t.Fatalf("registry.Load: %v", err)
	}
	found := false
	for _, e := range reg.Entries {
		if e.ID == entry.ID {
			found = true
			if e.SizeBytes <= 0 {
				t.Errorf("SizeBytes = %d, want > 0", e.SizeBytes)
			}
			if e.Source != src {
				t.Errorf("Source = %q, want %q", e.Source, src)
			}
		}
	}
	if !found {
		t.Error("entry not found in registry after move")
	}
}

// TestIntegration_RestoreNoKeep covers backlog 001: restore a moved item
// without --keep; the external copy should be removed and the symlink
// replaced by real data.
func TestIntegration_RestoreNoKeep(t *testing.T) {
	src, dst, _ := integrationFixture(t)

	entry, err := Move(MoveOptions{
		Source:      src,
		Destination: dst,
		DiskUUID:    "test-uuid",
		DiskName:    "test-volume",
	})
	if err != nil {
		t.Fatalf("Move: %v", err)
	}

	// Restore without keeping the external copy.
	err = Restore(RestoreOptions{Entry: entry, KeepCopy: false})
	if err != nil {
		t.Fatalf("Restore: %v", err)
	}

	// Source should be a real file/directory again, not a symlink.
	info, err := os.Lstat(src)
	if err != nil {
		t.Fatalf("Lstat(src): %v", err)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		t.Error("source is still a symlink after restore")
	}
	if !info.IsDir() {
		t.Error("source is not a directory after restore")
	}

	// External copy should be gone (no --keep).
	if _, err := os.Lstat(dst); !os.IsNotExist(err) {
		t.Errorf("external copy still exists after restore without --keep: %v", err)
	}

	// Note: registry entry removal is handled by the CLI layer
	// (runRestore in cmd/extmover), not by mover.Restore itself.
}

// TestIntegration_RestoreKeep covers backlog 001: restore with --keep
// retains the external copy after restoring.
func TestIntegration_RestoreKeep(t *testing.T) {
	src, dst, _ := integrationFixture(t)

	entry, err := Move(MoveOptions{
		Source:      src,
		Destination: dst,
		DiskUUID:    "test-uuid",
		DiskName:    "test-volume",
	})
	if err != nil {
		t.Fatalf("Move: %v", err)
	}

	// Restore with --keep.
	err = Restore(RestoreOptions{Entry: entry, KeepCopy: true})
	if err != nil {
		t.Fatalf("Restore: %v", err)
	}

	// Source should be real data again.
	info, err := os.Lstat(src)
	if err != nil {
		t.Fatalf("Lstat(src): %v", err)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		t.Error("source is still a symlink after restore")
	}

	// External copy should still exist (--keep).
	if _, err := os.Stat(filepath.Join(dst, "file.txt")); err != nil {
		t.Errorf("external copy missing after restore --keep: %v", err)
	}
}

// TestIntegration_RepairRelinks covers backlog 001: a broken symlink is
// re-linked to the new mount point after the volume is remounted elsewhere.
//
// NOTE: Repair's remount detection uses volumeRoot() which only resolves
// paths under /Volumes/. Test tempdirs live under /tmp or /var/folders,
// so this scenario cannot be exercised with t.TempDir(). The remount
// repair path is covered by restore_mountpoint_test.go which uses
// /Volumes/-based fixtures.
func TestIntegration_RepairRelinks(t *testing.T) {
	t.Skip("Repair remount detection requires /Volumes/ paths; see restore_mountpoint_test.go")
}

// TestIntegration_MoveRefusesExistingDestination covers the preflight
// guard: moving onto an existing destination must fail without touching
// either side.
func TestIntegration_MoveRefusesExistingDestination(t *testing.T) {
	src, dst, _ := integrationFixture(t)

	// Create a file at the destination path first.
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dst, []byte("existing"), 0o600); err != nil {
		t.Fatal(err)
	}

	_, err := Move(MoveOptions{
		Source:      src,
		Destination: dst,
		DiskUUID:    "test-uuid",
		DiskName:    "test-volume",
	})
	if err == nil {
		t.Error("Move should fail when destination already exists")
	}

	// Source should be untouched (not a symlink).
	info, lerr := os.Lstat(src)
	if lerr != nil {
		t.Fatalf("Lstat(src): %v", lerr)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		t.Error("source was replaced by symlink despite move failure")
	}
}
