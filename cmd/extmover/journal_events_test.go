package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"extmover/internal/contract"
	"extmover/internal/disks"
	"extmover/internal/journal"
	"extmover/internal/registry"
)

func loadJournal(t *testing.T) []journal.Record {
	t.Helper()
	recs, err := journal.Load()
	if err != nil {
		t.Fatalf("journal.Load: %v", err)
	}
	return recs
}

func expectEvents(t *testing.T, got []journal.Record, want ...string) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("journal has %d records (%+v), want %d events %v", len(got), got, len(want), want)
	}
	for i := range want {
		if got[i].Event != want[i] {
			t.Fatalf("record %d event = %q, want %q (all: %+v)", i, got[i].Event, want[i], got)
		}
	}
}

// TestMoveAppendsExactlyOneRecord pins one-record-per-move and the record's
// fields, then the negative side: a refused move records nothing.
func TestMoveAppendsExactlyOneRecord(t *testing.T) {
	pinClock(t)
	inTempHome(t)
	root := t.TempDir()
	src, volMount, dst := moveFixture(t, root)
	pinVolumes(t, []disks.Volume{{UUID: "V-1", Name: "TestDisk", MountPoint: volMount}})

	var buf bytes.Buffer
	if code := runMove(&buf, []string{src, "--to", "TestDisk", "--json"}); code != 0 {
		t.Fatalf("move exit = %d; output:\n%s", code, buf.String())
	}

	recs := loadJournal(t)
	expectEvents(t, recs, journal.Move)
	reg, err := registry.Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(reg.Entries) != 1 {
		t.Fatalf("registry = %+v", reg.Entries)
	}
	e := reg.Entries[0]
	if recs[0].EntryID != e.ID || recs[0].Source != e.Source || recs[0].ExternalPath != e.ExternalPath {
		t.Fatalf("move record = %+v, want id/source/dest of %+v", recs[0], e)
	}
	if recs[0].Source != src || recs[0].ExternalPath != dst {
		t.Fatalf("move record paths = %q/%q, want %q/%q", recs[0].Source, recs[0].ExternalPath, src, dst)
	}

	// Dry runs plan but never happen, so they record nothing.
	buf.Reset()
	if code := runMove(&buf, []string{src, "--to", "TestDisk", "--dry-run"}); code != 1 {
		// The source is now a symlink, so the dry run's source_not_symlink
		// check refuses it — either way, nothing may be recorded.
		t.Logf("second dry-run exit = %d", code)
	}
	expectEvents(t, loadJournal(t), journal.Move)
}

func TestMoveRefusedRecordsNothing(t *testing.T) {
	pinClock(t)
	inTempHome(t)
	root := t.TempDir()
	src, volMount, dst := moveFixture(t, root)
	writeTestFile(t, dst, "occupied")
	pinVolumes(t, []disks.Volume{{UUID: "V-1", Name: "TestDisk", MountPoint: volMount}})

	var buf bytes.Buffer
	if code := runMove(&buf, []string{src, "--to", "TestDisk", "--json"}); code != 1 {
		t.Fatalf("refused move exit = %d, want 1", code)
	}
	recs := loadJournal(t)
	if len(recs) != 0 {
		t.Fatalf("refused move recorded %+v", recs)
	}
}

// TestUndoAppendsExactlyOneRecord runs a real move through the CLI fixture,
// undoes it, and pins the undo record's fields.
func TestUndoAppendsExactlyOneRecord(t *testing.T) {
	pinClock(t)
	src, dst := runUndoFixture(t)

	var buf bytes.Buffer
	if code := runUndo(&buf, []string{"--json"}); code != 0 {
		t.Fatalf("undo exit = %d; output:\n%s", code, buf.String())
	}

	recs := loadJournal(t)
	expectEvents(t, recs, journal.Move, journal.Undo)
	if recs[1].Source != src || recs[1].ExternalPath != dst {
		t.Fatalf("undo record paths = %q/%q, want %q/%q", recs[1].Source, recs[1].ExternalPath, src, dst)
	}
	if recs[1].EntryID != recs[0].EntryID {
		t.Fatalf("undo entry id %q differs from the move's %q", recs[1].EntryID, recs[0].EntryID)
	}
}

// TestRestoreThenHistoryKeepsThePast is the shift's core acceptance case:
// restore deletes the registry entry outright, and history still shows the
// path's full past afterwards.
func TestRestoreThenHistoryKeepsThePast(t *testing.T) {
	pinClock(t)
	inTempHome(t)
	root := t.TempDir()
	src, volMount, _ := moveFixture(t, root)
	pinVolumes(t, []disks.Volume{{UUID: "V-1", Name: "TestDisk", MountPoint: volMount}})

	var buf bytes.Buffer
	if code := runMove(&buf, []string{src, "--to", "TestDisk", "--json"}); code != 0 {
		t.Fatalf("move exit = %d; output:\n%s", code, buf.String())
	}
	buf.Reset()
	if code := runRestore(&buf, []string{src}); code != 0 {
		t.Fatalf("restore exit = %d; output:\n%s", code, buf.String())
	}

	reg, err := registry.Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(reg.Entries) != 0 {
		t.Fatalf("restore must untrack the entry: %+v", reg.Entries)
	}

	expectEvents(t, loadJournal(t), journal.Move, journal.Restore)

	buf.Reset()
	if code := runHistory(&buf, []string{src, "--json"}); code != 0 {
		t.Fatalf("history exit = %d; output:\n%s", code, buf.String())
	}
	_, payload, err := contract.DecodeEnvelope(buf.Bytes())
	if err != nil {
		t.Fatalf("DecodeEnvelope: %v", err)
	}
	var p historyPayload
	if err := json.Unmarshal(payload, &p); err != nil {
		t.Fatal(err)
	}
	expectEvents(t, p.Events, journal.Move, journal.Restore)
	for _, rec := range p.Events {
		if rec.Source != src {
			t.Fatalf("history leaked another source: %+v", rec)
		}
	}
}

// TestRepairAppendsRelinkedPath repairs a deleted source symlink and pins
// that the repair record carries the relinked destination. (The
// remounted-volume flavor of mover.Repair only recomputes paths under
// /Volumes, which a hermetic fixture cannot use.)
func TestRepairAppendsRelinkedPath(t *testing.T) {
	pinClock(t)
	inTempHome(t)
	root := t.TempDir()
	src, volMount, dst := moveFixture(t, root)
	pinVolumes(t, []disks.Volume{{UUID: "V-1", Name: "TestDisk", MountPoint: volMount}})

	var buf bytes.Buffer
	if code := runMove(&buf, []string{src, "--to", "TestDisk", "--json"}); code != 0 {
		t.Fatalf("move exit = %d; output:\n%s", code, buf.String())
	}

	// The symlink at the original location is deleted (a broken-link
	// cleanup, a sync tool, anything); the external copy is untouched.
	if err := os.Remove(src); err != nil {
		t.Fatal(err)
	}

	buf.Reset()
	if code := runRepair(&buf, []string{src}); code != 0 {
		t.Fatalf("repair exit = %d; output:\n%s", code, buf.String())
	}

	if target, err := os.Readlink(src); err != nil || target != dst {
		t.Fatalf("symlink target = %q (%v), want %q", target, err, dst)
	}
	reg, err := registry.Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(reg.Entries) != 1 || reg.Entries[0].ExternalPath != dst {
		t.Fatalf("registry after repair = %+v", reg.Entries)
	}

	recs := loadJournal(t)
	expectEvents(t, recs, journal.Move, journal.Repair)
	if recs[1].ExternalPath != dst {
		t.Fatalf("repair record destination = %q, want %q", recs[1].ExternalPath, dst)
	}
}

// TestImportAppendsOneRecordPerAddedEntry journals each entry actually
// imported; a re-import whose sources are already registered records
// nothing.
func TestImportAppendsOneRecordPerAddedEntry(t *testing.T) {
	pinClock(t)
	inTempHome(t)
	root := t.TempDir()
	volMount := filepath.Join(root, "TestDisk")
	docs := filepath.Join(root, "docs")
	if err := os.MkdirAll(filepath.Join(volMount, "extmover"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(docs, 0o755); err != nil {
		t.Fatal(err)
	}
	pinVolumes(t, []disks.Volume{{UUID: "V-1", Name: "TestDisk", MountPoint: volMount}})

	links := []string{
		filepath.Join(docs, "one"),
		filepath.Join(docs, "two"),
	}
	for i, link := range links {
		if err := os.Symlink(filepath.Join(volMount, "extmover", fmt.Sprintf("item%d", i)), link); err != nil {
			t.Fatal(err)
		}
	}

	var buf bytes.Buffer
	if code := runImport(&buf, []string{docs}); code != 0 {
		t.Fatalf("import exit = %d; output:\n%s", code, buf.String())
	}
	recs := loadJournal(t)
	expectEvents(t, recs, journal.Import, journal.Import)
	if recs[0].Source != links[0] || recs[1].Source != links[1] {
		t.Fatalf("import records = %+v, want sources %v", recs, links)
	}
	reg, err := registry.Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(reg.Entries) != 2 || recs[0].EntryID != reg.Entries[0].ID {
		t.Fatalf("registry/records mismatch: %+v / %+v", reg.Entries, recs)
	}

	// Already-registered sources are skipped and record nothing.
	buf.Reset()
	if code := runImport(&buf, []string{docs}); code != 0 {
		t.Fatalf("re-import exit = %d", code)
	}
	expectEvents(t, loadJournal(t), journal.Import, journal.Import)
}

// TestJournalFailureNeverFailsTheOperation is the journal failure contract
// at the command level: with the journal unwritable, the move still
// succeeds with its normal exit code and the envelope, and the loss is
// reported on stderr.
func TestJournalFailureNeverFailsTheOperation(t *testing.T) {
	pinClock(t)
	inTempHome(t)
	root := t.TempDir()
	src, volMount, _ := moveFixture(t, root)
	pinVolumes(t, []disks.Volume{{UUID: "V-1", Name: "TestDisk", MountPoint: volMount}})

	orig := journalAppend
	journalAppend = func(journal.Record) error { return fmt.Errorf("input/output error") }
	t.Cleanup(func() { journalAppend = orig })

	var buf bytes.Buffer
	stderrText := captureStderr(t, func() {
		if code := runMove(&buf, []string{src, "--to", "TestDisk", "--json"}); code != 0 {
			t.Errorf("move exit = %d with journal failing, want 0; output:\n%s", code, buf.String())
		}
	})
	if !strings.Contains(stderrText, "journal write failed") {
		t.Fatalf("journal failure must be reported on stderr, got %q", stderrText)
	}

	cmd, payload, err := contract.DecodeEnvelope(buf.Bytes())
	if err != nil {
		t.Fatalf("envelope: %v\n%s", err, buf.String())
	}
	if cmd != "move" {
		t.Fatalf("cmd = %q", cmd)
	}
	var p movePayload
	if err := json.Unmarshal(payload, &p); err != nil {
		t.Fatal(err)
	}
	if !p.Admissible || p.Error != "" {
		t.Fatalf("payload = %+v", p)
	}
	reg, err := registry.Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(reg.Entries) != 1 {
		t.Fatalf("move must still register its entry: %+v", reg.Entries)
	}
}

// TestJournalAppendsAreAppendOnlyAcrossCommands reads the raw file between
// commands and proves every command only ever extends it.
func TestJournalAppendsAreAppendOnlyAcrossCommands(t *testing.T) {
	pinClock(t)
	inTempHome(t)
	root := t.TempDir()
	src, volMount, _ := moveFixture(t, root)
	pinVolumes(t, []disks.Volume{{UUID: "V-1", Name: "TestDisk", MountPoint: volMount}})

	journalBytes := func() string {
		t.Helper()
		data, err := os.ReadFile(journal.Path())
		if err != nil {
			t.Fatalf("read journal: %v", err)
		}
		return string(data)
	}

	var buf bytes.Buffer
	if code := runMove(&buf, []string{src, "--to", "TestDisk", "--json"}); code != 0 {
		t.Fatalf("first move exit = %d", code)
	}
	first := journalBytes()

	buf.Reset()
	if code := runUndo(&buf, []string{"--json"}); code != 0 {
		t.Fatalf("undo exit = %d", code)
	}
	afterUndo := journalBytes()
	if !strings.HasPrefix(afterUndo, first) || len(afterUndo) == len(first) {
		t.Fatalf("undo rewrote the journal\nbefore: %q\nafter:  %q", first, afterUndo)
	}

	buf.Reset()
	if code := runMove(&buf, []string{src, "--to", "TestDisk", "--json"}); code != 0 {
		t.Fatalf("second move exit = %d", code)
	}
	afterMove := journalBytes()
	if !strings.HasPrefix(afterMove, afterUndo) {
		t.Fatalf("second move rewrote the journal")
	}

	buf.Reset()
	if code := runRestore(&buf, []string{src}); code != 0 {
		t.Fatalf("restore exit = %d; output:\n%s", code, buf.String())
	}
	afterRestore := journalBytes()
	if !strings.HasPrefix(afterRestore, afterMove) {
		t.Fatalf("restore rewrote the journal")
	}

	expectEvents(t, loadJournal(t), journal.Move, journal.Undo, journal.Move, journal.Restore)
}
