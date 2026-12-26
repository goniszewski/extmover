package main

import (
	"bytes"
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"extmover/internal/disks"
	"extmover/internal/mover"
	"extmover/internal/registry"
)

// pinMoverSeams replaces the mover entry-point seams for a test and returns
// a restore function.
func pinMoverSeams(t *testing.T, move func(mover.MoveOptions) (*registry.Entry, error), restore func(mover.RestoreOptions) error, undo func(mover.UndoOptions) error) {
	t.Helper()
	origMove, origRestore, origUndo := moverMove, moverRestore, moverUndo
	if move != nil {
		moverMove = move
	}
	if restore != nil {
		moverRestore = restore
	}
	if undo != nil {
		moverUndo = undo
	}
	t.Cleanup(func() { moverMove, moverRestore, moverUndo = origMove, origRestore, origUndo })
}

// cancellable reports whether ctx can be cancelled (Done() is nil for
// context.Background, which is what the commands passed before the wiring).
func cancellable(ctx context.Context) bool {
	return ctx != nil && ctx.Done() != nil
}

// TestRunMoveWiresCancellableContext pins that runMove passes a cancellable
// context to the engine — previously every command passed none, so the
// engine's phase-boundary cancellation (ADR-0001, cancel_test.go) was
// unreachable from every shipped entry point.
func TestRunMoveWiresCancellableContext(t *testing.T) {
	inTempHome(t)
	root := t.TempDir()
	src, volMount, _ := moveFixture(t, root)
	pinVolumes(t, []disks.Volume{{UUID: "V-1", Name: "TestDisk", MountPoint: volMount}})

	var captured context.Context
	pinMoverSeams(t, func(opts mover.MoveOptions) (*registry.Entry, error) {
		captured = opts.Context
		return &registry.Entry{ID: "01K5ZQ00000000000000000TST", Source: opts.Source, ExternalPath: opts.Destination}, nil
	}, nil, nil)

	var buf bytes.Buffer
	if code := runMove(&buf, []string{src, "--to", "TestDisk"}); code != 0 {
		t.Fatalf("runMove exit = %d; output:\n%s", code, buf.String())
	}
	if !cancellable(captured) {
		t.Error("runMove did not pass a cancellable context to mover.Move")
	}
}

// TestRunRestoreWiresCancellableContext is the restore twin.
func TestRunRestoreWiresCancellableContext(t *testing.T) {
	src, _ := restoreFixture(t)

	var captured context.Context
	pinMoverSeams(t, nil, func(opts mover.RestoreOptions) error {
		captured = opts.Context
		return nil
	}, nil)

	var buf bytes.Buffer
	if code := runRestore(&buf, []string{src}); code != 0 {
		t.Fatalf("runRestore exit = %d; output:\n%s", code, buf.String())
	}
	if !cancellable(captured) {
		t.Error("runRestore did not pass a cancellable context to mover.Restore")
	}
}

// TestRunUndoWiresCancellableContext is the undo twin.
func TestRunUndoWiresCancellableContext(t *testing.T) {
	src, _ := runUndoFixture(t)
	_ = src

	var captured context.Context
	pinMoverSeams(t, nil, nil, func(opts mover.UndoOptions) error {
		captured = opts.Context
		return nil
	})

	var buf bytes.Buffer
	if code := runUndo(&buf, []string{"--apply"}); code != 0 {
		t.Fatalf("runUndo exit = %d; output:\n%s", code, buf.String())
	}
	if !cancellable(captured) {
		t.Error("runUndo did not pass a cancellable context to mover.Undo")
	}
}

// TestRunMoveSIGINTExits130 is the end-to-end wiring proof: a real SIGINT
// delivered while the engine runs cancels the operation through the context
// and the command exits 130 (the conventional SIGINT code, matching plan)
// instead of dying mid-copy with no cleanup. The stub blocks until the
// context is cancelled, which guarantees the signal registration is active
// before the signal is sent — exactly one signal is delivered, so the
// default kill path is never armed.
func TestRunMoveSIGINTExits130(t *testing.T) {
	inTempHome(t)
	root := t.TempDir()
	src, volMount, _ := moveFixture(t, root)
	pinVolumes(t, []disks.Volume{{UUID: "V-1", Name: "TestDisk", MountPoint: volMount}})

	entered := make(chan struct{})
	pinMoverSeams(t, func(opts mover.MoveOptions) (*registry.Entry, error) {
		close(entered)
		<-opts.Context.Done()
		return nil, opts.Context.Err()
	}, nil, nil)

	code := make(chan int, 1)
	go func() {
		var buf bytes.Buffer
		code <- runMove(&buf, []string{src, "--to", "TestDisk"})
	}()

	select {
	case <-entered:
	case <-time.After(10 * time.Second):
		t.Fatal("moverMove stub was never entered")
	}

	proc, err := os.FindProcess(os.Getpid())
	if err != nil {
		t.Fatal(err)
	}
	if err := proc.Signal(os.Interrupt); err != nil {
		t.Fatalf("send SIGINT: %v", err)
	}

	select {
	case c := <-code:
		if c != 130 {
			t.Fatalf("runMove exit = %d, want 130 after SIGINT", c)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("runMove did not return after SIGINT")
	}

	// The source must be untouched: the engine never got to publish.
	fi, err := os.Lstat(src)
	if err != nil {
		t.Fatalf("source missing after interrupted move: %v", err)
	}
	if fi.Mode()&os.ModeSymlink != 0 {
		t.Error("source became a symlink despite the interrupted move")
	}
}

// TestInterruptedEnvelopeJSON pins the JSON mode of the interruption path:
// an error-member envelope on stdout plus exit 130.
func TestInterruptedEnvelopeJSON(t *testing.T) {
	var buf bytes.Buffer
	code := interrupted(&buf, "move", true, context.Canceled)
	if code != 130 {
		t.Fatalf("interrupted exit = %d, want 130", code)
	}
	out := buf.String()
	if !strings.Contains(out, `"error"`) || !strings.Contains(out, "interrupted") {
		t.Errorf("envelope missing the interruption error:\n%s", out)
	}
}
