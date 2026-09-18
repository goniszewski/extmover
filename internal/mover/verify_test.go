package mover

import (
	"errors"
	"os"
	"path/filepath"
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

// TestMoveManifestFailureIsOnlyAWarning pins the policy that an unwritable
// manifest never fails an otherwise good move: the data is moved and
// registered; verify just has nothing to compare against.
func TestMoveManifestFailureIsOnlyAWarning(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	// Registry dir unwritable -> persistManifest fails.
	if err := os.MkdirAll(ManifestsDir(), 0o755); err != nil {
		t.Fatal(err)
	}
	denyWrites(t, ManifestsDir())

	root := t.TempDir()
	src := filepath.Join(root, "source", "item")
	writeFile(t, filepath.Join(src, "doc.txt"), "hello world")
	dst := filepath.Join(root, "TestDisk", "extmover", "item")

	entry, err := Move(MoveOptions{Source: src, Destination: dst, DiskUUID: "V-1", DiskName: "TestDisk"})
	if err != nil {
		t.Fatalf("Move must succeed despite manifest failure: %v", err)
	}
	if _, err := VerifyEntry(entry); !errors.Is(err, ErrNoStoredManifest) {
		t.Fatalf("entry without manifest must be unverifiable, got %v", err)
	}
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
