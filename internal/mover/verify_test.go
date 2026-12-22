package mover

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"extmover/internal/registry"
)

// verifyFixtureTree writes the tree the verify tests move and mutate: two
// regular files, a nested file, and a symlink, matching the CLI fixture's
// shape.
func verifyFixtureTree(t *testing.T, root string) {
	t.Helper()
	writeFile(t, filepath.Join(root, "doc.txt"), "hello world")
	writeFile(t, filepath.Join(root, "sub", "nested.txt"), "nested")
	writeFile(t, filepath.Join(root, "run.sh"), "x\n")
	mustSymlink(t, "doc.txt", filepath.Join(root, "alias"))
}

// verifyEntryWithManifest registers a manifest for e that records the
// current state of e.ExternalPath, the way a move does.
func verifyEntryWithManifest(t *testing.T, e *registry.Entry) {
	t.Helper()
	m, err := buildManifest(e.ExternalPath)
	if err != nil {
		t.Fatalf("buildManifest: %v", err)
	}
	if err := persistManifest(e.ID, e.Source, e.ExternalPath, m); err != nil {
		t.Fatalf("persistManifest: %v", err)
	}
}

func TestVerifyEntryCleanCopyPasses(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	root := t.TempDir()
	ext := filepath.Join(root, "external", "item")
	verifyFixtureTree(t, ext)
	e := &registry.Entry{ID: "verify-clean-1", Source: filepath.Join(root, "item"), ExternalPath: ext}
	verifyEntryWithManifest(t, e)

	res, err := VerifyEntry(e)
	if err != nil {
		t.Fatalf("VerifyEntry: %v", err)
	}
	if !res.OK || !res.Verifiable {
		t.Fatalf("clean copy must pass: %+v", res)
	}
	if res.FilesMatched != 3 {
		t.Fatalf("files_matched = %d, want 3", res.FilesMatched)
	}
	if len(res.Changed)+len(res.Missing)+len(res.Unexpected) != 0 {
		t.Fatalf("clean copy reported differences: %+v", res)
	}
	if res.ManifestPath != ManifestPath(e.ID) {
		t.Fatalf("manifest_path = %q", res.ManifestPath)
	}
	if res.ManifestAt == nil {
		t.Fatal("manifest_written_at missing")
	}
}

func TestVerifyEntryDetectsModifiedDeletedAdded(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	root := t.TempDir()
	ext := filepath.Join(root, "external", "item")
	verifyFixtureTree(t, ext)
	e := &registry.Entry{ID: "verify-matrix-1", Source: filepath.Join(root, "item"), ExternalPath: ext}
	verifyEntryWithManifest(t, e)

	t.Run("modified file", func(t *testing.T) {
		// Same size, different bytes: only the SHA-256 can catch this.
		p := filepath.Join(ext, "doc.txt")
		data, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		data[0] ^= 0xFF
		if err := os.WriteFile(p, data, 0o644); err != nil {
			t.Fatal(err)
		}
		res, err := VerifyEntry(e)
		if err != nil {
			t.Fatal(err)
		}
		if res.OK || !res.Verifiable {
			t.Fatalf("modified file must fail: %+v", res)
		}
		if len(res.Changed) != 1 || res.Changed[0].Path != "doc.txt" {
			t.Fatalf("changed = %+v, want doc.txt", res.Changed)
		}
		if len(res.Changed[0].Details) == 0 {
			t.Fatal("changed entry carries no detail")
		}
		// restore
		if err := os.WriteFile(p, []byte("hello world"), 0o644); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("deleted file", func(t *testing.T) {
		if err := os.Remove(filepath.Join(ext, "sub", "nested.txt")); err != nil {
			t.Fatal(err)
		}
		res, err := VerifyEntry(e)
		if err != nil {
			t.Fatal(err)
		}
		if res.OK {
			t.Fatal("deleted file must fail")
		}
		if len(res.Missing) != 1 || res.Missing[0] != filepath.Join("sub", "nested.txt") {
			t.Fatalf("missing = %+v", res.Missing)
		}
		writeFile(t, filepath.Join(ext, "sub", "nested.txt"), "nested")
	})

	t.Run("added file", func(t *testing.T) {
		writeFile(t, filepath.Join(ext, "sneaked.txt"), "extra\n")
		res, err := VerifyEntry(e)
		if err != nil {
			t.Fatal(err)
		}
		if res.OK {
			t.Fatal("added file must fail")
		}
		if len(res.Unexpected) != 1 || res.Unexpected[0] != "sneaked.txt" {
			t.Fatalf("unexpected = %+v", res.Unexpected)
		}
		if err := os.Remove(filepath.Join(ext, "sneaked.txt")); err != nil {
			t.Fatal(err)
		}
	})

	// After undoing every mutation the copy must verify clean again.
	res, err := VerifyEntry(e)
	if err != nil || !res.OK {
		t.Fatalf("restored copy must pass: %+v (%v)", res, err)
	}
}

func TestVerifyEntryPermissionAndSymlinkChanges(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	root := t.TempDir()
	ext := filepath.Join(root, "external", "item")
	verifyFixtureTree(t, ext)
	e := &registry.Entry{ID: "verify-mode-1", Source: filepath.Join(root, "item"), ExternalPath: ext}
	verifyEntryWithManifest(t, e)

	if err := os.Chmod(filepath.Join(ext, "run.sh"), 0o600); err != nil {
		t.Fatal(err)
	}
	res, err := VerifyEntry(e)
	if err != nil {
		t.Fatal(err)
	}
	if res.OK || len(res.Changed) != 1 {
		t.Fatalf("mode loss must fail: %+v", res)
	}

	if err := os.Chmod(filepath.Join(ext, "run.sh"), 0o644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(ext, "alias")
	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}
	mustSymlink(t, "run.sh", link)
	res, err = VerifyEntry(e)
	if err != nil {
		t.Fatal(err)
	}
	if res.OK {
		t.Fatalf("symlink retarget must fail: %+v", res)
	}
	found := false
	for _, d := range res.Changed {
		if d.Path == "alias" {
			found = true
		}
	}
	if !found {
		t.Fatalf("alias retarget not reported: %+v", res.Changed)
	}
}

func TestVerifyEntryNoManifestIsNeverAPass(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	root := t.TempDir()
	ext := filepath.Join(root, "external", "item")
	verifyFixtureTree(t, ext)
	e := &registry.Entry{ID: "verify-nomanifest-1", Source: filepath.Join(root, "item"), ExternalPath: ext}

	res, err := VerifyEntry(e)
	if !errors.Is(err, ErrNoStoredManifest) {
		t.Fatalf("err = %v, want ErrNoStoredManifest", err)
	}
	if res.OK {
		t.Fatal("unverifiable must never report OK")
	}
	if res.Verifiable {
		t.Fatal("unverifiable must report verifiable=false")
	}

	// A malformed manifest file is corruption, not absence.
	if err := os.MkdirAll(ManifestsDir(), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(ManifestPath(e.ID), []byte("{not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := VerifyEntry(e); err == nil || errors.Is(err, ErrNoStoredManifest) {
		t.Fatalf("corrupt manifest must not look like a missing one: %v", err)
	}
}

func TestVerifyEntryExternalMissing(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	root := t.TempDir()
	ext := filepath.Join(root, "external", "item")
	verifyFixtureTree(t, ext)
	e := &registry.Entry{ID: "verify-offline-1", Source: filepath.Join(root, "item"), ExternalPath: ext}
	verifyEntryWithManifest(t, e)

	if err := os.RemoveAll(ext); err != nil {
		t.Fatal(err)
	}
	if _, err := VerifyEntry(e); !errors.Is(err, ErrExternalMissing) {
		t.Fatalf("err = %v, want ErrExternalMissing", err)
	}
}

// TestMovePersistsManifestReadableByVerify covers the whole chain at the
// engine level: a real move persists the copy's manifest, and the returned
// entry verifies clean against it immediately.
func TestMovePersistsManifestReadableByVerify(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	root := t.TempDir()
	src := filepath.Join(root, "source", "item")
	verifyFixtureTree(t, src)
	dst := filepath.Join(root, "TestDisk", "extmover", "item")

	entry, err := Move(MoveOptions{Source: src, Destination: dst, DiskUUID: "V-1", DiskName: "TestDisk"})
	if err != nil {
		t.Fatalf("Move: %v", err)
	}
	if entry.ID == "" {
		t.Fatal("move returned an entry without an ID")
	}
	if _, err := os.Stat(ManifestPath(entry.ID)); err != nil {
		t.Fatalf("move did not persist a manifest: %v", err)
	}

	res, err := VerifyEntry(entry)
	if err != nil {
		t.Fatalf("VerifyEntry: %v", err)
	}
	if !res.OK || res.FilesMatched != 3 {
		t.Fatalf("fresh copy must verify clean: %+v", res)
	}

	// The stored manifest must round-trip its per-node records.
	stored, err := loadStoredManifest(entry.ID)
	if err != nil {
		t.Fatal(err)
	}
	if stored.Source != src || stored.ExternalPath != dst || stored.Version != manifestVersion {
		t.Fatalf("stored manifest identity = %+v", stored)
	}
	live, err := buildManifest(dst)
	if err != nil {
		t.Fatal(err)
	}
	if len(stored.Entries) != len(live) {
		t.Fatalf("stored %d entries, live tree has %d", len(stored.Entries), len(live))
	}
	for p, want := range live {
		got, ok := stored.Entries[p]
		if !ok {
			t.Fatalf("stored manifest lost %q", p)
		}
		if got.Kind != want.Kind || got.SHA256 != want.SHA256 || got.Mode != want.Mode {
			t.Fatalf("stored entry %q = %+v, want %+v", p, got, want)
		}
	}
}

// A failed integrity baseline cannot leave the original deleted or
// a verified-but-untracked destination published.
func TestMoveManifestFailureLeavesOriginalInPlace(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	if err := os.MkdirAll(filepath.Dir(ManifestsDir()), 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, ManifestsDir(), "not a directory")

	root := t.TempDir()
	src := filepath.Join(root, "source", "item")
	writeFile(t, filepath.Join(src, "doc.txt"), "hello world")
	dst := filepath.Join(root, "TestDisk", "extmover", "item")

	entry, err := Move(MoveOptions{Source: src, Destination: dst, DiskUUID: "V-1", DiskName: "TestDisk"})
	if entry != nil || err == nil || !strings.Contains(err.Error(), "persist integrity manifest") {
		t.Fatalf("want integrity baseline failure, got %+v %v", entry, err)
	}
	if b, err := os.ReadFile(filepath.Join(src, "doc.txt")); err != nil || string(b) != "hello world" {
		t.Fatalf("original fixture changed: %q, %v", b, err)
	}
	requireNotExist(t, dst, "destination")
	requireNotExist(t, src+MoveBackupSuffix, "recovery marker")
}

func TestWriteBaselineManifestRecordsCurrentState(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	root := t.TempDir()
	ext := filepath.Join(root, "external", "item")
	writeFile(t, filepath.Join(ext, "doc.txt"), "as it stands")
	e := &registry.Entry{ID: "verify-baseline-1", Source: filepath.Join(root, "item"), ExternalPath: ext}

	stored, err := WriteBaselineManifest(e)
	if err != nil {
		t.Fatalf("WriteBaselineManifest: %v", err)
	}
	if count := countManifestFiles(stored.Entries); count != 1 {
		t.Fatalf("baseline hashed %d files, want 1", count)
	}

	// Baseline over the offline external must refuse.
	missing := &registry.Entry{ID: "verify-baseline-2", Source: filepath.Join(root, "gone"), ExternalPath: filepath.Join(root, "nowhere")}
	if _, err := WriteBaselineManifest(missing); !errors.Is(err, ErrExternalMissing) {
		t.Fatalf("err = %v, want ErrExternalMissing", err)
	}
}

func countManifestFiles(m map[string]manifestEntry) int {
	n := 0
	for _, me := range m {
		if me.Kind == "file" {
			n++
		}
	}
	return n
}

// foreignEntryWithManifest registers a second entry with its own external
// tree and a persisted manifest, so identity tests can copy that manifest
// over another entry's path: a valid, well-formed manifest that simply
// belongs to someone else.
func foreignEntryWithManifest(t *testing.T, root, id string) *registry.Entry {
	t.Helper()
	ext := filepath.Join(root, "external", "foreign-item")
	writeFile(t, filepath.Join(ext, "doc.txt"), "foreign data")
	other := &registry.Entry{ID: id, Source: filepath.Join(root, "foreign-src", "item"), ExternalPath: ext}
	verifyEntryWithManifest(t, other)
	return other
}

// copyForeignManifest moves other's manifest file onto entry's manifest
// path — the stray-file scenario: bytes intact, identity foreign.
func copyForeignManifest(t *testing.T, from, to *registry.Entry) {
	t.Helper()
	if err := os.Rename(ManifestPath(from.ID), ManifestPath(to.ID)); err != nil {
		t.Fatal(err)
	}
}

// TestVerifyEntryRefusesForeignManifestBeforeTraversal is the acceptance
// case: a valid manifest copied from another entry is refused with a typed
// identity error, and the refusal happens before the external copy is
// even stat'd — with the copy gone, identity still wins.
func TestVerifyEntryRefusesForeignManifestBeforeTraversal(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	root := t.TempDir()
	ext := filepath.Join(root, "external", "item")
	verifyFixtureTree(t, ext)
	e := &registry.Entry{ID: "verify-foreign-1", Source: filepath.Join(root, "item"), ExternalPath: ext}
	verifyEntryWithManifest(t, e)
	other := foreignEntryWithManifest(t, root, "verify-foreign-other")
	copyForeignManifest(t, other, e)

	res, err := VerifyEntry(e)
	if !errors.Is(err, ErrManifestIdentity) {
		t.Fatalf("err = %v, want ErrManifestIdentity", err)
	}
	var mm *ManifestIdentityMismatch
	if !errors.As(err, &mm) {
		t.Fatalf("error is %T (%v), want *ManifestIdentityMismatch", err, err)
	}
	if mm.StoredEntryID == mm.LiveEntryID {
		t.Fatalf("mismatch does not name the identity conflict: %+v", mm)
	}
	if res.OK || res.Verifiable {
		t.Fatalf("foreign manifest must never pass: %+v", res)
	}
	var drift *DriftError
	if errors.As(err, &drift) {
		t.Fatal("identity mismatch must be distinguishable from drift")
	}
	if errors.Is(err, ErrNoStoredManifest) {
		t.Fatal("identity mismatch must be distinguishable from a missing manifest")
	}

	// The refusal precedes any external traversal: with the copy gone, the
	// identity error still wins over ErrExternalMissing.
	if err := os.RemoveAll(ext); err != nil {
		t.Fatal(err)
	}
	if _, err := VerifyEntry(e); !errors.Is(err, ErrManifestIdentity) {
		t.Fatalf("err = %v after external removal, want ErrManifestIdentity (refusal must precede traversal)", err)
	}
}

// TestVerifyEntryIdentityFieldMatrix covers each identity field singly: a
// manifest that agrees on the copy but disagrees on entry id, source, or
// external path is refused; the untouched manifest still verifies clean,
// so the contract adds refusals without false ones.
func TestVerifyEntryIdentityFieldMatrix(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	root := t.TempDir()
	ext := filepath.Join(root, "external", "item")
	verifyFixtureTree(t, ext)
	e := &registry.Entry{ID: "verify-ident-1", Source: filepath.Join(root, "item"), ExternalPath: ext}
	verifyEntryWithManifest(t, e)

	pristine, err := os.ReadFile(ManifestPath(e.ID))
	if err != nil {
		t.Fatal(err)
	}
	// rewriteIdentity loads the entry's manifest, replaces one identity
	// field, and writes the result back under the entry's own manifest
	// path — persistStoredManifest cannot do this, since it names the
	// file after stored.EntryID, and a file whose contents disagree with
	// its name is exactly the tampered state under test.
	rewriteIdentity := func(mutate func(*StoredManifest)) {
		t.Helper()
		stored, err := loadStoredManifest(e.ID)
		if err != nil {
			t.Fatal(err)
		}
		mutate(&stored)
		data, err := json.MarshalIndent(stored, "", "  ")
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(ManifestPath(e.ID), data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	reset := func() {
		t.Helper()
		if err := os.WriteFile(ManifestPath(e.ID), pristine, 0o644); err != nil {
			t.Fatal(err)
		}
	}

	t.Run("entry id", func(t *testing.T) {
		rewriteIdentity(func(s *StoredManifest) { s.EntryID = "verify-ident-other" })
		defer reset()
		_, err := VerifyEntry(e)
		if !errors.Is(err, ErrManifestIdentity) {
			t.Fatalf("err = %v, want ErrManifestIdentity", err)
		}
	})

	t.Run("source", func(t *testing.T) {
		rewriteIdentity(func(s *StoredManifest) { s.Source = filepath.Join(root, "somewhere", "else") })
		defer reset()
		_, err := VerifyEntry(e)
		if !errors.Is(err, ErrManifestIdentity) {
			t.Fatalf("err = %v, want ErrManifestIdentity", err)
		}
	})

	t.Run("external path", func(t *testing.T) {
		rewriteIdentity(func(s *StoredManifest) { s.ExternalPath = filepath.Join(root, "external", "other-copy") })
		defer reset()
		_, err := VerifyEntry(e)
		if !errors.Is(err, ErrManifestIdentity) {
			t.Fatalf("err = %v, want ErrManifestIdentity", err)
		}
	})

	reset()
	res, err := VerifyEntry(e)
	if err != nil || !res.OK {
		t.Fatalf("pristine manifest must still verify clean: %+v (%v)", res, err)
	}
}

// TestVerifyEntryIdentityLexicalAliasesAndCase pins the normalization:
// a differently spelled but lexically identical path is the same identity
// and verifies clean, while a case difference stays a mismatch — the
// contract never folds case or resolves symlinks to equate distinct files.
func TestVerifyEntryIdentityLexicalAliasesAndCase(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	root := t.TempDir()
	ext := filepath.Join(root, "external", "item")
	verifyFixtureTree(t, ext)
	e := &registry.Entry{ID: "verify-lexical-1", Source: filepath.Join(root, "item"), ExternalPath: ext}
	verifyEntryWithManifest(t, e)

	t.Run("lexical aliases pass", func(t *testing.T) {
		stored, err := loadStoredManifest(e.ID)
		if err != nil {
			t.Fatal(err)
		}
		stored.Source = e.Source + "/"
		stored.ExternalPath = filepath.Dir(ext) + "//" + filepath.Base(ext)
		if err := persistStoredManifest(stored); err != nil {
			t.Fatal(err)
		}
		res, err := VerifyEntry(e)
		if err != nil || !res.OK {
			t.Fatalf("lexical aliases must not be a mismatch: %+v (%v)", res, err)
		}
	})

	t.Run("case difference stays distinct", func(t *testing.T) {
		stored, err := loadStoredManifest(e.ID)
		if err != nil {
			t.Fatal(err)
		}
		stored.Source = filepath.Join(filepath.Dir(e.Source), "Item")
		if err := persistStoredManifest(stored); err != nil {
			t.Fatal(err)
		}
		if _, err := VerifyEntry(e); !errors.Is(err, ErrManifestIdentity) {
			t.Fatalf("err = %v, want ErrManifestIdentity (case must not fold)", err)
		}
	})
}
