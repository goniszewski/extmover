package mover

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"extmover/internal/registry"
)

// duplicateFixture builds an isolated HOME whose registry already holds a
// stale entry for src, plus a real directory at src and a synthetic
// destination volume — the exact state in which a duplicate source must
// refuse the move before any filesystem mutation. copyPath is replaced by
// a fast in-process copy so the pre-fix code would run the whole move and
// fail only at the in-transaction AddIfNew check.
func duplicateFixture(t *testing.T) (src, dst string) {
	t.Helper()
	root := t.TempDir()
	t.Setenv("HOME", filepath.Join(root, "home"))
	src = filepath.Join(root, "src")
	volRoot := filepath.Join(root, "volume")
	dst = filepath.Join(volRoot, "copy")
	if err := os.MkdirAll(src, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "file.txt"), []byte("hello world"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(volRoot, 0o755); err != nil {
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

	if _, err := registry.Mutate(func(r *registry.Registry) error {
		r.Add(&registry.Entry{
			ID: "STALE-ENTRY-1", Source: src,
			ExternalPath: filepath.Join(volRoot, "old-copy"),
			DiskUUID:     "test-uuid", DiskName: "test-volume",
		})
		return nil
	}); err != nil {
		t.Fatalf("seed stale entry: %v", err)
	}
	return src, dst
}

// TestMoveRefusesDuplicateSourceBeforeAnyWrite pins the early refusal: a
// stale registry entry for the source must refuse the move in the
// lapse-recheck phase, before the marker reservation, the staging copy,
// the symlink, the pending-move record, or any registry write. The
// in-transaction AddIfNew check remains as defense in depth.
func TestMoveRefusesDuplicateSourceBeforeAnyWrite(t *testing.T) {
	src, dst := duplicateFixture(t)
	registryBefore, err := os.ReadFile(registry.Path())
	if err != nil {
		t.Fatal(err)
	}

	_, err = Move(MoveOptions{Source: src, Destination: dst, DiskUUID: "test-uuid", DiskName: "test-volume"})
	if err == nil {
		t.Fatal("Move succeeded despite a stale registry entry for the source")
	}
	var pe *PlanError
	if !errors.As(err, &pe) {
		t.Fatalf("error = %v, want a PlanError preflight refusal", err)
	}
	failed := map[string]bool{}
	for _, c := range pe.Plan.Checks {
		if !c.OK {
			failed[c.Name] = true
		}
	}
	if !failed["source_not_registered"] {
		t.Fatalf("refusal checks = %+v, want a failed source_not_registered check", pe.Plan.Checks)
	}

	// The refusal must happen before any filesystem mutation.
	if _, err := os.Lstat(src + MoveBackupSuffix); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("recovery marker created despite refusal: %v", err)
	}
	if fi, err := os.Lstat(src); err != nil || !fi.IsDir() {
		t.Fatalf("source changed despite refusal: %v %v", fi, err)
	}
	if b, err := os.ReadFile(filepath.Join(src, "file.txt")); err != nil || string(b) != "hello world" {
		t.Fatalf("source content changed despite refusal: %q %v", b, err)
	}
	if _, err := os.Lstat(dst); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("destination created despite refusal: %v", err)
	}
	entries, err := os.ReadDir(filepath.Dir(dst))
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".extmover-copy-") {
			t.Fatalf("staging directory left behind despite refusal: %s", e.Name())
		}
	}
	if _, err := os.Lstat(filepath.Join(registry.Dir(), "pending-moves")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("pending-move state created despite refusal: %v", err)
	}
	if _, err := os.Lstat(ManifestsDir()); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("manifest state created despite refusal: %v", err)
	}
	registryAfter, err := os.ReadFile(registry.Path())
	if err != nil {
		t.Fatal(err)
	}
	if string(registryAfter) != string(registryBefore) {
		t.Fatal("registry changed despite refusal")
	}
}
