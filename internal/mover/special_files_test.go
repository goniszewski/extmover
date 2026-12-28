package mover

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

// plantFIFO creates a named pipe at path, standing in for the
// device/FIFO/socket nodes syncMoveTree cannot durably sync.
func plantFIFO(t *testing.T, path string) {
	t.Helper()
	if err := syscall.Mkfifo(path, 0o600); err != nil {
		t.Skipf("cannot create FIFO here: %v", err)
	}
}

// detectCopyStub replaces copyPath with a delegate that records whether
// any copy was attempted.
func detectCopyStub(t *testing.T) (called *bool) {
	t.Helper()
	called = new(bool)
	real := copyPath
	copyPath = func(ctx context.Context, from, to string, isDir bool, progressFn func(string)) error {
		*called = true
		return real(ctx, from, to, isDir, progressFn)
	}
	t.Cleanup(func() { copyPath = real })
	return called
}

// TestPlanMoveRefusesSpecialFiles pins fresh-review finding F18 on the
// plan side: special files used to be a non-blocking warning while the
// move failed unconditionally at the post-copy durability sync — after
// the full copy had run. The plan now refuses up front.
func TestPlanMoveRefusesSpecialFiles(t *testing.T) {
	root := t.TempDir()
	src := filepath.Join(root, "src")
	if err := os.MkdirAll(src, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "file.txt"), []byte("data"), 0o600); err != nil {
		t.Fatal(err)
	}
	plantFIFO(t, filepath.Join(src, "pipe"))

	plan := PlanMove(PlanOptions{Source: src, Destination: filepath.Join(root, "dst")})
	if plan.Admissible {
		t.Fatal("plan admissible with a FIFO in the source; the move would fail only after the full copy")
	}
	failed := map[string]string{}
	for _, c := range plan.Checks {
		if !c.OK {
			failed[c.Name] = c.Detail
		}
	}
	detail, ok := failed["source_no_special_files"]
	if !ok {
		t.Fatalf("failed checks = %v, want source_no_special_files", failed)
	}
	if !strings.Contains(detail, "special") {
		t.Errorf("detail = %q, want it to name the special entries", detail)
	}
}

// TestMoveRefusesSpecialFilesBeforeCopy pins the engine side: a move whose
// source carries a FIFO refuses at preflight, before any copy runs.
func TestMoveRefusesSpecialFilesBeforeCopy(t *testing.T) {
	root := t.TempDir()
	t.Setenv("HOME", filepath.Join(root, "home"))
	src := filepath.Join(root, "src")
	if err := os.MkdirAll(src, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "file.txt"), []byte("data"), 0o600); err != nil {
		t.Fatal(err)
	}
	plantFIFO(t, filepath.Join(src, "pipe"))
	copied := detectCopyStub(t)

	_, err := Move(MoveOptions{Source: src, Destination: filepath.Join(root, "volume", "copy")})
	if err == nil {
		t.Fatal("Move succeeded with a FIFO in the source")
	}
	var pe *PlanError
	if !errors.As(err, &pe) {
		t.Fatalf("error = %v, want a PlanError preflight refusal", err)
	}
	if *copied {
		t.Error("copy ran despite the special-file refusal")
	}
	if fi := mustLstat(t, src); !fi.IsDir() {
		t.Error("source changed despite the refusal")
	}
	if _, err := os.Lstat(filepath.Join(src, "pipe")); err != nil {
		t.Errorf("FIFO removed despite the refusal: %v", err)
	}
}

// TestRestoreRefusesSpecialFilesBeforeCopy pins the Restore side of F18:
// a legacy or imported entry whose external tree gained a FIFO refuses
// before the copy starts, with a message naming the node — instead of
// failing at the durability sync after the full copy.
func TestRestoreRefusesSpecialFilesBeforeCopy(t *testing.T) {
	entry, src, dst, _ := warningFixture(t)
	plantFIFO(t, filepath.Join(dst, "pipe"))
	copied := detectCopyStub(t)

	err := Restore(RestoreOptions{Entry: entry, Untrack: true})
	if err == nil {
		t.Fatal("Restore succeeded with a FIFO in the external tree")
	}
	if !strings.Contains(err.Error(), "special file") || !strings.Contains(err.Error(), "pipe") {
		t.Errorf("error = %v, want it to name the special file", err)
	}
	if *copied {
		t.Error("copy ran despite the special-file refusal")
	}
	// Clean refusal: symlink and external copy untouched, marker cleaned.
	if fi := mustLstat(t, src); fi.Mode()&os.ModeSymlink == 0 {
		t.Error("source changed despite the refusal")
	}
	if _, err := os.Lstat(filepath.Join(dst, "pipe")); err != nil {
		t.Errorf("external tree touched despite the refusal: %v", err)
	}
	if _, err := os.Lstat(src + RestoreTmpSuffix); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("restore marker left behind: %v", err)
	}
}

// TestUndoRefusesSpecialFilesBeforeCopy pins the Undo side of F18.
func TestUndoRefusesSpecialFilesBeforeCopy(t *testing.T) {
	entry, src, dst, _ := warningFixture(t)
	plantFIFO(t, filepath.Join(dst, "pipe"))
	copied := detectCopyStub(t)

	err := Undo(UndoOptions{Entry: entry})
	if err == nil {
		t.Fatal("Undo succeeded with a FIFO in the external tree")
	}
	if !strings.Contains(err.Error(), "special file") || !strings.Contains(err.Error(), "pipe") {
		t.Errorf("error = %v, want it to name the special file", err)
	}
	if *copied {
		t.Error("copy ran despite the special-file refusal")
	}
	if fi := mustLstat(t, src); fi.Mode()&os.ModeSymlink == 0 {
		t.Error("source changed despite the refusal")
	}
	if _, err := os.Lstat(filepath.Join(dst, "pipe")); err != nil {
		t.Errorf("external tree touched despite the refusal: %v", err)
	}
	if _, err := os.Lstat(src + UndoTmpSuffix); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("undo marker left behind: %v", err)
	}
}
