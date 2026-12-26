package ui

import (
	"os"
	"testing"

	"extmover/internal/journal"
	"extmover/internal/registry"
)

// A completed lifecycle operation must append its journal record even when
// the post-operation registry reload fails: the operation already happened
// on disk, and the documented contract is one JSON line per completed
// operation, whichever entry point performed it. The reload failure itself
// still reaches the footer.

// breakRegistry corrupts the registry file under the temp HOME so that
// registry.Load and registry.Mutate fail while the journal stays writable.
func breakRegistry(t *testing.T) {
	t.Helper()
	if err := os.MkdirAll(registry.Dir(), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(registry.Path(), []byte("{ this is not json"), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestTUIMoveJournalsDespiteRegistryReloadFailure(t *testing.T) {
	inTempHome(t)
	breakRegistry(t)
	a := newTestApp()

	a.Update(moveCompleteMsg{entry: &registry.Entry{
		ID:           "E-move-broken-reg",
		Source:       "/Users/demo/Projects/Big",
		ExternalPath: "/Volumes/ext/extmover/Big",
		DiskUUID:     "V-1",
		DiskName:     "ext",
	}})

	// The reload failure is still reported in the footer...
	if a.errMsg == "" {
		t.Fatal("the registry reload failure must be reported in the footer")
	}
	// ...but the completed move is journaled all the same.
	recs := loadJournal(t)
	if len(recs) != 1 {
		t.Fatalf("move with broken registry journaled %d records, want 1: %+v", len(recs), recs)
	}
	r := recs[0]
	if r.Event != journal.Move || r.EntryID != "E-move-broken-reg" ||
		r.Source != "/Users/demo/Projects/Big" || r.ExternalPath != "/Volumes/ext/extmover/Big" {
		t.Fatalf("move record = %+v, want the completed move", r)
	}
}

func TestTUIRestoreJournalsDespiteRegistryFailure(t *testing.T) {
	inTempHome(t)
	breakRegistry(t)
	a := newTestApp()

	a.Update(restoreCompleteMsg{
		entryID:      "E-restore-broken-reg",
		source:       "/Users/demo/Projects/Lib",
		externalPath: "/Volumes/ext/extmover/Lib",
	})

	// The untrack failure is still reported in the footer...
	if a.errMsg == "" {
		t.Fatal("the registry untrack failure must be reported in the footer")
	}
	// ...but the completed restore is journaled all the same.
	recs := loadJournal(t)
	if len(recs) != 1 {
		t.Fatalf("restore with broken registry journaled %d records, want 1: %+v", len(recs), recs)
	}
	r := recs[0]
	if r.Event != journal.Restore || r.EntryID != "E-restore-broken-reg" ||
		r.Source != "/Users/demo/Projects/Lib" || r.ExternalPath != "/Volumes/ext/extmover/Lib" {
		t.Fatalf("restore record = %+v, want the completed restore", r)
	}
}
