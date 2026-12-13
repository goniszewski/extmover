package mover

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/oklog/ulid/v2"

	"extmover/internal/registry"
)

func TestManagedRoundTripAndRecoveryRecords(t *testing.T) {
	root := t.TempDir()
	t.Setenv("HOME", filepath.Join(root, "home"))
	src, dst := filepath.Join(root, "source"), filepath.Join(root, "destination")
	file(t, src, "sample")
	e, err := MoveManaged(MoveOptions{Source: src, Destination: dst, copy: copyFile})
	if err != nil {
		t.Fatal(err)
	}
	r, err := registry.Load()
	if err != nil || r.FindByID(e.ID) == nil {
		t.Fatalf("move registry missing: %v", err)
	}
	if err := RestoreManaged(RestoreOptions{Entry: e, copy: copyFile}); err != nil {
		t.Fatal(err)
	}
	r, err = registry.Load()
	if err != nil || len(r.Entries) != 0 {
		t.Fatalf("restore registry not updated: %v", err)
	}
	txs, err := Transactions()
	if err != nil || len(txs) != 2 {
		t.Fatalf("want two transaction records, got %v (%v)", txs, err)
	}
	for _, tx := range txs {
		if phase, err := Recover(tx.ID); err != nil || phase != "completed" {
			t.Fatalf("expected idempotent completion, got %s (%v)", phase, err)
		}
	}
	contents(t, src, "sample")
	contents(t, dst, "sample")
	contents(t, e.RecoveryPath, "sample")
}

func TestInterruptedTransferRecovery(t *testing.T) {
	for _, scenario := range []string{"copy", "move-commit", "restore-commit", "unknown-source"} {
		t.Run(scenario, func(t *testing.T) {
			root := t.TempDir()
			t.Setenv("HOME", filepath.Join(root, "home"))
			src, dst := filepath.Join(root, "source"), filepath.Join(root, "destination")
			file(t, src, "sample")
			if scenario == "restore-commit" {
				if _, err := MoveManaged(MoveOptions{Source: src, Destination: dst, copy: copyFile}); err != nil {
					t.Fatal(err)
				}
			}
			cmd := exec.Command(os.Args[0], "-test.run=^TestCrashHelper$")
			cmd.Env = append(os.Environ(), "EXTMOVER_FIXTURE="+root, "EXTMOVER_CRASH="+scenario)
			out, err := cmd.CombinedOutput()
			var exited *exec.ExitError
			if !errors.As(err, &exited) || exited.ExitCode() != 42 {
				t.Fatalf("child did not exit at injected boundary: %v %s", err, out)
			}
			txs, err := Transactions()
			if err != nil {
				t.Fatal(err)
			}
			var pending Transaction
			for _, tx := range txs {
				if tx.pending() {
					pending = tx
				}
			}
			if pending.ID == "" {
				t.Fatal("crash left no recoverable record")
			}
			if r, err := registry.Load(); err != nil || len(r.Entries) != map[string]int{"restore-commit": 1}[scenario] {
				t.Fatalf("registry falsely reported physical commit: %+v %v", r, err)
			}
			if _, err := MoveManaged(MoveOptions{Source: src, Destination: dst, copy: copyFile}); err == nil ||
				!strings.Contains(err.Error(), "recover") {
				t.Fatalf("pending transaction didn't block new operation: %v", err)
			}
			if scenario == "unknown-source" {
				if err := os.Rename(src, src+".retained"); err != nil {
					t.Fatal(err)
				}
				file(t, src, "other")
				if _, err := Recover(pending.ID); err == nil {
					t.Fatal("recovery guessed ownership")
				}
				contents(t, src, "other")
				contents(t, src+".retained", "sample")
				return
			}
			want := "completed"
			if scenario == "copy" {
				want = "rolled-back"
			}
			for i := 0; i < 2; i++ {
				if got, err := Recover(pending.ID); err != nil || got != want {
					t.Fatalf("recover #%d got %q %v, want %q", i, got, err, want)
				}
			}
			contents(t, src, "sample")
			if scenario != "copy" {
				contents(t, dst, "sample")
			}
		})
	}
}

func TestCrashHelper(t *testing.T) {
	root, scenario := os.Getenv("EXTMOVER_FIXTURE"), os.Getenv("EXTMOVER_CRASH")
	if root == "" || scenario == "" {
		return
	}
	src, dst := filepath.Join(root, "source"), filepath.Join(root, "destination")
	tx := &Transaction{Version: journalVersion, ID: ulid.Make().String(), Kind: "move"}
	if scenario == "restore-commit" {
		r, err := registry.Load()
		if err != nil || len(r.Entries) != 1 {
			t.Fatalf("could not load synthetic restore: %v", err)
		}
		tx.Kind = "restore"
		if err := Restore(RestoreOptions{Entry: r.Entries[0], copy: copyFile, checkpoint: tx.checkpoint}); err != nil {
			t.Fatal(err)
		}
	} else {
		cp := copyFile
		if scenario != "move-commit" {
			cp = func(ctx context.Context, src, stage string, dir bool, fn func(string)) error {
				if err := copyFile(ctx, src, stage, dir, fn); err != nil {
					return err
				}
				os.Exit(42)
				return nil
			}
		}
		if _, err := Move(MoveOptions{Source: src, Destination: dst, copy: cp, checkpoint: tx.checkpoint}); err != nil {
			t.Fatal(err)
		}
	}
	os.Exit(42)
}

func TestConcurrentWriterAndCorruption(t *testing.T) {
	root := t.TempDir()
	t.Setenv("HOME", filepath.Join(root, "home"))
	src, dst := filepath.Join(root, "source"), filepath.Join(root, "destination")
	file(t, src, "sample")
	if err := os.MkdirAll(registry.Dir(), 0o700); err != nil {
		t.Fatal(err)
	}
	file(t, registry.Path(), "{corrupt")
	if _, err := MoveManaged(MoveOptions{Source: src, Destination: dst, copy: copyFile}); err == nil {
		t.Fatal("move attempted with corrupt registry")
	}
	contents(t, src, "sample")
	contents(t, registry.Path(), "{corrupt")
	if err := os.Remove(registry.Path()); err != nil {
		t.Fatal(err)
	}
	_, err := MoveManaged(MoveOptions{Source: src, Destination: dst, copy: func(ctx context.Context, src, stage string, dir bool, fn func(string)) error {
		if _, err := registry.Update(func(*registry.Registry) error { return nil }); err == nil ||
			!strings.Contains(err.Error(), "another ExtMover operation") {
			t.Fatalf("second writer was not excluded: %v", err)
		}
		return copyFile(ctx, src, stage, dir, fn)
	}})
	if err != nil {
		t.Fatal(err)
	}
}
