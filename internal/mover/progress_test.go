package mover

import (
	"testing"

	"extmover/internal/registry"
)

func TestProgressEventsMove(t *testing.T) {
	src, dst := cancellationFixture(t)

	var events []ProgressEvent
	entry, err := Move(MoveOptions{
		Source:      src,
		Destination: dst,
		ProgressCallback: func(ev ProgressEvent) {
			events = append(events, ev)
		},
	})
	if err != nil {
		t.Fatalf("Move: %v", err)
	}
	if entry == nil {
		t.Fatal("nil entry")
	}

	// Verify expected phase sequence.
	wantPhases := []ProgressPhase{
		PhaseManifest,
		PhaseCopy,
		PhaseVerify,
		PhasePublish,
		PhaseRegister,
		PhaseReclaim,
		PhaseCompleted,
	}
	if len(events) < len(wantPhases) {
		t.Fatalf("got %d events, want at least %d: %v", len(events), len(wantPhases), events)
	}

	// Check that each expected phase appears in order.
	phaseIdx := 0
	for _, ev := range events {
		if phaseIdx < len(wantPhases) && ev.Phase == wantPhases[phaseIdx] {
			phaseIdx++
		}
	}
	if phaseIdx != len(wantPhases) {
		t.Errorf("missing phases: got through index %d of %v, events: %v", phaseIdx, wantPhases, events)
	}

	// Verify the copy event carries totals from the manifest.
	for _, ev := range events {
		if ev.Phase == PhaseCopy {
			if ev.BytesTotal <= 0 {
				t.Error("copy event has zero BytesTotal")
			}
			if ev.FilesTotal <= 0 {
				t.Error("copy event has zero FilesTotal")
			}
		}
		if ev.Phase == PhaseCompleted {
			if ev.BytesDone != ev.BytesTotal {
				t.Errorf("completed: BytesDone=%d != BytesTotal=%d", ev.BytesDone, ev.BytesTotal)
			}
		}
	}
}

func TestProgressEventsRestore(t *testing.T) {
	src, dst := cancellationFixture(t)

	entry, err := Move(MoveOptions{Source: src, Destination: dst})
	if err != nil {
		t.Fatalf("setup move: %v", err)
	}

	var events []ProgressEvent
	err = Restore(RestoreOptions{
		Entry: entry,
		ProgressCallback: func(ev ProgressEvent) {
			events = append(events, ev)
		},
	})
	if err != nil {
		t.Fatalf("Restore: %v", err)
	}

	wantPhases := []ProgressPhase{
		PhaseManifest,
		PhaseCopy,
		PhaseVerify,
		PhaseCompleted,
	}
	phaseIdx := 0
	for _, ev := range events {
		if phaseIdx < len(wantPhases) && ev.Phase == wantPhases[phaseIdx] {
			phaseIdx++
		}
	}
	if phaseIdx != len(wantPhases) {
		t.Errorf("missing phases: got through index %d of %v, events: %v", phaseIdx, wantPhases, events)
	}
}

func TestProgressEventsUndo(t *testing.T) {
	src, dst := cancellationFixture(t)

	entry, err := Move(MoveOptions{Source: src, Destination: dst})
	if err != nil {
		t.Fatalf("setup move: %v", err)
	}
	// Register the entry.
	if _, err := registry.Mutate(func(r *registry.Registry) error {
		r.AddIfNew(entry)
		return nil
	}); err != nil {
		t.Fatalf("register: %v", err)
	}

	var events []ProgressEvent
	err = Undo(UndoOptions{
		Entry: entry,
		ProgressCallback: func(ev ProgressEvent) {
			events = append(events, ev)
		},
	})
	if err != nil {
		t.Fatalf("Undo: %v", err)
	}

	wantPhases := []ProgressPhase{
		PhaseManifest,
		PhaseCopy,
		PhaseVerify,
		PhaseCompleted,
	}
	phaseIdx := 0
	for _, ev := range events {
		if phaseIdx < len(wantPhases) && ev.Phase == wantPhases[phaseIdx] {
			phaseIdx++
		}
	}
	if phaseIdx != len(wantPhases) {
		t.Errorf("missing phases: got through index %d of %v, events: %v", phaseIdx, wantPhases, events)
	}
}

func TestProgressCallbackNilDoesNotPanic(t *testing.T) {
	src, dst := cancellationFixture(t)
	// No ProgressCallback and no ProgressFn — must not panic.
	_, err := Move(MoveOptions{Source: src, Destination: dst})
	if err != nil {
		t.Fatalf("Move without progress callbacks: %v", err)
	}
}

func TestProgressEmitterRawLineFallback(t *testing.T) {
	var rawLines []string
	var structured []ProgressEvent
	p := &progressEmitter{
		structured: func(ev ProgressEvent) { structured = append(structured, ev) },
		raw:        func(line string) { rawLines = append(rawLines, line) },
	}
	p.emit(ProgressEvent{Phase: PhaseCopy, Message: "hello"})
	if len(structured) != 1 {
		t.Errorf("structured: got %d events, want 1", len(structured))
	}
	if len(rawLines) != 1 || rawLines[0] != "hello" {
		t.Errorf("raw: got %v, want [hello]", rawLines)
	}
	// Event with empty message should not produce a raw line.
	p.emit(ProgressEvent{Phase: PhaseVerify})
	if len(rawLines) != 1 {
		t.Errorf("raw after empty message: got %d lines, want 1", len(rawLines))
	}
}

func TestParseRsyncProgressLine(t *testing.T) {
	tests := []struct {
		line      string
		wantBytes int64
		wantOK    bool
	}{
		{"     1,234  45%  123.45kB/s    0:00:42", 1234, true},
		{"     1,234 100%  123.45kB/s    0:00:00", 1234, true},
		{"         0   0%    0.00kB/s    0:00:00", 0, true},
		{"  1048576 100%  2.00MB/s    0:00:01", 1048576, true},
		{"file.txt", 0, false},
		{"sending incremental file list", 0, false},
		{"", 0, false},
		{"rsync: some error", 0, false},
	}
	for _, tt := range tests {
		got, ok := parseRsyncProgressLine(tt.line)
		if ok != tt.wantOK {
			t.Errorf("parseRsyncProgressLine(%q) ok=%v, want %v", tt.line, ok, tt.wantOK)
			continue
		}
		if ok && got != tt.wantBytes {
			t.Errorf("parseRsyncProgressLine(%q) = %d, want %d", tt.line, got, tt.wantBytes)
		}
	}
}

func TestManifestTotals(t *testing.T) {
	m := map[string]manifestEntry{
		".":          {Kind: "dir"},
		"file1.txt":  {Kind: "file", Size: 100},
		"file2.txt":  {Kind: "file", Size: 200},
		"subdir":     {Kind: "dir"},
		"sub/f.txt":  {Kind: "file", Size: 50},
		"link":       {Kind: "symlink", Link: "/target"},
	}
	bytes, files := manifestTotals(m)
	if bytes != 350 {
		t.Errorf("bytes = %d, want 350", bytes)
	}
	if files != 6 {
		t.Errorf("files = %d, want 6", files)
	}
}
