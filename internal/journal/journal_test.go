package journal

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"extmover/internal/registry"
)

func testRecord(event, source string) Record {
	return Record{
		At:           time.Date(2026, 9, 20, 12, 0, 0, 0, time.UTC),
		Event:        event,
		EntryID:      "01K5ZQ00000000000000000001",
		Source:       source,
		ExternalPath: "/Volumes/TestDisk/extmover/" + filepath.Base(source),
	}
}

func TestAppendAndLoadRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "journal.jsonl")
	want := []Record{
		testRecord(Move, "/Users/demo/Projects/BigLib"),
		testRecord(Restore, "/Users/demo/Projects/BigLib"),
	}
	want[1].EntryID = "01K5ZQ00000000000000000002"

	for _, rec := range want {
		if err := appendRec(path, rec); err != nil {
			t.Fatalf("appendRec: %v", err)
		}
	}
	got, err := loadPath(path)
	if err != nil {
		t.Fatalf("loadPath: %v", err)
	}
	if len(got) != len(want) {
		t.Fatalf("loaded %d records, want %d", len(got), len(want))
	}
	for i := range want {
		if !got[i].At.Equal(want[i].At) || got[i].Event != want[i].Event ||
			got[i].EntryID != want[i].EntryID || got[i].Source != want[i].Source ||
			got[i].ExternalPath != want[i].ExternalPath {
			t.Errorf("record %d = %+v, want %+v", i, got[i], want[i])
		}
	}
}

// TestAppendLeavesPriorLinesUntouched is the append-only property at the
// byte level: after a second append, the first line is still exactly the
// bytes it was, and each record remains one line.
func TestAppendLeavesPriorLinesUntouched(t *testing.T) {
	path := filepath.Join(t.TempDir(), "journal.jsonl")
	if err := appendRec(path, testRecord(Move, "/Users/demo/a")); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}

	if err := appendRec(path, testRecord(Undo, "/Users/demo/a")); err != nil {
		t.Fatal(err)
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(string(after), string(before)) {
		t.Fatalf("second append changed prior bytes\nbefore: %q\nafter:  %q", before, after)
	}
	if lines := strings.Count(string(after), "\n"); lines != 2 {
		t.Fatalf("journal has %d lines, want 2", lines)
	}
}

func TestAppendStampsAtWhenZero(t *testing.T) {
	path := filepath.Join(t.TempDir(), "journal.jsonl")
	rec := testRecord(Move, "/Users/demo/a")
	rec.At = time.Time{}
	if err := appendRec(path, rec); err != nil {
		t.Fatal(err)
	}
	got, err := loadPath(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].At.IsZero() {
		t.Fatalf("Append must stamp a zero At: %+v", got)
	}
}

func TestAppendCreatesMissingDir(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nested", "dir", "journal.jsonl")
	if err := appendRec(path, testRecord(Move, "/Users/demo/a")); err != nil {
		t.Fatalf("append into a missing dir must create it: %v", err)
	}
	if got, err := loadPath(path); err != nil || len(got) != 1 {
		t.Fatalf("loadPath = %v, %v", got, err)
	}
}

func TestLoadMissingFileIsEmpty(t *testing.T) {
	got, err := loadPath(filepath.Join(t.TempDir(), "journal.jsonl"))
	if err != nil {
		t.Fatalf("missing journal must not error: %v", err)
	}
	if len(got) != 0 {
		t.Fatalf("missing journal must load empty, got %+v", got)
	}
}

// TestLoadSkipsDamagedLines pins the reader's crash tolerance: a truncated
// or corrupt line is skipped and never hides the records after it.
func TestLoadSkipsDamagedLines(t *testing.T) {
	path := filepath.Join(t.TempDir(), "journal.jsonl")
	good := testRecord(Move, "/Users/demo/a")
	if err := appendRec(path, good); err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	// A crash mid-append leaves a partial line; a torn file may hold
	// non-JSON noise between records.
	f.WriteString(`{"at":"2026-09-20T12:00:` + "\n")
	f.WriteString("not json at all\n")
	f.WriteString("\n")
	f.Close()
	if err := appendRec(path, testRecord(Restore, "/Users/demo/a")); err != nil {
		t.Fatal(err)
	}

	got, err := loadPath(path)
	if err != nil {
		t.Fatalf("loadPath: %v", err)
	}
	if len(got) != 2 || got[0].Event != Move || got[1].Event != Restore {
		t.Fatalf("damaged lines must be skipped: %+v (%v)", got, err)
	}
}

// TestAppendPropagatesWriteFailure is the write-layer half of the journal
// failure contract: Append surfaces the error so callers can report it.
func TestAppendPropagatesWriteFailure(t *testing.T) {
	orig := appendRec
	appendRec = func(path string, rec Record) error {
		return os.ErrPermission
	}
	t.Cleanup(func() { appendRec = orig })

	if err := Append(testRecord(Move, "/Users/demo/a")); err == nil {
		t.Fatal("Append must surface the write failure")
	}
}

// TestConcurrentAppendsKeepBothLines proves the flock serializes separate
// writers: two appends from two goroutines both land, whole and in some
// order.
func TestConcurrentAppendsKeepBothLines(t *testing.T) {
	path := filepath.Join(t.TempDir(), "journal.jsonl")
	var wg sync.WaitGroup
	errs := make([]error, 2)
	for i, event := range []string{Move, Restore} {
		wg.Add(1)
		go func(i int, event string) {
			defer wg.Done()
			errs[i] = appendRec(path, testRecord(event, "/Users/demo/a"))
		}(i, event)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("concurrent append %d: %v", i, err)
		}
	}
	got, err := loadPath(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("concurrent appends produced %d records, want 2: %+v", len(got), got)
	}
}

// TestPathFollowsHome pins the journal's location beside the registry.
func TestPathFollowsHome(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	want := filepath.Join(registry.Dir(), "journal.jsonl")
	if got := Path(); got != want {
		t.Fatalf("Path() = %q, want %q", got, want)
	}
}
