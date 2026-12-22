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

// cancellationFixture builds a source tree and a destination path on a
// synthetic volume, with HOME pinned so registry and pending-move state
// land in a temp dir.
func cancellationFixture(t *testing.T) (src, dst string) {
	t.Helper()
	root := t.TempDir()
	t.Setenv("HOME", filepath.Join(root, "home"))
	src = filepath.Join(root, "src")
	dst = filepath.Join(root, "volume", "copy")
	if err := os.MkdirAll(src, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "file.txt"), []byte("hello"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		t.Fatal(err)
	}
	// Use a fast in-process copy so tests do not depend on rsync/ditto.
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
	return src, dst
}

// copyDirFast recursively copies src into dst without external tools.
func copyDirFast(src, dst string) error {
	return filepath.WalkDir(src, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		return os.WriteFile(target, data, 0o600)
	})
}

// assertNoMoveResidue verifies that no staging directory, marker directory,
// or pending-move record was left behind by a cancelled move.
func assertNoMoveResidue(t *testing.T, src, dst string) {
	t.Helper()
	if _, err := os.Lstat(src + MoveBackupSuffix); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("marker directory left behind: %s", src+MoveBackupSuffix)
	}
	stagePattern := filepath.Join(filepath.Dir(dst), ".extmover-copy-*")
	matches, _ := filepath.Glob(stagePattern)
	if len(matches) > 0 {
		t.Errorf("staging directories left behind: %v", matches)
	}
	if _, err := os.Lstat(dst); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("destination was published despite cancellation: %s", dst)
	}
	// Source must still be a real file/dir, not a symlink.
	fi, err := os.Lstat(src)
	if err != nil {
		t.Errorf("source missing after cancellation: %v", err)
	} else if fi.Mode()&os.ModeSymlink != 0 {
		t.Errorf("source was replaced by a symlink despite cancellation")
	}
}

func TestMoveCancelBeforeCopy(t *testing.T) {
	src, dst := cancellationFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel() // cancelled before Move is called

	_, err := Move(MoveOptions{Context: ctx, Source: src, Destination: dst})
	if err == nil {
		t.Fatal("Move succeeded despite pre-cancelled context")
	}
	if !errors.Is(err, context.Canceled) {
		t.Errorf("error = %v, want context.Canceled", err)
	}
	assertNoMoveResidue(t, src, dst)
}

func TestMoveCancelDuringCopy(t *testing.T) {
	src, dst := cancellationFixture(t)
	ctx, cancel := context.WithCancel(context.Background())

	// Replace the copy seam with one that cancels the context mid-copy,
	// after writing a partial file, then returns the context error.
	prev := copyPath
	copyPath = func(ctx context.Context, src, dst string, isDir bool, fn func(string)) error {
		if isDir {
			// Write a partial copy then cancel.
			if err := os.MkdirAll(dst, 0o755); err != nil {
				return err
			}
			if err := os.WriteFile(filepath.Join(dst, "partial"), []byte("x"), 0o600); err != nil {
				return err
			}
			cancel()
			return ctx.Err()
		}
		cancel()
		return ctx.Err()
	}
	t.Cleanup(func() { copyPath = prev })

	_, err := Move(MoveOptions{Context: ctx, Source: src, Destination: dst})
	if err == nil {
		t.Fatal("Move succeeded despite mid-copy cancellation")
	}
	assertNoMoveResidue(t, src, dst)
}

func TestMoveCancelAfterCopy(t *testing.T) {
	src, dst := cancellationFixture(t)
	ctx, cancel := context.WithCancel(context.Background())

	// Let the copy succeed, then cancel before the post-copy ctx check.
	prev := copyPath
	copyPath = func(ctx context.Context, src, dst string, isDir bool, fn func(string)) error {
		var err error
		if isDir {
			err = copyDirFast(src, dst)
		} else {
			var data []byte
			data, err = os.ReadFile(src)
			if err == nil {
				err = os.WriteFile(dst, data, 0o600)
			}
		}
		if err != nil {
			return err
		}
		cancel()
		return nil
	}
	t.Cleanup(func() { copyPath = prev })

	_, err := Move(MoveOptions{Context: ctx, Source: src, Destination: dst})
	if err == nil {
		t.Fatal("Move succeeded despite post-copy cancellation")
	}
	if !errors.Is(err, context.Canceled) {
		t.Errorf("error = %v, want context.Canceled", err)
	}
	assertNoMoveResidue(t, src, dst)
}

func TestMoveNoContextDefaultsToBackground(t *testing.T) {
	src, dst := cancellationFixture(t)
	// No Context field set — must succeed as before.
	entry, err := Move(MoveOptions{Source: src, Destination: dst})
	if err != nil {
		t.Fatalf("Move without Context failed: %v", err)
	}
	if entry == nil {
		t.Fatal("Move returned nil entry")
	}
	// Verify the symlink was created.
	fi, err := os.Lstat(src)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode()&os.ModeSymlink == 0 {
		t.Error("source is not a symlink after successful move")
	}
}

func TestRestoreCancelBeforeCopy(t *testing.T) {
	src, dst := cancellationFixture(t)

	// First do a successful move to set up the entry.
	entry, err := Move(MoveOptions{Source: src, Destination: dst})
	if err != nil {
		t.Fatalf("setup move: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	err = Restore(RestoreOptions{Context: ctx, Entry: entry})
	if err == nil {
		t.Fatal("Restore succeeded despite pre-cancelled context")
	}
	if !errors.Is(err, context.Canceled) {
		t.Errorf("error = %v, want context.Canceled", err)
	}
	// The symlink must still be in place.
	fi, err := os.Lstat(src)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode()&os.ModeSymlink == 0 {
		t.Error("symlink was removed despite cancellation")
	}
	// No restore-tmp left behind.
	if _, err := os.Lstat(src + ".restore-tmp"); !errors.Is(err, os.ErrNotExist) {
		t.Error("restore-tmp left behind after cancellation")
	}
}

func TestRestoreCancelDuringCopy(t *testing.T) {
	src, dst := cancellationFixture(t)

	entry, err := Move(MoveOptions{Source: src, Destination: dst})
	if err != nil {
		t.Fatalf("setup move: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	prev := copyPath
	copyPath = func(ctx context.Context, src, dst string, isDir bool, fn func(string)) error {
		// Write partial data then cancel.
		if isDir {
			_ = os.MkdirAll(dst, 0o755)
			_ = os.WriteFile(filepath.Join(dst, "partial"), []byte("x"), 0o600)
		}
		cancel()
		return ctx.Err()
	}
	t.Cleanup(func() { copyPath = prev })

	err = Restore(RestoreOptions{Context: ctx, Entry: entry})
	if err == nil {
		t.Fatal("Restore succeeded despite mid-copy cancellation")
	}
	// Symlink must still be in place.
	fi, err := os.Lstat(src)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode()&os.ModeSymlink == 0 {
		t.Error("symlink was removed despite cancellation")
	}
	// No restore-tmp left behind.
	if _, err := os.Lstat(src + ".restore-tmp"); !errors.Is(err, os.ErrNotExist) {
		t.Error("restore-tmp left behind after cancellation")
	}
	// External copy must still exist.
	if _, err := os.Stat(dst); err != nil {
		t.Error("external copy was removed despite cancellation")
	}
}

func TestUndoCancelBeforeCopy(t *testing.T) {
	src, dst := cancellationFixture(t)

	entry, err := Move(MoveOptions{Source: src, Destination: dst})
	if err != nil {
		t.Fatalf("setup move: %v", err)
	}
	// Register the entry so Undo's preflight passes.
	if _, err := registry.Mutate(func(r *registry.Registry) error {
		r.AddIfNew(entry)
		return nil
	}); err != nil {
		t.Fatalf("register entry: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	err = Undo(UndoOptions{Context: ctx, Entry: entry})
	if err == nil {
		t.Fatal("Undo succeeded despite pre-cancelled context")
	}
	if !errors.Is(err, context.Canceled) {
		t.Errorf("error = %v, want context.Canceled", err)
	}
	// Symlink must still be in place.
	fi, err := os.Lstat(src)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode()&os.ModeSymlink == 0 {
		t.Error("symlink was removed despite cancellation")
	}
	// No undo-tmp left behind.
	if _, err := os.Lstat(src + undoTempSuffix); !errors.Is(err, os.ErrNotExist) {
		t.Error("undo-tmp left behind after cancellation")
	}
}

func TestUndoCancelDuringCopy(t *testing.T) {
	src, dst := cancellationFixture(t)

	entry, err := Move(MoveOptions{Source: src, Destination: dst})
	if err != nil {
		t.Fatalf("setup move: %v", err)
	}
	if _, err := registry.Mutate(func(r *registry.Registry) error {
		r.AddIfNew(entry)
		return nil
	}); err != nil {
		t.Fatalf("register entry: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	prev := copyPath
	copyPath = func(ctx context.Context, src, dst string, isDir bool, fn func(string)) error {
		if isDir {
			_ = os.MkdirAll(dst, 0o755)
			_ = os.WriteFile(filepath.Join(dst, "partial"), []byte("x"), 0o600)
		}
		cancel()
		return ctx.Err()
	}
	t.Cleanup(func() { copyPath = prev })

	err = Undo(UndoOptions{Context: ctx, Entry: entry})
	if err == nil {
		t.Fatal("Undo succeeded despite mid-copy cancellation")
	}
	if !strings.Contains(err.Error(), "copy back") && !errors.Is(err, context.Canceled) {
		t.Errorf("error = %v, want copy error or context.Canceled", err)
	}
	// Symlink must still be in place.
	fi, err := os.Lstat(src)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode()&os.ModeSymlink == 0 {
		t.Error("symlink was removed despite cancellation")
	}
	// No undo-tmp left behind.
	if _, err := os.Lstat(src + undoTempSuffix); !errors.Is(err, os.ErrNotExist) {
		t.Error("undo-tmp left behind after cancellation")
	}
	// External copy must still exist.
	if _, err := os.Stat(dst); err != nil {
		t.Error("external copy was removed despite cancellation")
	}
}
