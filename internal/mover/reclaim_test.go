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

func reclaimFixture(t *testing.T) (src, dst string) {
	t.Helper()
	root := t.TempDir()
	t.Setenv("HOME", filepath.Join(root, "home"))
	src, dst = filepath.Join(root, "src"), filepath.Join(root, "volume", "copy")
	if err := os.WriteFile(src, []byte("verified original"), 0o600); err != nil {
		t.Fatal(err)
	}
	prev := copyPath
	copyPath = func(_ context.Context, src, dst string, _ bool, _ func(string)) error {
		data, err := os.ReadFile(src)
		if err != nil {
			return err
		}
		return os.WriteFile(dst, data, 0o600)
	}
	t.Cleanup(func() { copyPath = prev })
	return src, dst
}

func assertOriginalRetained(t *testing.T, src string) {
	t.Helper()
	p := filepath.Join(src+MoveBackupSuffix, "original")
	data, err := os.ReadFile(p)
	if err != nil || string(data) != "verified original" {
		t.Fatalf("recovery copy at %q: %q, %v", p, data, err)
	}
}

func TestReclaimOnlyAfterDurableRegistryCommit(t *testing.T) {
	src, dst := reclaimFixture(t)
	old := moveRegister
	t.Cleanup(func() { moveRegister = old })
	moveRegister = func(fn func(*registry.Registry) error, after func()) (*registry.Registry, error) {
		assertOriginalRetained(t, src)
		return registry.MutateAfterSave(fn, func() {
			assertOriginalRetained(t, src)
			reg, err := registry.Load()
			if err != nil || reg.FindBySource(src) == nil {
				t.Fatalf("registry not readable before cleanup: %v", err)
			}
			after()
		})
	}
	e, err := Move(MoveOptions{Source: src, Destination: dst})
	if err != nil || e == nil || e.ReclaimWarning != "" {
		t.Fatalf("verified move did not reclaim: %+v %v", e, err)
	}
	requireNotExist(t, src+MoveBackupSuffix, "completed recovery marker")
	if m, w := InspectPendingMoves(nil); len(m) != 0 || len(w) != 0 {
		t.Fatalf("completed move left pending records: %+v %v", m, w)
	}
	if target := linkTarget(t, src); target != dst {
		t.Fatalf("wrong source link: %q", target)
	}
	verified, err := VerifyEntry(e)
	if err != nil || !verified.OK {
		t.Fatalf("recorded manifest unreadable or mismatched: %+v %v", verified, err)
	}
}

func TestRegistryFailureKeepsBothCopies(t *testing.T) {
	src, dst := reclaimFixture(t)
	old := moveRegister
	t.Cleanup(func() { moveRegister = old })
	moveRegister = func(_ func(*registry.Registry) error, _ func()) (*registry.Registry, error) {
		assertOriginalRetained(t, src)
		return nil, errors.New("injected registry sync failure")
	}
	e, err := Move(MoveOptions{Source: src, Destination: dst})
	if e != nil || err == nil || !strings.Contains(err.Error(), "injected registry sync failure") {
		t.Fatalf("expected registry error: %+v %v", e, err)
	}
	assertOriginalRetained(t, src)
	if b, err := os.ReadFile(dst); err != nil || string(b) != "verified original" {
		t.Fatalf("destination unexpectedly changed: %q %v", b, err)
	}
}

func TestMoveRetainsOriginalOnLateDestinationDrift(t *testing.T) {
	src, dst := reclaimFixture(t)
	old := moveRegister
	t.Cleanup(func() { moveRegister = old })
	moveRegister = func(fn func(*registry.Registry) error, after func()) (*registry.Registry, error) {
		return registry.MutateAfterSave(fn, func() {
			if err := os.WriteFile(dst, []byte("changed"), 0o600); err != nil {
				t.Fatal(err)
			}
			after()
		})
	}
	e, err := Move(MoveOptions{Source: src, Destination: dst})
	if err != nil || e == nil || !strings.Contains(e.ReclaimWarning, "cleanup incomplete") {
		t.Fatalf("expected committed move with cleanup warning: %+v %v", e, err)
	}
	assertOriginalRetained(t, src)
	if err := Restore(RestoreOptions{Entry: e}); err == nil || !strings.Contains(err.Error(), "pending move recovery") {
		t.Fatalf("restore ignored pending original: %v", err)
	}
	if err := Repair(e, ""); err == nil || !strings.Contains(err.Error(), "operation marker at") {
		t.Fatalf("repair ignored pending original: %v", err)
	}
}

func TestMoveDoesNotOverwriteExistingBackupOrLateDestination(t *testing.T) {
	t.Run("existing recovery location", func(t *testing.T) {
		src, dst := reclaimFixture(t)
		collision := src + MoveBackupSuffix
		if err := os.WriteFile(collision, []byte("unrelated"), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := Move(MoveOptions{Source: src, Destination: dst}); err == nil {
			t.Fatal("move accepted an occupied recovery path")
		}
		if b, err := os.ReadFile(collision); err != nil || string(b) != "unrelated" {
			t.Fatalf("recovery collision was modified: %q %v", b, err)
		}
	})
	t.Run("destination appeared during copy", func(t *testing.T) {
		src, dst := reclaimFixture(t)
		baseCopy := copyPath
		copyPath = func(ctx context.Context, src, staged string, dir bool, fn func(string)) error {
			if err := baseCopy(ctx, src, staged, dir, fn); err != nil {
				return err
			}
			return os.WriteFile(dst, []byte("unrelated"), 0o600)
		}
		if _, err := Move(MoveOptions{Source: src, Destination: dst}); err == nil {
			t.Fatal("move accepted an occupied destination")
		}
		if b, err := os.ReadFile(dst); err != nil || string(b) != "unrelated" {
			t.Fatalf("external collision was modified: %q %v", b, err)
		}
		if info, err := os.Lstat(src); err != nil || !info.Mode().IsRegular() {
			t.Fatalf("source was swapped: %v", err)
		}
	})
}

// TestMoveLinkFailureRetiresRecordAndManifest pins the installMoveLink
// failure path: when link creation fails after publish+park and the
// rollback restores the original, the pending record and persisted
// manifest must be retired/removed — previously the record survived
// pointing into the deleted marker and wedged repair for that source
// forever with no resolution verb (empirically reproduced by review).
func TestMoveLinkFailureRetiresRecordAndManifest(t *testing.T) {
	src, dst := reclaimFixture(t)
	orig := installMoveLink
	installMoveLink = func(string, string) error { return errors.New("symlink: file name too long") }
	t.Cleanup(func() { installMoveLink = orig })

	_, err := Move(MoveOptions{Source: src, Destination: dst})
	if err == nil {
		t.Fatal("Move succeeded despite the link-creation failure")
	}
	if !strings.Contains(err.Error(), "original restored") {
		t.Fatalf("error %q does not report the restored original", err)
	}
	// The original is back at the source; the verified copy is retained
	// at dst and reported in the error.
	assertOriginalRestored := func() {
		fi, lerr := os.Lstat(src)
		if lerr != nil {
			t.Fatalf("source missing after rollback: %v", lerr)
		}
		if fi.Mode()&os.ModeSymlink != 0 {
			t.Error("source is a symlink after the rolled-back move")
		}
	}
	assertOriginalRestored()
	if _, serr := os.Stat(dst); serr != nil {
		t.Errorf("verified copy not retained at dst: %v", serr)
	}
	// No pending record, no orphaned manifest, no marker.
	if entries, rerr := os.ReadDir(pendingMovesDir()); rerr == nil && len(entries) > 0 {
		t.Errorf("pending-move record left behind: %v", entries)
	}
	if entries, rerr := os.ReadDir(ManifestsDir()); rerr == nil && len(entries) > 0 {
		t.Errorf("orphaned manifest left behind: %v", entries)
	}
	if _, merr := os.Lstat(src + MoveBackupSuffix); !errors.Is(merr, os.ErrNotExist) {
		t.Error("move marker left behind")
	}
}

// TestRestoreParkedLinkRefusesForeignNode pins the rollback helper: it
// puts a parked link back when the source path is free, and refuses —
// leaving the foreign node untouched — when something appeared there in
// the park→promote window.
func TestRestoreParkedLinkRefusesForeignNode(t *testing.T) {
	root := t.TempDir()
	src := filepath.Join(root, "src")
	parked := filepath.Join(root, "marker", "previous-link")
	if err := os.MkdirAll(filepath.Dir(parked), 0o755); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(root, "ext")
	if err := os.Symlink(target, parked); err != nil {
		t.Fatal(err)
	}

	// Free source path: the parked link goes back.
	if err := restoreParkedLink(parked, src); err != nil {
		t.Fatalf("restoreParkedLink on free path: %v", err)
	}
	if got := linkTarget(t, src); got != target {
		t.Fatalf("link target = %q, want %q", got, target)
	}

	// Occupied source path: refuse, leave the foreign node untouched.
	if err := os.Remove(src); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, parked); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(src, []byte("foreign"), 0o600); err != nil {
		t.Fatal(err)
	}
	err := restoreParkedLink(parked, src)
	if err == nil {
		t.Fatal("restoreParkedLink overwrote a foreign node")
	}
	assertFileContent(t, src, "foreign")
	if got := linkTarget(t, parked); got != target {
		t.Errorf("parked link disturbed: %q", got)
	}
}
