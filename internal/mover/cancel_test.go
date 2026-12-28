package mover

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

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
// pending-move record, or orphaned manifest was left behind by a cancelled
// or refused move, and that the destination parent chain the move created
// was removed again.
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
	if entries, err := os.ReadDir(pendingMovesDir()); err == nil && len(entries) > 0 {
		names := make([]string, len(entries))
		for i, e := range entries {
			names[i] = e.Name()
		}
		t.Errorf("pending-move records left behind: %v", names)
	}
	if entries, err := os.ReadDir(ManifestsDir()); err == nil && len(entries) > 0 {
		names := make([]string, len(entries))
		for i, e := range entries {
			names[i] = e.Name()
		}
		t.Errorf("orphaned manifests left behind: %v", names)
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
	if _, err := os.Lstat(src + UndoTmpSuffix); !errors.Is(err, os.ErrNotExist) {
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
	if _, err := os.Lstat(src + UndoTmpSuffix); !errors.Is(err, os.ErrNotExist) {
		t.Error("undo-tmp left behind after cancellation")
	}
	// External copy must still exist.
	if _, err := os.Stat(dst); err != nil {
		t.Error("external copy was removed despite cancellation")
	}
}

// cancelOnVerify returns a ProgressCallback that cancels the context when
// the verify phase starts — landing the cancellation after the post-copy
// ctx check, in the window that previously had no check at all (verify,
// sync, manifest, persist), so the operation used to run to completion
// and report success despite the Ctrl-C.
func cancelOnVerify(cancel context.CancelFunc) func(ProgressEvent) {
	return func(ev ProgressEvent) {
		if ev.Phase == PhaseVerify {
			cancel()
		}
	}
}

// TestMoveCancelBeforePublish pins the last clean refusal point: a cancel
// landing during verify (after the post-copy check) must refuse before the
// first publish rename — source untouched, staging and pending record
// retired, nothing to recover. Previously the cancel was ignored and the
// move completed successfully.
func TestMoveCancelBeforePublish(t *testing.T) {
	src, dst := cancellationFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	_, err := Move(MoveOptions{
		Context:          ctx,
		Source:           src,
		Destination:      dst,
		ProgressCallback: cancelOnVerify(cancel),
	})
	if err == nil {
		t.Fatal("Move succeeded despite a cancel landing during verify")
	}
	if !errors.Is(err, context.Canceled) {
		t.Errorf("error = %v, want context.Canceled", err)
	}
	if !strings.Contains(err.Error(), "before publish") {
		t.Errorf("error = %q, want the before-publish refusal point", err)
	}
	assertNoMoveResidue(t, src, dst)
	// The source must be untouched: still a real file, not a symlink.
	fi, lerr := os.Lstat(src)
	if lerr != nil {
		t.Fatalf("source missing after cancelled move: %v", lerr)
	}
	if fi.Mode()&os.ModeSymlink != 0 {
		t.Error("source became a symlink despite the cancelled move")
	}
}

// TestRestoreCancelBeforeSwap pins the same boundary for Restore: a cancel
// during verify must refuse before the first swap rename — symlink,
// external copy, and registry untouched, staging discarded. Previously
// the cancel was ignored and the restore completed, deleting the external
// copy despite the Ctrl-C.
func TestRestoreCancelBeforeSwap(t *testing.T) {
	src, dst := cancellationFixture(t)
	entry, err := Move(MoveOptions{Source: src, Destination: dst})
	if err != nil {
		t.Fatalf("setup move: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	err = Restore(RestoreOptions{
		Context:          ctx,
		Entry:            entry,
		ProgressCallback: cancelOnVerify(cancel),
	})
	if err == nil {
		t.Fatal("Restore succeeded despite a cancel landing during verify")
	}
	if !errors.Is(err, context.Canceled) {
		t.Errorf("error = %v, want context.Canceled", err)
	}
	if !strings.Contains(err.Error(), "before swap") {
		t.Errorf("error = %q, want the before-swap refusal point", err)
	}
	// Symlink still in place, external copy intact, no marker residue.
	fi, lerr := os.Lstat(src)
	if lerr != nil {
		t.Fatal(lerr)
	}
	if fi.Mode()&os.ModeSymlink == 0 {
		t.Error("symlink was removed despite cancellation")
	}
	if _, serr := os.Stat(dst); serr != nil {
		t.Error("external copy was removed despite cancellation")
	}
	if _, merr := os.Lstat(src + RestoreTmpSuffix); !errors.Is(merr, os.ErrNotExist) {
		t.Error("restore-tmp left behind after cancellation")
	}
}

// TestUndoCancelBeforeCommit pins the same boundary for Undo: a cancel
// during verify must refuse before the commit transaction (which performs
// the swap) — symlink, external copy, and registry untouched. Previously
// the cancel was ignored and the undo completed.
func TestUndoCancelBeforeCommit(t *testing.T) {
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
	defer cancel()
	err = Undo(UndoOptions{
		Context:          ctx,
		Entry:            entry,
		ProgressCallback: cancelOnVerify(cancel),
	})
	if err == nil {
		t.Fatal("Undo succeeded despite a cancel landing during verify")
	}
	if !errors.Is(err, context.Canceled) {
		t.Errorf("error = %v, want context.Canceled", err)
	}
	if !strings.Contains(err.Error(), "before commit") {
		t.Errorf("error = %q, want the before-commit refusal point", err)
	}
	// Symlink still in place, external copy intact, no marker residue,
	// registry entry still present.
	fi, lerr := os.Lstat(src)
	if lerr != nil {
		t.Fatal(lerr)
	}
	if fi.Mode()&os.ModeSymlink == 0 {
		t.Error("symlink was removed despite cancellation")
	}
	if _, serr := os.Stat(dst); serr != nil {
		t.Error("external copy was removed despite cancellation")
	}
	if _, merr := os.Lstat(src + UndoTmpSuffix); !errors.Is(merr, os.ErrNotExist) {
		t.Error("undo-tmp left behind after cancellation")
	}
	reg, rerr := registry.LoadReadOnly()
	if rerr != nil {
		t.Fatal(rerr)
	}
	if reg.FindByID(entry.ID) == nil {
		t.Error("registry entry removed despite the cancelled undo")
	}
}

// TestCopySubprocessCancelAttributesCancellation pins the real-subprocess
// cancellation path: exec.CommandContext kills the child on cancel, but
// Wait returns a bare "signal: killed" *ExitError that does NOT wrap
// ctx.Err() (verified empirically on go1.27) — without attributeCopyError
// the CLI would report a generic error with exit 1 instead of an honest
// interruption with exit 130. These tests run the REAL rsync/ditto
// against a large file and cancel mid-copy; no seams are stubbed.
func TestCopySubprocessCancelAttributesCancellation(t *testing.T) {
	root := t.TempDir()
	src := filepath.Join(root, "src")
	if err := os.MkdirAll(src, 0o755); err != nil {
		t.Fatal(err)
	}
	// Large enough that the copy cannot finish before the cancel lands.
	big := filepath.Join(src, "big.bin")
	f, err := os.Create(big)
	if err != nil {
		t.Fatal(err)
	}
	chunk := make([]byte, 4<<20)
	for i := 0; i < 64; i++ { // 256 MiB
		if _, err := f.Write(chunk); err != nil {
			f.Close()
			t.Fatal(err)
		}
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}

	t.Run("ditto single file", func(t *testing.T) {
		// ditto clone-copies instantly on APFS (same volume), so a
		// mid-copy cancel is not reachable there; the attribution
		// wrapper is identical for both copy tools and is unit-tested
		// below. Here we only pin that an un-cancelled ditto succeeds.
		dst := filepath.Join(root, "ditto-out")
		if err := dittoFile(context.Background(), big, dst); err != nil {
			t.Fatalf("dittoFile without cancel: %v", err)
		}
	})

	t.Run("rsync directory", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		time.AfterFunc(30*time.Millisecond, cancel)
		dst := filepath.Join(root, "rsync-out")
		err := rsyncDir(ctx, src, dst, nil)
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("rsyncDir error = %v, want errors.Is(context.Canceled)", err)
		}
	})

	t.Run("rsync directory with progress", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		time.AfterFunc(30*time.Millisecond, cancel)
		dst := filepath.Join(root, "rsync-progress-out")
		err := rsyncDir(ctx, src, dst, func(string) {})
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("rsyncDir(progress) error = %v, want errors.Is(context.Canceled)", err)
		}
	})

	t.Run("no cancel still succeeds", func(t *testing.T) {
		dst := filepath.Join(root, "ditto-ok")
		if err := dittoFile(context.Background(), big, dst); err != nil {
			t.Fatalf("dittoFile without cancel: %v", err)
		}
	})
}

// TestAttributeCopyError pins the wrapper's cases directly, using REAL
// subprocesses so the ExitError shapes are genuine rather than fabricated:
// a subprocess killed by the cancel watcher is attributed to the
// cancellation (errors.Is holds); a subprocess that failed on its own with
// an exit status keeps its real cause even under a cancelled context (the
// fresh-review finding: ENOSPC/EIO must not be masked as "context
// canceled"); a plain error is not provably a kill and passes through; a
// failure with a live context passes through untouched; and a nil error
// passes through (a copy that completed despite the cancel is caught by
// the caller's post-copy check, not here).
func TestAttributeCopyError(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	// Killed by the context: sh kills itself with SIGKILL, the shape
	// exec.CommandContext's cancel watcher produces.
	killed := exec.Command("sh", "-c", "kill -KILL $$").Run()
	var killedExit *exec.ExitError
	if !errors.As(killed, &killedExit) {
		t.Fatalf("killed subprocess error = %v (%T), want *exec.ExitError", killed, killed)
	}
	if err := attributeCopyError(ctx, killed); !errors.Is(err, context.Canceled) {
		t.Errorf("killed subprocess under cancelled ctx: error = %v, want errors.Is(context.Canceled)", err)
	}

	// Failed on its own with an exit status (the ENOSPC/EIO shape): the
	// real cause must survive a coincidentally cancelled context.
	failed := exec.Command("sh", "-c", "exit 3").Run()
	var failedExit *exec.ExitError
	if !errors.As(failed, &failedExit) {
		t.Fatalf("failing subprocess error = %v (%T), want *exec.ExitError", failed, failed)
	}
	if err := attributeCopyError(ctx, failed); err != failed {
		t.Errorf("exit-status failure under cancelled ctx: error = %v, want the original %v untouched (real copy failures must not be masked as cancellation)", err, failed)
	}
	if errors.Is(attributeCopyError(ctx, failed), context.Canceled) {
		t.Errorf("exit-status failure under cancelled ctx was masked as context.Canceled")
	}

	// An error that already wraps the context error is attributed.
	wrapped := fmt.Errorf("wait: %w", context.Canceled)
	if err := attributeCopyError(ctx, wrapped); !errors.Is(err, context.Canceled) {
		t.Errorf("ctx-wrapping error: error = %v, want errors.Is(context.Canceled)", err)
	}

	// A plain error is not provably a kill: pass through.
	plain := errors.New("signal: killed")
	if err := attributeCopyError(ctx, plain); err != plain {
		t.Errorf("plain error under cancelled ctx: error = %v, want the original untouched", err)
	}

	if err := attributeCopyError(context.Background(), errors.New("disk full")); err == nil || err.Error() != "disk full" {
		t.Errorf("live ctx: error = %v, want the original error untouched", err)
	}
	if err := attributeCopyError(ctx, nil); err != nil {
		t.Errorf("nil error: got %v, want nil", err)
	}
}
