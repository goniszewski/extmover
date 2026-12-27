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

// warningFixture builds a completed move (source symlinked to the external
// copy, entry registered, manifest stored) that a Restore or Undo can
// operate on, with the commit seam pointed at a temp registry path.
func warningFixture(t *testing.T) (entry *registry.Entry, src, dst, regPath string) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	regPath = filepath.Join(home, "registry.json")
	swapCommit(t, regPath)

	fx := makeFidelityFixture(t, filepath.Join(home, "src", "item"))
	src = fx.root
	dst = filepath.Join(home, "Volumes", "TestDisk", "item")
	entry, err := Move(MoveOptions{Source: src, Destination: dst})
	if err != nil {
		t.Fatalf("Move: %v", err)
	}
	seedRegistry(t, regPath, entry)
	return entry, src, dst, regPath
}

// TestRestoreKeepCopyReportsRetentionOutcomeAndWarning pins the structured
// warning channel and outcome report (fresh-review finding: retained-copy
// outcomes went only to stderr — invisible to JSON envelopes, the macOS
// app, and the TUI alt screen — and the restore envelope's kept_copy
// echoed the requested flag rather than the outcome).
func TestRestoreKeepCopyReportsRetentionOutcomeAndWarning(t *testing.T) {
	entry, src, dst, _ := warningFixture(t)

	var warnings []string
	var outcome OperationOutcome
	stderr := captureStderr(t, func() {
		if err := Restore(RestoreOptions{
			Entry: entry, KeepCopy: true, Untrack: true,
			WarningFn: func(s string) { warnings = append(warnings, s) },
			Outcome:   &outcome,
		}); err != nil {
			t.Errorf("Restore: %v", err)
		}
	})

	if !outcome.ExternalRetained {
		t.Error("outcome.ExternalRetained = false with KeepCopy, want true")
	}
	if len(warnings) == 0 {
		t.Fatal("no warnings reached WarningFn; the retained-copy warning must travel the structured channel")
	}
	if !strings.Contains(strings.Join(warnings, "\n"), "retained") {
		t.Errorf("warnings = %v, want the retained-copy warning", warnings)
	}
	// Dual channel: the human channel (stderr) keeps the warning too.
	if !strings.Contains(stderr, "retained") {
		t.Errorf("stderr lost the warning: %q", stderr)
	}
	// The copy is actually still there, and the source was restored.
	if _, err := os.Lstat(dst); err != nil {
		t.Errorf("external copy removed despite KeepCopy: %v", err)
	}
	if fi := mustLstat(t, src); fi.Mode()&os.ModeSymlink != 0 {
		t.Error("source still a symlink after restore")
	}
}

// TestRestoreNoKeepHappyPathReportsNotRetained is the negative control:
// without KeepCopy and without drift the external copy is removed, the
// outcome says not retained, and no warnings fire.
func TestRestoreNoKeepHappyPathReportsNotRetained(t *testing.T) {
	entry, _, dst, _ := warningFixture(t)

	var warnings []string
	var outcome OperationOutcome
	if err := Restore(RestoreOptions{
		Entry: entry, Untrack: true,
		WarningFn: func(s string) { warnings = append(warnings, s) },
		Outcome:   &outcome,
	}); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if outcome.ExternalRetained {
		t.Error("outcome.ExternalRetained = true after a clean removal, want false")
	}
	if len(warnings) != 0 {
		t.Errorf("warnings = %v on a clean restore, want none", warnings)
	}
	requireNotExist(t, dst, "external copy")
}

// TestRestoreKeepCopyWarnsOnMidOperationDivergence pins fresh-review
// finding F19: with --keep the pre-swap external re-verify used to be
// skipped entirely, so an edit through the managed symlink landing during
// the copy left the promoted copy and the retained copy diverged with no
// warning in either direction. The re-verify now runs with KeepCopy too;
// since nothing is deleted the mismatch warns instead of refusing.
func TestRestoreKeepCopyWarnsOnMidOperationDivergence(t *testing.T) {
	// installLateEditStub delegates to the real copy tool (preserving
	// modes, xattrs, and symlinks so the fidelity check still passes) and
	// then appends a file to the external tree — simulating an edit
	// through the managed symlink landing while the copy runs.
	installLateEditStub := func(t *testing.T) {
		t.Helper()
		real := copyPath
		copyPath = func(ctx context.Context, from, to string, isDir bool, progressFn func(string)) error {
			if err := real(ctx, from, to, isDir, progressFn); err != nil {
				return err
			}
			return os.WriteFile(filepath.Join(from, "late-edit.txt"), []byte("edit through the link"), 0o600)
		}
		t.Cleanup(func() { copyPath = real })
	}

	t.Run("with keep: warns and completes, both copies kept", func(t *testing.T) {
		entry, src, dst, _ := warningFixture(t)
		installLateEditStub(t)

		var warnings []string
		var outcome OperationOutcome
		err := Restore(RestoreOptions{
			Entry: entry, KeepCopy: true, Untrack: true,
			WarningFn: func(s string) { warnings = append(warnings, s) },
			Outcome:   &outcome,
		})
		if err != nil {
			t.Fatalf("Restore with KeepCopy must complete despite divergence (nothing is deleted): %v", err)
		}
		joined := strings.Join(warnings, "\n")
		if !strings.Contains(joined, "changed during the restore") {
			t.Errorf("warnings = %v, want the divergence warning", warnings)
		}
		if !outcome.ExternalRetained {
			t.Error("outcome.ExternalRetained = false, want true")
		}
		// The retained copy holds the late edit; the promoted copy
		// reflects the verified baseline and does not.
		if _, err := os.Lstat(filepath.Join(dst, "late-edit.txt")); err != nil {
			t.Errorf("retained copy lost the late edit: %v", err)
		}
		if _, err := os.Lstat(filepath.Join(src, "late-edit.txt")); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("promoted copy unexpectedly contains the late edit: %v", err)
		}
	})

	t.Run("without keep: the same divergence still refuses", func(t *testing.T) {
		entry, src, dst, _ := warningFixture(t)
		installLateEditStub(t)

		err := Restore(RestoreOptions{Entry: entry, Untrack: true})
		if !errors.Is(err, ErrExternalChangedMidOperation) {
			t.Fatalf("Restore without keep error = %v, want ErrExternalChangedMidOperation", err)
		}
		// Clean refusal: symlink and external copy untouched.
		if fi := mustLstat(t, src); fi.Mode()&os.ModeSymlink == 0 {
			t.Error("source changed despite the refusal")
		}
		if _, err := os.Lstat(dst); err != nil {
			t.Errorf("external copy touched despite the refusal: %v", err)
		}
	})
}

// TestUndoDriftAtDeletionWarnsAndReportsRetention pins the undo side of
// the structured channel: an edit landing in the external tree during the
// commit transaction (after the pre-commit re-verify, before the deletion
// re-verify) keeps the copy, warns on both channels, and reports the
// retention in the outcome — where the undo envelope previously had no
// kept_copy field at all.
func TestUndoDriftAtDeletionWarnsAndReportsRetention(t *testing.T) {
	entry, src, dst, regPath := warningFixture(t)

	// The edit lands inside the commit window: seamCommit performs the
	// real transaction, then appends to the external tree before the
	// deletion-time re-verify runs.
	prev := seamCommit
	seamCommit = func(fn func(*registry.Registry) error) (*registry.Registry, error) {
		reg, err := registry.MutatePath(regPath, fn)
		if writeErr := os.WriteFile(filepath.Join(dst, "late-edit.txt"), []byte("edit during commit"), 0o600); writeErr != nil {
			t.Errorf("plant late edit: %v", writeErr)
		}
		return reg, err
	}
	t.Cleanup(func() { seamCommit = prev })

	var warnings []string
	var outcome OperationOutcome
	if err := Undo(UndoOptions{
		Entry:     entry,
		WarningFn: func(s string) { warnings = append(warnings, s) },
		Outcome:   &outcome,
	}); err != nil {
		t.Fatalf("Undo: %v", err)
	}

	joined := strings.Join(warnings, "\n")
	if !strings.Contains(joined, "changed during the undo") {
		t.Errorf("warnings = %v, want the drift warning", warnings)
	}
	if !outcome.ExternalRetained {
		t.Error("outcome.ExternalRetained = false despite the retained copy, want true")
	}
	if _, err := os.Lstat(dst); err != nil {
		t.Errorf("external copy removed despite detected drift: %v", err)
	}
	if fi := mustLstat(t, src); fi.Mode()&os.ModeSymlink != 0 {
		t.Error("source still a symlink after undo")
	}
}
