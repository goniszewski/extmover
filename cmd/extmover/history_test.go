package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"extmover/internal/contract"
	"extmover/internal/journal"
	"extmover/internal/registry"
)

func historyRecord(event, source string) journal.Record {
	return journal.Record{
		At:           time.Date(2026, 9, 20, 12, 0, 0, 0, time.UTC),
		Event:        event,
		EntryID:      "01K5ZQ00000000000000000001",
		Source:       source,
		ExternalPath: "/Volumes/TestDisk/extmover/" + filepath.Base(source),
	}
}

func appendHistoryFixtures(t *testing.T, recs ...journal.Record) {
	t.Helper()
	for _, rec := range recs {
		if err := journal.Append(rec); err != nil {
			t.Fatalf("journal.Append: %v", err)
		}
	}
}

func TestParseHistoryArgs(t *testing.T) {
	tests := []struct {
		name    string
		args    []string
		want    historyFlags
		wantErr bool
	}{
		{name: "no arguments", args: nil, want: historyFlags{}},
		{name: "source only", args: []string{"/tmp/x"}, want: historyFlags{source: "/tmp/x"}},
		{name: "json before source", args: []string{"--json", "/tmp/x"}, want: historyFlags{source: "/tmp/x", asJSON: true}},
		{name: "json after source", args: []string{"/tmp/x", "--json"}, want: historyFlags{source: "/tmp/x", asJSON: true}},
		{name: "equals form", args: []string{"--json=true", "/tmp/x"}, want: historyFlags{source: "/tmp/x", asJSON: true}},
		{
			name:    "two sources",
			args:    []string{"/tmp/a", "/tmp/b"},
			wantErr: true,
		},
		{
			name:    "unknown option",
			args:    []string{"--baseline", "/tmp/x"},
			wantErr: true,
		},
		{
			name:    "json twice",
			args:    []string{"--json", "/tmp/x", "--json"},
			wantErr: true,
		},
		{
			name:    "json equals forms conflict",
			args:    []string{"--json=true", "/tmp/x", "--json=false"},
			wantErr: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			hf, err := parseHistoryArgs(tt.args)
			if tt.wantErr {
				if err == nil {
					t.Fatalf("parseHistoryArgs(%q) returned no error", tt.args)
				}
				return
			}
			if err != nil {
				t.Fatalf("parseHistoryArgs(%q) error = %v", tt.args, err)
			}
			if hf != tt.want {
				t.Fatalf("parseHistoryArgs(%q) = %+v, want %+v", tt.args, hf, tt.want)
			}
		})
	}
}

func TestHistoryJSONEnvelopeShape(t *testing.T) {
	pinClock(t)
	inTempHome(t)
	appendHistoryFixtures(t,
		historyRecord(journal.Move, "/Users/demo/Projects/BigLib"),
		historyRecord(journal.Restore, "/Users/demo/Projects/BigLib"),
	)

	var buf bytes.Buffer
	if code := runHistory(&buf, []string{"--json"}); code != 0 {
		t.Fatalf("history exit = %d; output:\n%s", code, buf.String())
	}

	cmd, payload, err := contract.DecodeEnvelope(buf.Bytes())
	if err != nil {
		t.Fatalf("DecodeEnvelope: %v", err)
	}
	if cmd != "history" {
		t.Fatalf("cmd = %q, want history", cmd)
	}
	var p historyPayload
	if err := json.Unmarshal(payload, &p); err != nil {
		t.Fatal(err)
	}
	if len(p.Events) != 2 {
		t.Fatalf("events = %d, want 2", len(p.Events))
	}
	if p.Events[0].Event != journal.Move || p.Events[1].Event != journal.Restore {
		t.Fatalf("events out of order or wrong kinds: %+v", p.Events)
	}
	if p.Events[0].Source != "/Users/demo/Projects/BigLib" ||
		p.Events[0].EntryID != "01K5ZQ00000000000000000001" ||
		p.Events[0].ExternalPath != "/Volumes/TestDisk/extmover/BigLib" {
		t.Fatalf("record fields = %+v", p.Events[0])
	}
	if !p.Events[0].At.Equal(fixedNowForHistory()) {
		t.Fatalf("at = %v, want the record's own timestamp", p.Events[0].At)
	}

	var members map[string]json.RawMessage
	if err := json.Unmarshal(buf.Bytes(), &members); err != nil {
		t.Fatal(err)
	}
	want := []string{"cmd", "events", "generated_at", "v"}
	if got := sortedKeys(members); !reflect.DeepEqual(got, want) {
		t.Fatalf("history envelope fields = %v, want %v", got, want)
	}
}

func fixedNowForHistory() time.Time {
	return time.Date(2026, 9, 20, 12, 0, 0, 0, time.UTC)
}

// TestHistoryEmptyJournalJSON pins that a fresh install's history is an
// empty array, never null.
func TestHistoryEmptyJournalJSON(t *testing.T) {
	pinClock(t)
	inTempHome(t)

	var buf bytes.Buffer
	if code := runHistory(&buf, []string{"--json"}); code != 0 {
		t.Fatalf("history exit = %d; output:\n%s", code, buf.String())
	}
	var p historyPayload
	if err := json.Unmarshal(buf.Bytes(), &p); err != nil {
		t.Fatal(err)
	}
	if p.Events == nil || len(p.Events) != 0 {
		t.Fatalf("events = %+v, want empty non-nil slice", p.Events)
	}
}

func TestHistoryEmptyJournalText(t *testing.T) {
	inTempHome(t)

	var buf bytes.Buffer
	if code := runHistory(&buf, nil); code != 0 {
		t.Fatalf("history exit = %d", code)
	}
	if !strings.Contains(buf.String(), "No history") {
		t.Fatalf("empty history output = %q", buf.String())
	}
}

func TestHistoryHumanOutput(t *testing.T) {
	inTempHome(t)
	appendHistoryFixtures(t, historyRecord(journal.Move, "/Users/demo/Projects/BigLib"))

	var buf bytes.Buffer
	if code := runHistory(&buf, nil); code != 0 {
		t.Fatalf("history exit = %d", code)
	}
	out := buf.String()
	for _, want := range []string{
		"TIME", "EVENT", "SOURCE", "DESTINATION",
		"move",
		"/Users/demo/Projects/BigLib",
		"/Volumes/TestDisk/extmover/BigLib",
		"01K5ZQ00000000000000000001",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("history output missing %q; got:\n%s", want, out)
		}
	}
}

// TestHistoryFilterBySource pins the optional source-path filter: exact
// path match after ~ expansion, in both output modes.
func TestHistoryFilterBySource(t *testing.T) {
	inTempHome(t)
	home := os.Getenv("HOME")
	mine := filepath.Join(home, "docs", "archive")
	appendHistoryFixtures(t,
		historyRecord(journal.Move, mine),
		historyRecord(journal.Move, "/Users/demo/Projects/BigLib"),
		historyRecord(journal.Restore, mine),
	)

	var buf bytes.Buffer
	if code := runHistory(&buf, []string{"~/docs/archive", "--json"}); code != 0 {
		t.Fatalf("filtered history exit = %d; output:\n%s", code, buf.String())
	}
	var p historyPayload
	if err := json.Unmarshal(buf.Bytes(), &p); err != nil {
		t.Fatal(err)
	}
	if len(p.Events) != 2 {
		t.Fatalf("filtered events = %d, want 2: %+v", len(p.Events), p.Events)
	}
	for _, rec := range p.Events {
		if rec.Source != mine {
			t.Fatalf("filter leaked another source: %+v", rec)
		}
	}

	buf.Reset()
	if code := runHistory(&buf, []string{"/Users/elsewhere/never-moved"}); code != 0 {
		t.Fatalf("unknown-filter history exit = %d", code)
	}
	if !strings.Contains(buf.String(), "No history") {
		t.Fatalf("unknown filter output = %q", buf.String())
	}
}

// TestHistoryUnreadableJournal pins the exit contract for a journal that
// cannot be read at all: exit 1 with an error on stderr.
func TestHistoryUnreadableJournal(t *testing.T) {
	inTempHome(t)
	if err := os.MkdirAll(registry.Dir(), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(journal.Path(), 0o755); err != nil {
		t.Fatal(err)
	}

	var buf bytes.Buffer
	stderr := captureStderr(t, func() {
		if code := runHistory(&buf, nil); code != 1 {
			t.Errorf("unreadable journal exit = %d, want 1", code)
		}
	})
	if !strings.Contains(stderr, "error:") {
		t.Fatalf("unreadable journal must report the error on stderr, got %q", stderr)
	}
}

// TestUsageListsHistory pins the help gate: the history command with its
// optional source filter is documented in the usage text.
func TestUsageListsHistory(t *testing.T) {
	if !strings.Contains(usageText, "extmover history [<src>] [--json]") {
		t.Fatalf("usage text must list history:\n%s", usageText)
	}
}
