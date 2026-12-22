package mover

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"extmover/internal/registry"
)

// captureStderr runs fn with os.Stderr redirected into a pipe and returns
// everything written, so tests can count the warning lines the engine
// prints on the warn-and-continue manifest paths.
func captureStderr(t *testing.T, fn func()) string {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	orig := os.Stderr
	os.Stderr = w
	done := make(chan string, 1)
	go func() {
		data, _ := io.ReadAll(r)
		done <- string(data)
	}()
	fn()
	os.Stderr = orig
	w.Close()
	return <-done
}

// driftExternal applies the shift's drift scenario to the external copy:
// one same-size content change (only the SHA-256 can catch it) and one
// deleted file.
func driftExternal(t *testing.T, ext string) {
	t.Helper()
	p := filepath.Join(ext, "doc.txt")
	data, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	data[0] ^= 0xFF
	if err := os.WriteFile(p, data, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(ext, "sub", "nested.txt")); err != nil {
		t.Fatal(err)
	}
}

// assertDriftError checks err is the typed drift refusal naming the source
// and both halves of the accept path with the real source path.
func assertDriftError(t *testing.T, err error, src string) *DriftError {
	t.Helper()
	if err == nil {
		t.Fatal("operation succeeded despite manifest drift")
	}
	var de *DriftError
	if !errors.As(err, &de) {
		t.Fatalf("error is %T (%v), want *DriftError", err, err)
	}
	for _, want := range []string{
		"extmover verify " + src,
		"extmover verify " + src + " --baseline",
		"1 changed, 1 missing, 0 unexpected",
		"changed: doc.txt",
		"missing: " + filepath.Join("sub", "nested.txt"),
	} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("drift error %q does not contain %q", err.Error(), want)
		}
	}
	return de
}

// TestRestoreRefusesManifestDrift is the acceptance case: after a verified
// move, a same-size byte flip plus a deleted file on the external copy make
// Restore refuse before anything is written — the source stays the symlink,
// the external tree is byte-identical to its pre-restore state, and no
// staging sibling is left behind.
func TestRestoreRefusesManifestDrift(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	fx := makeFidelityFixture(t, filepath.Join(home, "src", "item"))
	dst := filepath.Join(home, "Volumes", "TestDisk", "item")
	entry, err := Move(MoveOptions{Source: fx.root, Destination: dst})
	if err != nil {
		t.Fatalf("Move: %v", err)
	}

	driftExternal(t, dst)
	externalBefore, err := buildManifest(dst)
	if err != nil {
		t.Fatalf("manifest external before restore: %v", err)
	}

	err = Restore(RestoreOptions{Entry: entry})
	de := assertDriftError(t, err, entry.Source)

	if got := linkTarget(t, fx.root); got != dst {
		t.Fatalf("source symlink rewritten by refused restore: %q", got)
	}
	externalNow, err := buildManifest(dst)
	if err != nil {
		t.Fatalf("manifest external after refusal: %v", err)
	}
	if diffs := compareManifests(externalBefore, externalNow); len(diffs) > 0 {
		t.Fatalf("external copy modified by refused restore: %v", diffs)
	}
	requireNotExist(t, fx.root+RestoreTmpSuffix, "restore staging copy")
	if de.Operation != "restore" {
		t.Fatalf("DriftError operation = %q, want restore", de.Operation)
	}
}

// TestRestoreDriftAcceptPathReBaselines runs the documented accept path:
// after a refused restore, accepting the current external state as the new
// baseline (what `verify --baseline` does) lets the same restore succeed.
func TestRestoreDriftAcceptPathReBaselines(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	fx := makeFidelityFixture(t, filepath.Join(home, "src", "item"))
	dst := filepath.Join(home, "Volumes", "TestDisk", "item")
	entry, err := Move(MoveOptions{Source: fx.root, Destination: dst})
	if err != nil {
		t.Fatalf("Move: %v", err)
	}

	driftExternal(t, dst)
	if err := Restore(RestoreOptions{Entry: entry}); err == nil {
		t.Fatal("restore must refuse the drifted external copy")
	}

	if _, err := WriteBaselineManifest(entry); err != nil {
		t.Fatalf("WriteBaselineManifest (the verify --baseline path): %v", err)
	}
	if err := Restore(RestoreOptions{Entry: entry}); err != nil {
		t.Fatalf("restore after re-baseline: %v", err)
	}
	if fi := mustLstat(t, fx.root); fi.Mode()&os.ModeSymlink != 0 || !fi.IsDir() {
		t.Fatalf("restored source is %v, want a real directory", fi.Mode())
	}
	requireNotExist(t, dst, "external copy (KeepCopy=false)")
}

// TestUndoRefusesManifestDrift mirrors the restore case for undo: the
// refusal leaves the symlink, the external tree, the staging path and the
// registry file byte-identical.
func TestUndoRefusesManifestDrift(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	regPath := filepath.Join(home, "registry.json")
	swapCommit(t, regPath)

	fx := makeFidelityFixture(t, filepath.Join(home, "src", "item"))
	dst := filepath.Join(home, "Volumes", "TestDisk", "item")
	entry, err := Move(MoveOptions{Source: fx.root, Destination: dst})
	if err != nil {
		t.Fatalf("Move: %v", err)
	}
	seedRegistry(t, regPath, entry)

	driftExternal(t, dst)
	externalBefore, err := buildManifest(dst)
	if err != nil {
		t.Fatalf("manifest external before undo: %v", err)
	}
	regBefore, err := os.ReadFile(regPath)
	if err != nil {
		t.Fatal(err)
	}

	err = Undo(UndoOptions{Entry: entry})
	de := assertDriftError(t, err, entry.Source)
	if de.Operation != "undo" {
		t.Fatalf("DriftError operation = %q, want undo", de.Operation)
	}

	if got := linkTarget(t, fx.root); got != dst {
		t.Fatalf("source symlink rewritten by refused undo: %q", got)
	}
	externalNow, err := buildManifest(dst)
	if err != nil {
		t.Fatalf("manifest external after refusal: %v", err)
	}
	if diffs := compareManifests(externalBefore, externalNow); len(diffs) > 0 {
		t.Fatalf("external copy modified by refused undo: %v", diffs)
	}
	requireNotExist(t, fx.root+undoTempSuffix, "undo staging copy")
	regAfter, err := os.ReadFile(regPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(regBefore) != string(regAfter) {
		t.Error("registry changed despite drift refusal")
	}
}

// TestUndoDriftAcceptPathReBaselines proves the accept path applies to undo
// too: after `verify --baseline` accepts the drifted external state, the
// undo carries that state home and untracks the entry.
func TestUndoDriftAcceptPathReBaselines(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	regPath := filepath.Join(home, "registry.json")
	swapCommit(t, regPath)

	fx := makeFidelityFixture(t, filepath.Join(home, "src", "item"))
	dst := filepath.Join(home, "Volumes", "TestDisk", "item")
	entry, err := Move(MoveOptions{Source: fx.root, Destination: dst})
	if err != nil {
		t.Fatalf("Move: %v", err)
	}
	seedRegistry(t, regPath, entry)

	driftExternal(t, dst)
	if err := Undo(UndoOptions{Entry: entry}); err == nil {
		t.Fatal("undo must refuse the drifted external copy")
	}

	if _, err := WriteBaselineManifest(entry); err != nil {
		t.Fatalf("WriteBaselineManifest (the verify --baseline path): %v", err)
	}
	if err := Undo(UndoOptions{Entry: entry}); err != nil {
		t.Fatalf("undo after re-baseline: %v", err)
	}
	requireNotExist(t, dst, "external copy")
	if fi := mustLstat(t, fx.root); fi.Mode()&os.ModeSymlink != 0 || !fi.IsDir() {
		t.Fatalf("restored source is %v, want a real directory", fi.Mode())
	}
	onDisk, err := registry.MutatePath(regPath, func(*registry.Registry) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	if len(onDisk.Entries) != 0 {
		t.Fatalf("undo did not untrack the entry: %+v", onDisk.Entries)
	}
}

// TestRestoreNoStoredManifestWarnsAndProceeds pins the pre-F08 compat
// behaviour: an entry with no stored manifest restores exactly as before,
// with exactly one stderr warning line naming the missing manifest.
func TestRestoreNoStoredManifestWarnsAndProceeds(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	fx := makeFidelityFixture(t, filepath.Join(home, "src", "item"))
	dst := filepath.Join(home, "Volumes", "TestDisk", "item")
	entry, err := Move(MoveOptions{Source: fx.root, Destination: dst})
	if err != nil {
		t.Fatalf("Move: %v", err)
	}
	if err := os.Remove(ManifestPath(entry.ID)); err != nil {
		t.Fatal(err)
	}

	var restoreErr error
	stderr := captureStderr(t, func() {
		restoreErr = Restore(RestoreOptions{Entry: entry})
	})
	if restoreErr != nil {
		t.Fatalf("restore without stored manifest must proceed: %v", restoreErr)
	}
	if fi := mustLstat(t, fx.root); fi.Mode()&os.ModeSymlink != 0 {
		t.Fatal("source still a symlink after restore")
	}
	requireNotExist(t, dst, "external copy")

	lines := strings.Split(strings.TrimRight(stderr, "\n"), "\n")
	if len(lines) != 1 {
		t.Fatalf("want exactly one warning line, got %d: %q", len(lines), stderr)
	}
	for _, want := range []string{"warning", "no stored manifest", ManifestPath(entry.ID)} {
		if !strings.Contains(lines[0], want) {
			t.Errorf("warning line %q does not mention %q", lines[0], want)
		}
	}
}

// TestUndoNoStoredManifestWarnsAndProceeds is the undo twin of the
// pre-F08 compat case.
func TestUndoNoStoredManifestWarnsAndProceeds(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	regPath := filepath.Join(home, "registry.json")
	swapCommit(t, regPath)

	fx := makeFidelityFixture(t, filepath.Join(home, "src", "item"))
	dst := filepath.Join(home, "Volumes", "TestDisk", "item")
	entry, err := Move(MoveOptions{Source: fx.root, Destination: dst})
	if err != nil {
		t.Fatalf("Move: %v", err)
	}
	seedRegistry(t, regPath, entry)
	if err := os.Remove(ManifestPath(entry.ID)); err != nil {
		t.Fatal(err)
	}

	var undoErr error
	stderr := captureStderr(t, func() {
		undoErr = Undo(UndoOptions{Entry: entry})
	})
	if undoErr != nil {
		t.Fatalf("undo without stored manifest must proceed: %v", undoErr)
	}
	requireNotExist(t, dst, "external copy")

	lines := strings.Split(strings.TrimRight(stderr, "\n"), "\n")
	if len(lines) != 1 {
		t.Fatalf("want exactly one warning line, got %d: %q", len(lines), stderr)
	}
	if !strings.Contains(lines[0], "no stored manifest") {
		t.Errorf("warning line %q does not name the missing manifest", lines[0])
	}
}

// TestRestoreRefusesForeignManifest: a valid manifest belonging to another
// entry, copied over this entry's manifest path, must refuse restore as a
// typed identity mismatch — and the refusal leaves the symlink, the
// external copy, the staging path, and the manifest file itself untouched
// (no rewriting, no auto-baselining).
func TestRestoreRefusesForeignManifest(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	home := t.TempDir()
	t.Setenv("HOME", home)
	fx := makeFidelityFixture(t, filepath.Join(home, "src", "item"))
	dst := filepath.Join(home, "Volumes", "TestDisk", "item")
	entry, err := Move(MoveOptions{Source: fx.root, Destination: dst})
	if err != nil {
		t.Fatalf("Move: %v", err)
	}
	other := foreignEntryWithManifest(t, home, "restore-foreign-other")
	copyForeignManifest(t, other, entry)

	externalBefore, err := buildManifest(dst)
	if err != nil {
		t.Fatalf("manifest external before restore: %v", err)
	}
	manifestBefore, err := os.ReadFile(ManifestPath(entry.ID))
	if err != nil {
		t.Fatal(err)
	}

	err = Restore(RestoreOptions{Entry: entry})
	if !errors.Is(err, ErrManifestIdentity) {
		t.Fatalf("err = %v, want ErrManifestIdentity", err)
	}
	if _, ok := err.(*ManifestIdentityMismatch); !ok {
		t.Fatalf("error is %T (%v), want *ManifestIdentityMismatch", err, err)
	}

	if got := linkTarget(t, fx.root); got != dst {
		t.Fatalf("source symlink rewritten by refused restore: %q", got)
	}
	externalNow, err := buildManifest(dst)
	if err != nil {
		t.Fatalf("manifest external after refusal: %v", err)
	}
	if diffs := compareManifests(externalBefore, externalNow); len(diffs) > 0 {
		t.Fatalf("external copy modified by refused restore: %v", diffs)
	}
	requireNotExist(t, fx.root+RestoreTmpSuffix, "restore staging copy")
	manifestNow, err := os.ReadFile(ManifestPath(entry.ID))
	if err != nil {
		t.Fatal(err)
	}
	if string(manifestBefore) != string(manifestNow) {
		t.Error("manifest file rewritten by refused restore")
	}
}
