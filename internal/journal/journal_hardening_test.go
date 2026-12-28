package journal

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"extmover/internal/registry"
)

// TestAppendRefusesSymlinkedJournalPath pins the substitution refusal at
// the journal file itself: an append must never follow a symlinked
// journal path, and the refusal must leave the link and its target
// byte-identical.
func TestAppendRefusesSymlinkedJournalPath(t *testing.T) {
	root := t.TempDir()
	victim := filepath.Join(root, "victim.jsonl")
	if err := os.WriteFile(victim, []byte("sentinel\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "journal.jsonl")
	if err := os.Symlink(victim, link); err != nil {
		t.Fatal(err)
	}

	err := appendRec(link, testRecord(Move, "/Users/demo/a"))
	if !errors.Is(err, registry.ErrPathSubstituted) {
		t.Fatalf("error = %v, want registry.ErrPathSubstituted", err)
	}
	if b, err := os.ReadFile(victim); err != nil || string(b) != "sentinel\n" {
		t.Fatalf("symlink target modified despite refusal: %q %v", b, err)
	}
	fi, err := os.Lstat(link)
	if err != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("planted symlink replaced despite refusal: %v %v", fi, err)
	}
	if target, err := os.Readlink(link); err != nil || target != victim {
		t.Fatalf("symlink retargeted despite refusal: %q %v", target, err)
	}
	// No lock file may be created through the substituted path either.
	if _, err := os.Lstat(link + ".lock"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("lock file created despite refusal: %v", err)
	}
}

// TestAppendRefusesSymlinkedParentDir pins the substitution refusal at
// the parent directory: an append into a symlinked directory must refuse
// before creating the lock file or touching anything behind the link.
func TestAppendRefusesSymlinkedParentDir(t *testing.T) {
	root := t.TempDir()
	realDir := filepath.Join(root, "real")
	if err := os.MkdirAll(realDir, 0o700); err != nil {
		t.Fatal(err)
	}
	victim := filepath.Join(realDir, "journal.jsonl")
	if err := os.WriteFile(victim, []byte("sentinel\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	linkDir := filepath.Join(root, "linkdir")
	if err := os.Symlink(realDir, linkDir); err != nil {
		t.Fatal(err)
	}

	err := appendRec(filepath.Join(linkDir, "journal.jsonl"), testRecord(Move, "/Users/demo/a"))
	if !errors.Is(err, registry.ErrPathSubstituted) {
		t.Fatalf("error = %v, want registry.ErrPathSubstituted", err)
	}
	if b, err := os.ReadFile(victim); err != nil || string(b) != "sentinel\n" {
		t.Fatalf("file behind the symlinked parent modified despite refusal: %q %v", b, err)
	}
	entries, err := os.ReadDir(realDir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if e.Name() != "journal.jsonl" {
			t.Fatalf("unexpected file created behind the symlinked parent: %s", e.Name())
		}
	}
	if fi, err := os.Lstat(linkDir); err != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("planted parent symlink replaced despite refusal: %v %v", fi, err)
	}
}

// TestAppendAcceptsNormalLayout is the positive control: a plain
// directory with a real (or missing) journal file keeps appending, and a
// second append to the now-existing file still works — the post-create
// parent sync must not break the steady state.
func TestAppendAcceptsNormalLayout(t *testing.T) {
	path := filepath.Join(t.TempDir(), "journal.jsonl")
	if err := appendRec(path, testRecord(Move, "/Users/demo/a")); err != nil {
		t.Fatalf("first append (creates the file): %v", err)
	}
	if err := appendRec(path, testRecord(Restore, "/Users/demo/a")); err != nil {
		t.Fatalf("second append (existing file): %v", err)
	}
	got, err := loadPath(path)
	if err != nil || len(got) != 2 {
		t.Fatalf("loadPath = %v, %v; want 2 records", got, err)
	}
}

// TestAppendRefusesSymlinkedLockSidecar pins the substitution refusal at
// the lock sidecar: a pre-planted symlinked journal.jsonl.lock must not
// redirect the flock onto an arbitrary file. Previously the sidecar was
// opened without O_NOFOLLOW, so the lock landed on the symlink target.
func TestAppendRefusesSymlinkedLockSidecar(t *testing.T) {
	root := t.TempDir()
	victim := filepath.Join(root, "victim")
	if err := os.WriteFile(victim, []byte("sentinel\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	journal := filepath.Join(root, "journal.jsonl")
	if err := os.Symlink(victim, journal+".lock"); err != nil {
		t.Fatal(err)
	}

	err := appendRec(journal, testRecord(Move, "/Users/demo/a"))
	if !errors.Is(err, registry.ErrPathSubstituted) {
		t.Fatalf("error = %v, want registry.ErrPathSubstituted", err)
	}
	if b, err := os.ReadFile(victim); err != nil || string(b) != "sentinel\n" {
		t.Fatalf("lock target modified despite refusal: %q %v", b, err)
	}
	// The journal itself must not have been written either.
	if _, err := os.Lstat(journal); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("journal written despite the lock refusal: %v", err)
	}
	if target, err := os.Readlink(journal + ".lock"); err != nil || target != victim {
		t.Fatalf("planted lock symlink replaced despite refusal: %q %v", target, err)
	}
}
