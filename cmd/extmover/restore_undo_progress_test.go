package main

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"extmover/internal/contract"
	"extmover/internal/mover"
)

// The macOS app's write seam (macos/App/CLIRunner.swift WriteCommand)
// sends `restore <src> --json --progress-json` and
// `undo --apply --json --progress-json`. These tests pin that exact argv:
// before this fix the CLI refused --progress-json for both commands, so
// every restore and undo started from the app failed with a usage error.

func restoreEnvelope(t *testing.T, out []byte) restorePayload {
	t.Helper()
	cmd, payload, err := contract.DecodeEnvelope(out)
	if err != nil {
		t.Fatalf("DecodeEnvelope: %v (%.200s)", err, out)
	}
	if cmd != "restore" {
		t.Fatalf("cmd = %q, want restore", cmd)
	}
	var p restorePayload
	if err := json.Unmarshal(payload, &p); err != nil {
		t.Fatal(err)
	}
	return p
}

func phaseSet(events []mover.ProgressEvent) map[mover.ProgressPhase]bool {
	seen := map[mover.ProgressPhase]bool{}
	for _, ev := range events {
		seen[ev.Phase] = true
	}
	return seen
}

func TestRestoreProgressJSONEmitsPhaseEvents(t *testing.T) {
	src, _ := restoreFixture(t)

	var stdout bytes.Buffer
	var code int
	stderr := captureStderr(t, func() {
		// Exact argv the app's WriteCommand.restore assembles.
		code = runRestore(&stdout, []string{src, "--json", "--progress-json"})
	})
	if code != 0 {
		t.Fatalf("restore exit = %d, want 0; stderr: %s", code, stderr)
	}

	p := restoreEnvelope(t, stdout.Bytes())
	if !p.Admissible || p.Error != "" {
		t.Fatalf("envelope = %+v, want admissible with no error", p)
	}

	events := decodeProgressLines(t, stderr)
	phases := phaseSet(events)
	for _, want := range []mover.ProgressPhase{
		mover.PhaseManifest, mover.PhaseCopy, mover.PhaseVerify, mover.PhaseCompleted,
	} {
		if !phases[want] {
			t.Errorf("no %q progress event on stderr; got phases %v", want, phases)
		}
	}
}

func TestRestoreProgressJSONFlagBeforeSource(t *testing.T) {
	src, _ := restoreFixture(t)

	var stdout bytes.Buffer
	var code int
	stderr := captureStderr(t, func() {
		code = runRestore(&stdout, []string{"--progress-json", "--json", src})
	})
	if code != 0 {
		t.Fatalf("restore exit = %d, want 0; stderr: %s", code, stderr)
	}
	if events := decodeProgressLines(t, stderr); len(events) == 0 {
		t.Fatal("no progress events emitted with --progress-json before the source")
	}
}

func TestRestoreWithoutProgressJSONKeepsStderrClean(t *testing.T) {
	src, _ := restoreFixture(t)

	var stdout bytes.Buffer
	var code int
	stderr := captureStderr(t, func() {
		code = runRestore(&stdout, []string{src, "--json"})
	})
	if code != 0 {
		t.Fatalf("restore exit = %d, want 0; stderr: %s", code, stderr)
	}
	if strings.Contains(stderr, `"phase"`) {
		t.Fatalf("stderr carries progress events without --progress-json: %q", stderr)
	}
}

func TestParseRestoreArgsProgressJSON(t *testing.T) {
	tests := []struct {
		name    string
		args    []string
		want    bool
		wantErr bool
	}{
		{name: "absent", args: []string{"/src"}, want: false},
		{name: "after source", args: []string{"/src", "--progress-json"}, want: true},
		{name: "before source", args: []string{"--progress-json", "/src"}, want: true},
		{name: "equals form", args: []string{"/src", "--progress-json=true"}, want: true},
		{name: "single dash", args: []string{"/src", "-progress-json"}, want: true},
		{name: "duplicate refused", args: []string{"/src", "--progress-json", "--progress-json"}, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rf, err := parseRestoreArgs(tt.args)
			if tt.wantErr {
				if err == nil {
					t.Fatalf("parseRestoreArgs(%q) returned no error", tt.args)
				}
				return
			}
			if err != nil {
				t.Fatalf("parseRestoreArgs(%q) error = %v", tt.args, err)
			}
			if rf.progressJSON != tt.want {
				t.Fatalf("progressJSON = %v, want %v", rf.progressJSON, tt.want)
			}
		})
	}
}

func TestUndoProgressJSONEmitsPhaseEvents(t *testing.T) {
	pinClock(t)
	runUndoFixture(t)

	var stdout bytes.Buffer
	var code int
	stderr := captureStderr(t, func() {
		// Exact argv the app's WriteCommand.undo assembles.
		code = runUndo(&stdout, []string{"--apply", "--json", "--progress-json"})
	})
	if code != 0 {
		t.Fatalf("undo exit = %d, want 0; stderr: %s", code, stderr)
	}

	p := decodeUndoEnvelope(t, stdout.Bytes())
	if !p.Admissible || p.Error != "" {
		t.Fatalf("envelope = %+v, want admissible with no error", p)
	}

	events := decodeProgressLines(t, stderr)
	phases := phaseSet(events)
	for _, want := range []mover.ProgressPhase{
		mover.PhaseManifest, mover.PhaseCopy, mover.PhaseVerify, mover.PhaseCompleted,
	} {
		if !phases[want] {
			t.Errorf("no %q progress event on stderr; got phases %v", want, phases)
		}
	}
}

func TestUndoWithoutProgressJSONKeepsStderrClean(t *testing.T) {
	pinClock(t)
	runUndoFixture(t)

	var stdout bytes.Buffer
	var code int
	stderr := captureStderr(t, func() {
		code = runUndo(&stdout, []string{"--apply", "--json"})
	})
	if code != 0 {
		t.Fatalf("undo exit = %d, want 0; stderr: %s", code, stderr)
	}
	if strings.Contains(stderr, `"phase"`) {
		t.Fatalf("stderr carries progress events without --progress-json: %q", stderr)
	}
}

func TestParseUndoArgsProgressJSON(t *testing.T) {
	uf, err := parseUndoArgs([]string{"--apply", "--json", "--progress-json"})
	if err != nil {
		t.Fatalf("parseUndoArgs error = %v", err)
	}
	if !uf.progressJSON || !uf.apply || !uf.asJSON {
		t.Fatalf("parseUndoArgs = %+v, want apply+json+progressJSON", uf)
	}
}
