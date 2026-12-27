package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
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
	// The strict write-contract decoders require the admissible member;
	// without it the macOS app could not decode the envelope at all and
	// reported a confusing "no envelope" error (fresh-review finding F21).
	var envelope map[string]any
	if err := json.Unmarshal(buf.Bytes(), &envelope); err != nil {
		t.Fatalf("not a JSON envelope: %v\n%s", err, out)
	}
	if envelope["admissible"] != false {
		t.Errorf("admissible = %v, want false so strict decoders decode the failure cleanly", envelope["admissible"])
	}
}

// TestRunMoveCoincidentFailureNotMisreportedAsInterrupted pins the
// attribution rule: when the operation fails for a REAL reason while the
// context happens to be cancelled (the user pressed Ctrl-C at some point),
// the command must report the real error — not claim an interruption.
// Previously the handler checked ctx.Err() != nil, so any coincident
// cancellation rewrote a genuine failure into "interrupted"/exit 130.
func TestRunMoveCoincidentFailureNotMisreportedAsInterrupted(t *testing.T) {
	inTempHome(t)
	root := t.TempDir()
	src, volMount, _ := moveFixture(t, root)
	pinVolumes(t, []disks.Volume{{UUID: "V-1", Name: "TestDisk", MountPoint: volMount}})

	entered := make(chan struct{})
	pinMoverSeams(t, func(opts mover.MoveOptions) (*registry.Entry, error) {
		close(entered)
		<-opts.Context.Done()
		// A real failure that happens to coincide with the cancellation.
		return nil, fmt.Errorf("permission denied: real failure")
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
		if c == 130 {
			t.Fatal("a real failure coinciding with SIGINT was misreported as an interruption (exit 130)")
		}
		if c != 1 {
			t.Fatalf("runMove exit = %d, want 1 for the real failure", c)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("runMove did not return after SIGINT")
	}
}

// writeTestProfile writes a minimal profile file referencing the pinned
// volume and returns its path. Sources are not touched by Resolve.
func writeTestProfile(t *testing.T, dir string, sources ...string) string {
	t.Helper()
	entries := make([]map[string]any, len(sources))
	for i, s := range sources {
		entries[i] = map[string]any{"source": s}
	}
	profile := map[string]any{
		"version": 1,
		"name":    "cancel-attribution",
		"volume":  map[string]any{"uuid": "V-1"},
		"entries": entries,
	}
	data, err := json.Marshal(profile)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "profile.json")
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// TestRunProfileApplySuccessDespiteSIGINTExits0 pins that a profile apply
// whose every move completed anyway (the SIGINT arrived after the last
// move finished) exits 0 with an honest stderr note — previously any
// coincident cancellation forced exit 130 and hid the successful results.
func TestRunProfileApplySuccessDespiteSIGINTExits0(t *testing.T) {
	inTempHome(t)
	root := t.TempDir()
	volMount := filepath.Join(root, "Vol")
	if err := os.MkdirAll(volMount, 0o755); err != nil {
		t.Fatal(err)
	}
	pinVolumes(t, []disks.Volume{{UUID: "V-1", Name: "Vol", MountPoint: volMount}})
	profilePath := writeTestProfile(t, root, filepath.Join(root, "alpha"))

	entered := make(chan struct{})
	pinMoverSeams(t, func(opts mover.MoveOptions) (*registry.Entry, error) {
		close(entered)
		<-opts.Context.Done()
		// The move completed despite the cancellation.
		return &registry.Entry{ID: "01K5ZQ00000000000000000TST", Source: opts.Source, ExternalPath: opts.Destination}, nil
	}, nil, nil)

	code := make(chan int, 1)
	go func() {
		var buf bytes.Buffer
		code <- runProfileApply(&buf, []string{profilePath})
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
		if c != 0 {
			t.Fatalf("runProfileApply exit = %d, want 0 when every move completed", c)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("runProfileApply did not return after SIGINT")
	}
}

// TestRunProfileApplyAllCancelledExits130 pins that when every failure was
// the SIGINT itself, the apply reports the interruption (exit 130) with a
// single error-member JSON envelope — not a results payload followed by a
// second envelope.
func TestRunProfileApplyAllCancelledExits130(t *testing.T) {
	inTempHome(t)
	root := t.TempDir()
	volMount := filepath.Join(root, "Vol")
	if err := os.MkdirAll(volMount, 0o755); err != nil {
		t.Fatal(err)
	}
	pinVolumes(t, []disks.Volume{{UUID: "V-1", Name: "Vol", MountPoint: volMount}})
	profilePath := writeTestProfile(t, root, filepath.Join(root, "alpha"))

	entered := make(chan struct{})
	pinMoverSeams(t, func(opts mover.MoveOptions) (*registry.Entry, error) {
		close(entered)
		<-opts.Context.Done()
		return nil, opts.Context.Err()
	}, nil, nil)

	type outcome struct {
		code int
		out  string
	}
	done := make(chan outcome, 1)
	go func() {
		var buf bytes.Buffer
		code := runProfileApply(&buf, []string{"--json", profilePath})
		done <- outcome{code, buf.String()}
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
	case o := <-done:
		if o.code != 130 {
			t.Fatalf("runProfileApply exit = %d, want 130 when every failure was the SIGINT", o.code)
		}
		if !strings.Contains(o.out, "interrupted") {
			t.Fatalf("JSON output missing the interruption envelope: %s", o.out)
		}
		// The results stay visible: entries that completed before the
		// cancel are registered, and machine consumers must be able to
		// tell what happened (adversarial-review finding: hiding them
		// made partial success invisible).
		if !strings.Contains(o.out, "results") {
			t.Fatalf("JSON output hides the results payload: %s", o.out)
		}
		// Exactly one contract envelope: the output must be a single
		// JSON object with nothing after it.
		var envelope map[string]any
		if err := json.Unmarshal([]byte(o.out), &envelope); err != nil {
			t.Fatalf("output is not a single JSON envelope: %v\n%s", err, o.out)
		}
		if _, ok := envelope["error"]; !ok {
			t.Fatalf("envelope missing the error member: %s", o.out)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("runProfileApply did not return after SIGINT")
	}
}

// TestRunProfileApplyMixedFailuresExit1 pins the mixed case: one entry
// fails for a real reason and a later entry is skipped because of the
// SIGINT. The apply must exit 1 (real failures exist), print the results,
// and note the SIGINT-skipped entries on stderr — not collapse everything
// into a generic "interrupted".
func TestRunProfileApplyMixedFailuresExit1(t *testing.T) {
	inTempHome(t)
	root := t.TempDir()
	volMount := filepath.Join(root, "Vol")
	if err := os.MkdirAll(volMount, 0o755); err != nil {
		t.Fatal(err)
	}
	pinVolumes(t, []disks.Volume{{UUID: "V-1", Name: "Vol", MountPoint: volMount}})
	profilePath := writeTestProfile(t, root, filepath.Join(root, "alpha"), filepath.Join(root, "beta"))

	proc, err := os.FindProcess(os.Getpid())
	if err != nil {
		t.Fatal(err)
	}
	calls := 0
	pinMoverSeams(t, func(opts mover.MoveOptions) (*registry.Entry, error) {
		calls++
		if calls > 1 {
			t.Errorf("moverMove called %d times; the second entry must be skipped by the cancellation check, not reach the engine", calls)
			return nil, fmt.Errorf("unexpected extra call")
		}
		// Fail for a real reason, but only after the SIGINT has been
		// delivered and the context cancelled, so the cancellation is
		// guaranteed to be in effect for the next entry.
		if err := proc.Signal(os.Interrupt); err != nil {
			t.Errorf("send SIGINT: %v", err)
		}
		<-opts.Context.Done()
		return nil, fmt.Errorf("disk full: real failure")
	}, nil, nil)

	var buf bytes.Buffer
	stderr := captureStderr(t, func() {
		if code := runProfileApply(&buf, []string{profilePath}); code != 1 {
			t.Errorf("runProfileApply exit = %d, want 1 for mixed real+cancel failures", code)
		}
	})
	out := buf.String()
	if !strings.Contains(out, "disk full: real failure") {
		t.Fatalf("results do not show the real failure: %s", out)
	}
	if !strings.Contains(out, "context canceled") {
		t.Fatalf("results do not show the cancelled entry: %s", out)
	}
	if !strings.Contains(stderr, "skipped because of the SIGINT") {
		t.Fatalf("stderr missing the SIGINT-skip note: %q", stderr)
	}
	if strings.Contains(stderr, "interrupted —") {
		t.Fatalf("mixed failures were misreported as a plain interruption: %q", stderr)
	}
}

// TestRunMoveSIGTERMWiresGracefulStop pins that SIGTERM — the signal the
// macOS app uses to terminate CLI children on cancel/timeout — routes into
// the same graceful safe-boundary stop as SIGINT (exit 130, source
// untouched) instead of Go's default instant kill mid-copy. Without this,
// every app-initiated cancellation bypassed the entire cancellation
// machinery added in 1c4f06c/b36cd90.
func TestRunMoveSIGTERMWiresGracefulStop(t *testing.T) {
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
	if err := proc.Signal(syscall.SIGTERM); err != nil {
		t.Fatalf("send SIGTERM: %v", err)
	}

	select {
	case c := <-code:
		if c != 130 {
			t.Fatalf("runMove exit = %d, want 130 after SIGTERM", c)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("runMove did not return after SIGTERM")
	}

	fi, err := os.Lstat(src)
	if err != nil {
		t.Fatalf("source missing after SIGTERM-stopped move: %v", err)
	}
	if fi.Mode()&os.ModeSymlink != 0 {
		t.Error("source became a symlink despite the SIGTERM-stopped move")
	}
}

// TestRunProfileApplyNestedSIGINTCascadeExits130 pins the fresh-review
// finding: with a nested profile, a SIGINT that cancels the child's move
// used to leave the parent's dependency skip counted as a real error —
// exit 1 with a false "the failures above are real errors" instead of
// the conventional 130. The skip now inherits the interruption
// attribution of the dependency that blocked it, so an all-cancel
// cascade reports the interruption with the results visible.
func TestRunProfileApplyNestedSIGINTCascadeExits130(t *testing.T) {
	inTempHome(t)
	root := t.TempDir()
	volMount := filepath.Join(root, "Vol")
	if err := os.MkdirAll(volMount, 0o755); err != nil {
		t.Fatal(err)
	}
	pinVolumes(t, []disks.Volume{{UUID: "V-1", Name: "Vol", MountPoint: volMount}})

	// Nested sources: child inside parent. The schedule moves the child
	// first; the parent depends on it.
	parent := filepath.Join(root, "alpha")
	child := filepath.Join(parent, "beta")
	for _, dir := range []string{parent, child} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "file.txt"), []byte(dir), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	profilePath := writeTestProfile(t, root, parent, child)

	entered := make(chan struct{})
	pinMoverSeams(t, func(opts mover.MoveOptions) (*registry.Entry, error) {
		if opts.Source != child {
			t.Errorf("moverMove called for %s; the parent must be dependency-blocked, never attempted", opts.Source)
			return nil, fmt.Errorf("unexpected call")
		}
		close(entered)
		<-opts.Context.Done()
		return nil, opts.Context.Err()
	}, nil, nil)

	type outcome struct {
		code   int
		out    string
		stderr string
	}
	done := make(chan outcome, 1)
	go func() {
		var buf bytes.Buffer
		code := 0
		stderr := captureStderr(t, func() {
			code = runProfileApply(&buf, []string{"--json", profilePath})
		})
		done <- outcome{code, buf.String(), stderr}
	}()

	select {
	case <-entered:
	case <-time.After(10 * time.Second):
		t.Fatal("moverMove stub was never entered for the child")
	}
	proc, err := os.FindProcess(os.Getpid())
	if err != nil {
		t.Fatal(err)
	}
	if err := proc.Signal(os.Interrupt); err != nil {
		t.Fatalf("send SIGINT: %v", err)
	}

	select {
	case o := <-done:
		if o.code != 130 {
			t.Fatalf("runProfileApply exit = %d, want 130 when the whole cascade is the SIGINT; stderr: %s", o.code, o.stderr)
		}
		var envelope map[string]any
		if err := json.Unmarshal([]byte(o.out), &envelope); err != nil {
			t.Fatalf("output is not a single JSON envelope: %v\n%s", err, o.out)
		}
		if _, ok := envelope["error"]; !ok {
			t.Fatalf("envelope missing the error member: %s", o.out)
		}
		results, ok := envelope["results"].([]any)
		if !ok || len(results) != 2 {
			t.Fatalf("envelope results = %v, want 2 entries", envelope["results"])
		}
		// The child failed by cancellation; the parent was skipped and
		// inherits the interruption attribution — neither is a real
		// error.
		var childResult, parentResult map[string]any
		for _, r := range results {
			m := r.(map[string]any)
			if strings.HasSuffix(m["source"].(string), "beta") {
				childResult = m
			} else {
				parentResult = m
			}
		}
		if childResult == nil || parentResult == nil {
			t.Fatalf("results do not name both sources: %s", o.out)
		}
		if childResult["interrupted"] != true {
			t.Errorf("child result not marked interrupted: %v", childResult)
		}
		if parentResult["skipped"] != true || parentResult["interrupted"] != true {
			t.Errorf("parent skip not marked skipped+interrupted: %v", parentResult)
		}
		if strings.Contains(o.stderr, "real errors") {
			t.Errorf("stderr claims real errors for an all-cancel cascade: %q", o.stderr)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("runProfileApply did not return after SIGINT")
	}
}
