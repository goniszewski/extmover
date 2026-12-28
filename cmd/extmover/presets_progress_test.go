package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"extmover/internal/mover"
)

// presetsHome builds a fake HOME with two detected presets:
//
//	$HOME/.npm/cache.bin                   64 bytes  (npm-cache)
//	$HOME/Library/Caches/Homebrew/a.bin   128 bytes  (homebrew-cache)
func presetsHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	write := func(rel string, size int) {
		p := filepath.Join(home, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, make([]byte, size), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(".npm/cache.bin", 64)
	write("Library/Caches/Homebrew/a.bin", 128)
	return home
}

// decodeProgressLines parses every stderr line as one NDJSON ProgressEvent.
func decodeProgressLines(t *testing.T, stderr string) []mover.ProgressEvent {
	t.Helper()
	var events []mover.ProgressEvent
	for _, line := range strings.Split(strings.TrimSpace(stderr), "\n") {
		if line == "" {
			continue
		}
		var ev mover.ProgressEvent
		if err := json.Unmarshal([]byte(line), &ev); err != nil {
			t.Fatalf("stderr line is not a ProgressEvent: %q: %v", line, err)
		}
		events = append(events, ev)
	}
	return events
}

func TestPresetsSizesProgressJSONEmitsPerCandidateEvents(t *testing.T) {
	t.Setenv("HOME", presetsHome(t))

	var stdout bytes.Buffer
	var stderr string
	code := 0
	stderr = captureStderr(t, func() {
		code = runPresets(&stdout, []string{"--json", "--detected", "--sizes", "--progress-json"})
	})
	if code != 0 {
		t.Fatalf("runPresets exit = %d, want 0; stderr: %s", code, stderr)
	}

	// The envelope on stdout is untouched by progress: still one clean
	// v1 presets payload with measured sizes.
	var payload presetsPayload
	if err := json.Unmarshal(stdout.Bytes(), &payload); err != nil {
		t.Fatalf("stdout is not a presets envelope: %v", err)
	}
	if len(payload.Detected) != 2 {
		t.Fatalf("detected = %d, want 2", len(payload.Detected))
	}
	sizes := map[string]int64{}
	for _, d := range payload.Detected {
		sizes[d.ID] = d.SizeBytes
	}
	if sizes["npm-cache"] != 64 || sizes["homebrew-cache"] != 128 {
		t.Fatalf("measured sizes = %v, want npm-cache=64 homebrew-cache=128", sizes)
	}

	// Progress: an opening event, one event per candidate as its walk
	// starts, and a completed event — all on stderr, never stdout.
	events := decodeProgressLines(t, stderr)
	if len(events) != 4 {
		t.Fatalf("progress events = %d, want 4 (open + 2 candidates + completed): %v", len(events), events)
	}
	if events[0].Phase != mover.PhaseMeasuring || events[0].FilesDone != 0 || events[0].FilesTotal != 2 {
		t.Fatalf("opening event = %+v, want measuring 0/2", events[0])
	}
	for i, ev := range events[1:3] {
		if ev.Phase != mover.PhaseMeasuring {
			t.Fatalf("candidate event %d phase = %q, want measuring", i, ev.Phase)
		}
		if ev.FilesDone != int64(i) || ev.FilesTotal != 2 {
			t.Fatalf("candidate event %d counts = %d/%d, want %d/2", i, ev.FilesDone, ev.FilesTotal, i)
		}
		if ev.CurrentFile == "" || ev.Message == "" {
			t.Fatalf("candidate event %d carries no current file/name: %+v", i, ev)
		}
	}
	last := events[3]
	if last.Phase != mover.PhaseCompleted || last.FilesDone != 2 || last.FilesTotal != 2 {
		t.Fatalf("final event = %+v, want completed 2/2", last)
	}
}

func TestPresetsProgressJSONWithoutSizesRefused(t *testing.T) {
	// No silent no-ops: --progress-json without --sizes used to be
	// accepted and ignored (no measurement runs, so no events could ever
	// be emitted). The CLI now refuses the combination loudly.
	t.Setenv("HOME", presetsHome(t))

	var stdout bytes.Buffer
	var code int
	stderr := captureStderr(t, func() {
		code = runPresets(&stdout, []string{"--json", "--detected", "--progress-json"})
	})
	if code != 1 {
		t.Fatalf("runPresets exit = %d, want 1", code)
	}
	if !strings.Contains(stderr, "requires --sizes") {
		t.Fatalf("stderr %q does not explain the refusal", stderr)
	}
}

func TestPresetsSizesWithoutProgressJSONKeepsStderrClean(t *testing.T) {
	t.Setenv("HOME", presetsHome(t))

	var stdout bytes.Buffer
	var code int
	stderr := captureStderr(t, func() {
		code = runPresets(&stdout, []string{"--json", "--detected", "--sizes"})
	})
	if code != 0 {
		t.Fatalf("runPresets exit = %d, want 0", code)
	}
	if strings.TrimSpace(stderr) != "" {
		t.Fatalf("without --progress-json stderr must stay clean, got: %q", stderr)
	}
}
