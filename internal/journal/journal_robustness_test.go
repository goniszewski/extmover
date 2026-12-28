package journal

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestAppendTerminatesCrashTruncatedTail pins fresh-review finding F21:
// a crash mid-append leaves a partial final line without its newline, and
// the next append used to glue its record onto that corrupt tail — Load
// skips unparseable lines, so the crash destroyed the NEXT record too.
// Append now terminates the partial line first, so the new record lands
// on its own line and survives.
func TestAppendTerminatesCrashTruncatedTail(t *testing.T) {
	path := filepath.Join(t.TempDir(), "journal.jsonl")
	// A complete record, then a crash-truncated partial line (no newline).
	partial := `{"at":"2026-01-01T00:00:00Z","event":"move","entry_id":"E1","source":"/a"` // cut mid-record
	if err := os.WriteFile(path, []byte("{\"event\":\"move\",\"entry_id\":\"E0\",\"source\":\"/zero\"}\n"+partial), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := appendRec(path, testRecord(Restore, "/Users/demo/b")); err != nil {
		t.Fatalf("append after crash tail: %v", err)
	}

	got, err := loadPath(path)
	if err != nil {
		t.Fatalf("loadPath: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("records = %d, want 2 (the pre-crash record and the post-crash append; the partial tail is skipped): %+v", len(got), got)
	}
	if got[1].Event != Restore || got[1].Source != "/Users/demo/b" {
		t.Errorf("post-crash record = %+v, want the Restore append — it must not be glued onto the corrupt tail", got[1])
	}
	// The file now ends with a newline: the tail was terminated.
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(data) == 0 || data[len(data)-1] != '\n' {
		t.Error("journal does not end with a newline after the append")
	}
}

// TestJournalSizeCap pins the write-side and read-side ceilings
// (fresh-review finding F21: the journal was the uncapped sibling of the
// capped registry). Appends that would cross the cap refuse loudly with a
// recovery hint; loading an oversized file refuses before reading it.
func TestJournalSizeCap(t *testing.T) {
	old := maxJournalBytes
	maxJournalBytes = 256
	t.Cleanup(func() { maxJournalBytes = old })

	path := filepath.Join(t.TempDir(), "journal.jsonl")
	// A record small enough to fit.
	if err := appendRec(path, testRecord(Move, "/a")); err != nil {
		t.Fatalf("small append: %v", err)
	}
	// A record whose line would cross the cap refuses with the sentinel
	// and a recovery hint, and the file is unchanged.
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	big := testRecord(Move, "/"+strings.Repeat("x", 512))
	if err := appendRec(path, big); !errors.Is(err, ErrJournalTooLarge) {
		t.Fatalf("oversized append error = %v, want ErrJournalTooLarge", err)
	} else if !strings.Contains(err.Error(), "truncate") {
		t.Errorf("refusal carries no recovery hint: %v", err)
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != string(before) {
		t.Error("refused append changed the journal file")
	}

	// Read side: an oversized file refuses before its contents are read.
	bigPath := filepath.Join(t.TempDir(), "big.jsonl")
	if err := os.WriteFile(bigPath, make([]byte, 300), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := loadPath(bigPath); !errors.Is(err, ErrJournalTooLarge) {
		t.Fatalf("oversized load error = %v, want ErrJournalTooLarge", err)
	} else if !strings.Contains(err.Error(), "truncate") {
		t.Errorf("load refusal carries no recovery hint: %v", err)
	}
}
