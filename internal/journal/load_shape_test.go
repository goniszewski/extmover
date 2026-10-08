package journal

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

// TestLoadSkipsNonRecordJSONLines pins the reader's shape tolerance: a
// line that is well-formed JSON but not a journal record — null, an
// object with no known fields, an array, a scalar — decodes into a zero
// Record without error, so the event kind is what distinguishes a record.
// Such lines are skipped like damaged ones and never surface as phantom
// records with an empty event and a zero time.
func TestLoadSkipsNonRecordJSONLines(t *testing.T) {
	path := filepath.Join(t.TempDir(), "journal.jsonl")
	first := testRecord(Move, "/Users/demo/a")
	last := testRecord(Restore, "/Users/demo/b")
	firstLine, err := marshalRecord(first)
	if err != nil {
		t.Fatal(err)
	}
	lastLine, err := marshalRecord(last)
	if err != nil {
		t.Fatal(err)
	}

	var buf bytes.Buffer
	buf.Write(firstLine)
	for _, line := range []string{
		"null",
		"{}",
		`{"foo":1}`,
		"[]",
		"123",
		`"text"`,
	} {
		buf.WriteString(line)
		buf.WriteByte('\n')
	}
	buf.Write(lastLine)
	if err := os.WriteFile(path, buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}

	got, err := loadPath(path)
	if err != nil {
		t.Fatalf("loadPath: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("non-record JSON lines must be skipped, got %d records:\n%+v", len(got), got)
	}
	if got[0].Event != Move || got[1].Event != Restore {
		t.Fatalf("records out of order or wrong kinds: %+v", got)
	}
	if !got[0].At.Equal(first.At) || got[0].Source != first.Source ||
		!got[1].At.Equal(last.At) || got[1].Source != last.Source {
		t.Fatalf("good records must load unchanged: %+v", got)
	}
}

// TestLoadKeepsUnknownEventKind pins the other edge of the same rule: the
// reader recognizes records by a non-empty event kind, never by checking
// the kind against the current list, so a journal written by a future
// version with kinds this build does not know still loads.
func TestLoadKeepsUnknownEventKind(t *testing.T) {
	path := filepath.Join(t.TempDir(), "journal.jsonl")
	if err := appendRec(path, testRecord("future-kind", "/Users/demo/a")); err != nil {
		t.Fatal(err)
	}
	got, err := loadPath(path)
	if err != nil {
		t.Fatalf("loadPath: %v", err)
	}
	if len(got) != 1 || got[0].Event != "future-kind" {
		t.Fatalf("unknown but non-empty event kind must still load: %+v (%v)", got, err)
	}
}
