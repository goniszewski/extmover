package ui

import (
	"os"
	"path/filepath"
	"testing"

	"extmover/internal/registry"
	"extmover/internal/scanner"
)

// The TUI import must record the same read model as the CLI import: the
// external path's measured logical size, not zero. These tests drive the
// import confirm path with fake candidates of known size and assert the
// persisted entry's SizeBytes.

// confirmImport drives the select step's enter key on a model holding the
// given candidates (all checked) and returns the resulting completion
// message.
func confirmImport(t *testing.T, candidates []scanner.Candidate) importCompleteMsg {
	t.Helper()
	m := newImportModel(nil, nil)
	m.step = importStepSelect
	m.candidates = candidates
	m.checked = make([]bool, len(candidates))
	for i := range m.checked {
		m.checked[i] = true
	}
	_, cmd := m.update(enterKey())
	if cmd == nil {
		t.Fatal("enter on the import select step must produce a completion command")
	}
	msg, ok := cmd().(importCompleteMsg)
	if !ok {
		t.Fatalf("import confirm produced %T, want importCompleteMsg", cmd())
	}
	return msg
}

func TestTUIImportRecordsMeasuredSize(t *testing.T) {
	inTempHome(t)

	// A fake external tree of known logical size: two regular files.
	extRoot := t.TempDir()
	extDir := filepath.Join(extRoot, "extmover", "Photos")
	if err := os.MkdirAll(extDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(extDir, "a.raw"), []byte("12345"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(extDir, "b.raw"), []byte("1234567"), 0o644); err != nil {
		t.Fatal(err)
	}
	const wantSize = int64(5 + 7)

	// The candidate's source is a symlink at the external tree, as the
	// scanner would report it; nothing here touches a real volume.
	src := filepath.Join(t.TempDir(), "Photos")
	if err := os.Symlink(extDir, src); err != nil {
		t.Fatal(err)
	}
	candidate := scanner.Candidate{
		Source:       src,
		ExternalPath: extDir,
		DiskUUID:     "V-IMPORT-FIXTURE",
		DiskName:     "fixture-disk",
	}

	msg := confirmImport(t, []scanner.Candidate{candidate})
	if len(msg.entries) != 1 {
		t.Fatalf("import produced %d entries, want 1", len(msg.entries))
	}
	if got := msg.entries[0].SizeBytes; got != wantSize {
		t.Fatalf("entry SizeBytes = %d, want measured %d", got, wantSize)
	}

	// The completion persists through the App; the stored entry must keep
	// the measured size so the list renders it instead of 0B.
	a := newTestApp()
	a.Update(msg)
	reg, err := registry.Load()
	if err != nil {
		t.Fatal(err)
	}
	e := reg.FindBySource(src)
	if e == nil {
		t.Fatalf("imported entry not persisted: %+v", reg.Entries)
	}
	if e.SizeBytes != wantSize {
		t.Fatalf("persisted SizeBytes = %d, want %d", e.SizeBytes, wantSize)
	}
	if !e.Imported {
		t.Fatal("persisted entry must keep the Imported flag")
	}
}

// TestTUIImportSingleFileSize covers the non-directory external path: a
// single regular file measures as its own size.
func TestTUIImportSingleFileSize(t *testing.T) {
	inTempHome(t)

	extFile := filepath.Join(t.TempDir(), "movie.mov")
	payload := []byte("0123456789abcdef") // 16 bytes
	if err := os.WriteFile(extFile, payload, 0o644); err != nil {
		t.Fatal(err)
	}
	src := filepath.Join(t.TempDir(), "movie.mov")
	if err := os.Symlink(extFile, src); err != nil {
		t.Fatal(err)
	}

	msg := confirmImport(t, []scanner.Candidate{{
		Source:       src,
		ExternalPath: extFile,
		DiskUUID:     "V-IMPORT-FIXTURE",
		DiskName:     "fixture-disk",
	}})
	if len(msg.entries) != 1 {
		t.Fatalf("import produced %d entries, want 1", len(msg.entries))
	}
	if got := msg.entries[0].SizeBytes; got != int64(len(payload)) {
		t.Fatalf("entry SizeBytes = %d, want %d", got, len(payload))
	}
}
