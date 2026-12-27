package ui

import (
	"fmt"
	"io"
	"os"
	"strings"
	"testing"

	"extmover/internal/journal"
	"extmover/internal/mover"
	"extmover/internal/registry"

	tea "github.com/charmbracelet/bubbletea"
)

// The TUI is the default entry point (bare `extmover`), so its lifecycle
// operations must honour the same journal contract as the CLI: every
// completed move, restore, repair, and import appends exactly one record,
// dry runs and refusals record nothing, and a journal write failure never
// fails the operation. These tests drive the App's completion handlers
// directly and assert the journal that results.

func inTempHome(t *testing.T) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
}

func loadJournal(t *testing.T) []journal.Record {
	t.Helper()
	recs, err := journal.Load()
	if err != nil {
		t.Fatalf("journal.Load: %v", err)
	}
	return recs
}

// captureStderr redirects os.Stderr for the duration of fn and returns
// whatever was written, so tests can assert the journal-failure warning.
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
	w.Close()
	os.Stderr = orig
	return <-done
}

func newTestApp() *App {
	a := NewApp()
	a.reg = &registry.Registry{}
	return a
}

// A successful mover now persists the entry before reporting completion.
func seedCommittedMove(t *testing.T, e *registry.Entry) *registry.Entry {
	t.Helper()
	if _, err := registry.Mutate(func(r *registry.Registry) error {
		r.AddIfNew(e)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return e
}

func TestTUIMoveJournalsExactlyOnce(t *testing.T) {
	inTempHome(t)
	a := newTestApp()

	entry := &registry.Entry{
		ID:           "E-move",
		Source:       "/Users/demo/Projects/Big",
		ExternalPath: "/Volumes/ext/extmover/Big",
		DiskUUID:     "V-1",
		DiskName:     "ext",
	}
	a.Update(moveCompleteMsg{entry: seedCommittedMove(t, entry)})

	recs := loadJournal(t)
	if len(recs) != 1 {
		t.Fatalf("move journaled %d records, want 1: %+v", len(recs), recs)
	}
	r := recs[0]
	if r.Event != journal.Move || r.EntryID != entry.ID ||
		r.Source != entry.Source || r.ExternalPath != entry.ExternalPath {
		t.Fatalf("move record = %+v, want move/%s/%s/%s", r, entry.ID, entry.Source, entry.ExternalPath)
	}
}

func TestTUIMoveErrorJournalsNothing(t *testing.T) {
	inTempHome(t)
	a := newTestApp()

	a.Update(moveCompleteMsg{err: fmt.Errorf("copy failed")})
	if recs := loadJournal(t); len(recs) != 0 {
		t.Fatalf("failed move journaled %+v, want nothing", recs)
	}

	// A move that finished but produced no entry is not recorded either.
	a.Update(moveCompleteMsg{entry: nil})
	if recs := loadJournal(t); len(recs) != 0 {
		t.Fatalf("entry-less move journaled %+v, want nothing", recs)
	}
}

// TestTUIRestoreJournalsWithPathsAfterUntracking pins the completion
// contract: restoreCompleteMsg means the ENGINE already untracked the entry
// inside its own registry transaction (RestoreOptions.Untrack, with swap
// rollback on failure) before deleting the external copy. The app only
// journals the operation and reloads its view — it never removes entries
// itself, so a crash can no longer leave the external copy deleted while
// the entry is still tracked (or vice versa).
func TestTUIRestoreJournalsWithPathsAfterUntracking(t *testing.T) {
	inTempHome(t)
	a := newTestApp()

	// Seed the registry with the entry the engine's restore removed.
	entry := &registry.Entry{
		ID:           "E-restore",
		Source:       "/Users/demo/Projects/Lib",
		ExternalPath: "/Volumes/ext/extmover/Lib",
		DiskUUID:     "V-1",
		DiskName:     "ext",
	}
	if _, err := registry.Mutate(func(r *registry.Registry) error {
		r.AddIfNew(entry)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	// Simulate what the engine did before sending the completion message:
	// the entry is already untracked.
	if _, err := registry.Mutate(func(r *registry.Registry) error {
		r.Remove(entry.ID)
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	a.Update(restoreCompleteMsg{
		entryID:      entry.ID,
		source:       entry.Source,
		externalPath: entry.ExternalPath,
	})

	// The app reloaded its view: the entry is gone from what it shows...
	if a.reg.FindByID(entry.ID) != nil {
		t.Fatalf("app view still shows the untracked entry: %+v", a.reg.Entries)
	}
	// ...but the journal still carries its full past.
	recs := loadJournal(t)
	if len(recs) != 1 {
		t.Fatalf("restore journaled %d records, want 1: %+v", len(recs), recs)
	}
	r := recs[0]
	if r.Event != journal.Restore || r.Source != entry.Source || r.ExternalPath != entry.ExternalPath {
		t.Fatalf("restore record = %+v, want restore/%s/%s", r, entry.Source, entry.ExternalPath)
	}
}

// TestTUIStartRestoreUntracksInsideEngine pins that the TUI delegates the
// untrack to the engine's atomic transaction instead of removing the entry
// itself after the fact.
func TestTUIStartRestoreUntracksInsideEngine(t *testing.T) {
	entry := &registry.Entry{
		ID:           "E-restore",
		Source:       "/Users/demo/Projects/Lib",
		ExternalPath: "/Volumes/ext/extmover/Lib",
		DiskUUID:     "V-1",
		DiskName:     "ext",
	}
	m := newRestoreModel(entry)
	m.step = restoreStepProgress

	prev := restoreOp
	var got mover.RestoreOptions
	restoreOp = func(opts mover.RestoreOptions) error {
		got = opts
		return nil
	}
	t.Cleanup(func() { restoreOp = prev })

	for cmd := m.startRestore(); cmd != nil; {
		msg := cmd()
		if msg == nil {
			break
		}
		if _, ok := msg.(restoreCompleteMsg); ok {
			break
		}
		var next tea.Cmd
		m, next = m.update(msg)
		cmd = next
	}
	if !got.Untrack {
		t.Fatal("startRestore must pass Untrack:true so the engine untracks atomically")
	}
}

func TestTUIRestoreErrorJournalsNothing(t *testing.T) {
	inTempHome(t)
	a := newTestApp()
	a.Update(restoreCompleteMsg{entryID: "x", err: fmt.Errorf("verify failed")})
	if recs := loadJournal(t); len(recs) != 0 {
		t.Fatalf("failed restore journaled %+v, want nothing", recs)
	}
}

func TestTUIRepairJournalsRelinkedPath(t *testing.T) {
	inTempHome(t)
	a := newTestApp()

	a.Update(repairDoneMsg{
		entryID:      "E-repair",
		source:       "/Users/demo/Projects/Assets",
		externalPath: "/Volumes/ext1/extmover/Assets", // relinked path
	})

	recs := loadJournal(t)
	if len(recs) != 1 {
		t.Fatalf("repair journaled %d records, want 1: %+v", len(recs), recs)
	}
	r := recs[0]
	if r.Event != journal.Repair || r.EntryID != "E-repair" ||
		r.ExternalPath != "/Volumes/ext1/extmover/Assets" {
		t.Fatalf("repair record = %+v, want repair with the relinked external path", r)
	}
}

func TestTUIRepairErrorJournalsNothing(t *testing.T) {
	inTempHome(t)
	a := newTestApp()
	a.Update(repairDoneMsg{err: fmt.Errorf("disk offline")})
	if recs := loadJournal(t); len(recs) != 0 {
		t.Fatalf("failed repair journaled %+v, want nothing", recs)
	}
}

func TestTUIImportJournalsOnlyAddedEntries(t *testing.T) {
	inTempHome(t)
	a := newTestApp()

	// Pre-register one source so the import scan's AddIfNew skips it.
	existing := &registry.Entry{
		ID:           "E-existing",
		Source:       "/Users/demo/Already",
		ExternalPath: "/Volumes/ext/extmover/Already",
		DiskUUID:     "V-1",
		DiskName:     "ext",
	}
	if _, err := registry.Mutate(func(r *registry.Registry) error {
		r.AddIfNew(existing)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	a.reg, _ = registry.Load()

	// Two candidates: one duplicate of the existing source, one new.
	dup := &registry.Entry{
		Source:       existing.Source,
		ExternalPath: existing.ExternalPath,
		DiskUUID:     "V-1",
		DiskName:     "ext",
		Imported:     true,
	}
	fresh := &registry.Entry{
		Source:       "/Users/demo/New",
		ExternalPath: "/Volumes/ext/extmover/New",
		DiskUUID:     "V-1",
		DiskName:     "ext",
		Imported:     true,
	}
	a.Update(importCompleteMsg{entries: []*registry.Entry{dup, fresh}})

	// The status line counts what was actually imported, not the selection.
	if a.status != "Imported 1 entries" {
		t.Fatalf("status = %q, want %q", a.status, "Imported 1 entries")
	}

	recs := loadJournal(t)
	if len(recs) != 1 {
		t.Fatalf("import journaled %d records, want 1 (only the new source): %+v", len(recs), recs)
	}
	if recs[0].Event != journal.Import || recs[0].Source != fresh.Source {
		t.Fatalf("import record = %+v, want import of %s only", recs[0], fresh.Source)
	}
	// AddIfNew assigns the ULID in place, so the record carries the ID the
	// registry persisted — not an empty one.
	if recs[0].EntryID == "" {
		t.Fatalf("import record has no entry id: %+v", recs[0])
	}
	reg, err := registry.Load()
	if err != nil {
		t.Fatal(err)
	}
	if e := reg.FindBySource(fresh.Source); e == nil || e.ID != recs[0].EntryID {
		t.Fatalf("journal entry id %q does not match the registered entry: %+v / %+v", recs[0].EntryID, e, reg.Entries)
	}
}

func TestTUIJournalFailureNeverFailsTheOperation(t *testing.T) {
	inTempHome(t)
	a := newTestApp()

	restore := journal.SetAppendForTest(func(journal.Record) error {
		return fmt.Errorf("input/output error")
	})
	t.Cleanup(restore)

	stderr := captureStderr(t, func() {
		a.Update(moveCompleteMsg{entry: seedCommittedMove(t, &registry.Entry{
			ID:           "E-move",
			Source:       "/Users/demo/Projects/Big",
			ExternalPath: "/Volumes/ext/extmover/Big",
			DiskUUID:     "V-1",
			DiskName:     "ext",
		})})
	})

	if !strings.Contains(stderr, "journal write failed") {
		t.Fatalf("journal failure must be reported on stderr, got %q", stderr)
	}
	// The move still registered its entry despite the journal failure.
	reg, err := registry.Load()
	if err != nil {
		t.Fatal(err)
	}
	if reg.FindByID("E-move") == nil {
		t.Fatalf("move must still register its entry when the journal write fails: %+v", reg.Entries)
	}
}

// TestTUIRestoreKeepCopyStatusWarnsUnmanaged pins that a keep-copy
// restore surfaces the retained, unmanaged external copy in the app
// status — the engine's stderr warning is invisible under the alt
// screen, so without this the TUI user is told only "Restored
// successfully" while an unmanaged copy sits on the external disk.
func TestTUIRestoreKeepCopyStatusWarnsUnmanaged(t *testing.T) {
	inTempHome(t)
	a := newTestApp()
	a.Update(restoreCompleteMsg{
		entryID:      "E-keep",
		source:       "/Users/demo/Projects/Lib",
		externalPath: "/Volumes/ext/extmover/Lib",
		keptCopy:     true,
	})
	if !strings.Contains(a.status, "no longer managed") {
		t.Fatalf("status = %q, want the unmanaged-copy warning", a.status)
	}

	// A plain restore keeps the plain status.
	a2 := newTestApp()
	a2.Update(restoreCompleteMsg{entryID: "E-plain", source: "/x", externalPath: "/y"})
	if a2.status != "Restored successfully" {
		t.Fatalf("status = %q, want %q", a2.status, "Restored successfully")
	}
}

// TestTUIRestoreReloadFailureDropsEntryFromView pins that when the
// post-restore registry reload fails, the app still drops the restored
// entry from its in-memory view — the engine already untracked it, so
// keeping it listed would show a restored entry as still tracked until
// the next successful reload.
func TestTUIRestoreReloadFailureDropsEntryFromView(t *testing.T) {
	inTempHome(t)
	a := newTestApp()
	entry := &registry.Entry{
		ID:           "E-gone",
		Source:       "/Users/demo/Projects/Lib",
		ExternalPath: "/Volumes/ext/extmover/Lib",
		DiskUUID:     "V-1",
		DiskName:     "ext",
	}
	a.reg.AddIfNew(entry)

	a.list.setEntries(a.reg, a.vols)
	breakRegistry(t)

	a.Update(restoreCompleteMsg{
		entryID:      entry.ID,
		source:       entry.Source,
		externalPath: entry.ExternalPath,
	})
	if a.errMsg == "" {
		t.Fatal("expected the reload failure in the footer")
	}
	if a.reg.FindByID(entry.ID) != nil {
		t.Fatal("restored entry still listed after the reload failure")
	}
	// The journal still records the operation that already happened.
	if recs := loadJournal(t); len(recs) != 1 {
		t.Fatalf("journal has %d records, want 1", len(recs))
	}
}

// TestTUIRestoreSurfacesEngineWarningsAndOutcome pins the TUI side of the
// structured warning channel (fresh-review finding: engine warnings went
// only to stderr, invisible under the alt screen, and the completion
// message echoed the requested keep flag rather than the outcome).
// Warnings now render as progress lines and keptCopy reflects what the
// engine actually did.
func TestTUIRestoreSurfacesEngineWarningsAndOutcome(t *testing.T) {
	inTempHome(t)
	entry := &registry.Entry{
		ID: "E-warn", Source: "/Users/demo/item", ExternalPath: "/Volumes/ext/item",
		DiskUUID: "V-1", DiskName: "ext",
	}
	m := newRestoreModel(entry)
	m.step = restoreStepProgress

	prev := restoreOp
	restoreOp = func(opts mover.RestoreOptions) error {
		opts.WarningFn("external copy retained at /Volumes/ext/item per --keep; no longer managed")
		opts.Outcome.ExternalRetained = true
		return nil
	}
	t.Cleanup(func() { restoreOp = prev })

	var complete *restoreCompleteMsg
	for cmd := m.startRestore(); cmd != nil; {
		msg := cmd()
		if msg == nil {
			break
		}
		if c, ok := msg.(restoreCompleteMsg); ok {
			complete = &c
			break
		}
		var next tea.Cmd
		m, next = m.update(msg)
		cmd = next
	}
	if complete == nil {
		t.Fatal("no restoreCompleteMsg produced")
	}
	if !complete.keptCopy {
		t.Error("keptCopy = false, want the engine's outcome (true)")
	}
	found := false
	for _, l := range m.logs {
		if strings.Contains(l, "retained") {
			found = true
		}
	}
	if !found {
		t.Errorf("logs = %v, want the engine warning rendered as a progress line", m.logs)
	}
}
