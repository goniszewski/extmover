package mover

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"extmover/internal/registry"
)

// moveIntoTestVolume moves a fresh fidelity fixture from home/src/<name>
// to the synthetic external volume home/Volumes/TestDisk/<name> and
// returns the registered entry. HOME must already be pinned by the caller
// so the stored manifest lands in the disposable registry dir.
func moveIntoTestVolume(t *testing.T, home, name string) *registry.Entry {
	t.Helper()
	fx := makeFidelityFixture(t, filepath.Join(home, "src", name))
	dst := filepath.Join(home, "Volumes", "TestDisk", name)
	entry, err := Move(MoveOptions{Source: fx.root, Destination: dst})
	if err != nil {
		t.Fatalf("Move %s: %v", name, err)
	}
	return entry
}

// flipFirstByte corrupts one byte of the file at path without changing its
// size — the drift only a content hash can catch.
func flipFirstByte(t *testing.T, path string) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	data[0] ^= 0xFF
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestCheckExternalDriftCleanCopy(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	entry := moveIntoTestVolume(t, home, "item")

	drifted, summary, err := CheckExternalDrift(entry)
	if err != nil {
		t.Fatalf("CheckExternalDrift on a clean copy: %v", err)
	}
	if drifted {
		t.Errorf("drifted = true on an unmodified external copy (summary %q)", summary)
	}
	if summary != "" {
		t.Errorf("summary = %q on a clean copy, want empty", summary)
	}
}

// TestCheckExternalDriftDetectsSameSizeContentChange is the acceptance
// case: a same-size byte flip on the external copy — invisible to any
// size or mtime check — must be reported as drift.
func TestCheckExternalDriftDetectsSameSizeContentChange(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	entry := moveIntoTestVolume(t, home, "item")

	flipFirstByte(t, filepath.Join(entry.ExternalPath, "doc.txt"))

	drifted, summary, err := CheckExternalDrift(entry)
	if err != nil {
		t.Fatalf("CheckExternalDrift: %v", err)
	}
	if !drifted {
		t.Fatal("drifted = false despite a corrupted external file")
	}
	for _, want := range []string{"1 changed, 0 missing, 0 unexpected", "changed: doc.txt"} {
		if !strings.Contains(summary, want) {
			t.Errorf("summary %q does not contain %q", summary, want)
		}
	}
}

func TestCheckExternalDriftDetectsMissingAndUnexpected(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	entry := moveIntoTestVolume(t, home, "item")

	if err := os.Remove(filepath.Join(entry.ExternalPath, "sub", "nested.txt")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(entry.ExternalPath, "extra.txt"), []byte("new\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	drifted, summary, err := CheckExternalDrift(entry)
	if err != nil {
		t.Fatalf("CheckExternalDrift: %v", err)
	}
	if !drifted {
		t.Fatal("drifted = false despite a deleted and an added file")
	}
	for _, want := range []string{"0 changed, 1 missing, 1 unexpected", "missing: sub/nested.txt", "unexpected: extra.txt"} {
		if !strings.Contains(summary, want) {
			t.Errorf("summary %q does not contain %q", summary, want)
		}
	}
}

// TestCheckExternalDriftNoStoredManifest asserts the fail-closed-but-honest
// contract: an entry with no baseline (pre-manifest move, import) cannot
// drift — the absence of a baseline is reported as ErrNoStoredManifest,
// never as drift.
func TestCheckExternalDriftNoStoredManifest(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	entry := moveIntoTestVolume(t, home, "item")

	if err := os.Remove(ManifestPath(entry.ID)); err != nil {
		t.Fatal(err)
	}

	drifted, _, err := CheckExternalDrift(entry)
	if !errors.Is(err, ErrNoStoredManifest) {
		t.Fatalf("err = %v, want ErrNoStoredManifest", err)
	}
	if drifted {
		t.Error("drifted = true with no stored manifest; absence of a baseline is not drift")
	}
}

// TestCheckExternalDriftForeignManifest asserts that a manifest copied from
// another entry is refused as an identity mismatch before any comparison —
// it is a baseline-integrity failure, not content drift.
func TestCheckExternalDriftForeignManifest(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	entryA := moveIntoTestVolume(t, home, "a")
	entryB := moveIntoTestVolume(t, home, "b")

	foreign, err := os.ReadFile(ManifestPath(entryA.ID))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(ManifestPath(entryB.ID), foreign, 0o644); err != nil {
		t.Fatal(err)
	}

	drifted, _, err := CheckExternalDrift(entryB)
	if !errors.Is(err, ErrManifestIdentity) {
		t.Fatalf("err = %v, want ErrManifestIdentity", err)
	}
	var mismatch *ManifestIdentityMismatch
	if !errors.As(err, &mismatch) {
		t.Fatalf("err is %T, want *ManifestIdentityMismatch", err)
	}
	if mismatch.LiveEntryID != entryB.ID || mismatch.StoredEntryID != entryA.ID {
		t.Errorf("mismatch ids: live %q stored %q, want live %q stored %q",
			mismatch.LiveEntryID, mismatch.StoredEntryID, entryB.ID, entryA.ID)
	}
	if drifted {
		t.Error("drifted = true on a foreign manifest; an unperformed comparison is not drift")
	}
}

func TestCheckExternalDriftExternalMissing(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	entry := moveIntoTestVolume(t, home, "item")

	if err := os.RemoveAll(entry.ExternalPath); err != nil {
		t.Fatal(err)
	}

	drifted, _, err := CheckExternalDrift(entry)
	if !errors.Is(err, ErrExternalMissing) {
		t.Fatalf("err = %v, want ErrExternalMissing", err)
	}
	if drifted {
		t.Error("drifted = true with the external copy gone")
	}
}

// TestCheckExternalDriftIsReadOnly proves the check mutates nothing: the
// external tree and the stored manifest file are byte-identical before and
// after a drifted check.
func TestCheckExternalDriftIsReadOnly(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	entry := moveIntoTestVolume(t, home, "item")

	flipFirstByte(t, filepath.Join(entry.ExternalPath, "doc.txt"))

	externalBefore, err := buildManifest(entry.ExternalPath)
	if err != nil {
		t.Fatal(err)
	}
	manifestBefore, err := os.ReadFile(ManifestPath(entry.ID))
	if err != nil {
		t.Fatal(err)
	}

	drifted, _, err := CheckExternalDrift(entry)
	if err != nil {
		t.Fatalf("CheckExternalDrift: %v", err)
	}
	if !drifted {
		t.Fatal("drifted = false despite the corrupted copy")
	}

	externalAfter, err := buildManifest(entry.ExternalPath)
	if err != nil {
		t.Fatal(err)
	}
	if diffs := compareManifests(externalBefore, externalAfter); len(diffs) > 0 {
		t.Errorf("external copy modified by the read-only check: %v", diffs)
	}
	manifestAfter, err := os.ReadFile(ManifestPath(entry.ID))
	if err != nil {
		t.Fatal(err)
	}
	if string(manifestBefore) != string(manifestAfter) {
		t.Error("stored manifest modified by the read-only check")
	}
}
