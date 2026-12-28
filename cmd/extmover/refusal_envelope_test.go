package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"extmover/internal/mover"
	"extmover/internal/registry"
)

// TestUndoNothingToUndoExitsNonZero pins the consistent refusal policy: with
// an empty registry, undo exits 1 in both modes (it used to exit 0 while the
// JSON envelope carried an error member, so scripts gating on exit codes saw
// success and envelope consumers saw failure).
func TestUndoNothingToUndoExitsNonZero(t *testing.T) {
	inTempHome(t)

	var buf bytes.Buffer
	if code := runUndo(&buf, []string{"--json"}); code != 1 {
		t.Errorf("json mode exit = %d, want 1; output:\n%s", code, buf.String())
	}
	if !strings.Contains(buf.String(), "no tracked moves to undo") {
		t.Errorf("json envelope missing the error member:\n%s", buf.String())
	}

	var buf2 bytes.Buffer
	if code := runUndo(&buf2, nil); code != 1 {
		t.Errorf("text mode exit = %d, want 1; output:\n%s", code, buf2.String())
	}
	if !strings.Contains(buf2.String(), "Nothing to undo") {
		t.Errorf("text mode output missing the explanation:\n%s", buf2.String())
	}
}

// TestRepairPlanFailureEnvelopeCarriesError pins that a repair --plan whose
// registry cannot be read emits an envelope with an error member, so a
// machine consumer cannot mistake the empty plan for a healthy empty
// registry (the exit code is 1 either way).
func TestRepairPlanFailureEnvelopeCarriesError(t *testing.T) {
	inTempHome(t)
	// Corrupt the registry file so LoadReadOnly fails.
	if err := os.MkdirAll(registry.Dir(), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(registry.Path(), []byte("{not json"), 0o644); err != nil {
		t.Fatal(err)
	}

	var buf bytes.Buffer
	if code := runRepair(&buf, []string{"--plan", "--json"}); code != 1 {
		t.Fatalf("exit = %d, want 1; output:\n%s", code, buf.String())
	}
	out := buf.String()
	if !strings.Contains(out, `"error"`) {
		t.Errorf("envelope missing the error member:\n%s", out)
	}
	if !strings.Contains(out, "registry") {
		t.Errorf("envelope error does not name the unreadable registry:\n%s", out)
	}
}

// TestRepairPlanHealthyEnvelopeHasNoError is the negative control: a healthy
// empty registry produces a plan envelope without an error member and exit 0.
func TestRepairPlanHealthyEnvelopeHasNoError(t *testing.T) {
	inTempHome(t)

	var buf bytes.Buffer
	if code := runRepair(&buf, []string{"--plan", "--json"}); code != 0 {
		t.Fatalf("exit = %d, want 0; output:\n%s", code, buf.String())
	}
	if strings.Contains(buf.String(), `"error"`) {
		t.Errorf("healthy envelope unexpectedly carries an error member:\n%s", buf.String())
	}
}

// TestRepairPlanFailureTextModeSaysUnavailable pins the text-mode twin of
// TestRepairPlanFailureEnvelopeCarriesError (fresh-review finding): with an
// unreadable registry, repair --plan in text mode used to print "the
// registry has no tracked entries" — presenting a broken read model as a
// healthy empty registry — while only the JSON envelope carried the error.
func TestRepairPlanFailureTextModeSaysUnavailable(t *testing.T) {
	inTempHome(t)
	if err := os.MkdirAll(registry.Dir(), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(registry.Path(), []byte("{not json"), 0o644); err != nil {
		t.Fatal(err)
	}

	var buf bytes.Buffer
	if code := runRepair(&buf, []string{"--plan"}); code != 1 {
		t.Fatalf("exit = %d, want 1; output:\n%s", code, buf.String())
	}
	out := buf.String()
	if strings.Contains(out, "no tracked entries") {
		t.Errorf("text mode presented the unreadable registry as an empty one:\n%s", out)
	}
	if !strings.Contains(out, "unavailable") || !strings.Contains(out, "registry") {
		t.Errorf("text mode did not name the unreadable state:\n%s", out)
	}
}

// TestRepairPlanHealthyTextModeUnaffected is the negative control: a
// healthy empty registry still prints the normal empty-plan line, exit 0.
func TestRepairPlanHealthyTextModeUnaffected(t *testing.T) {
	inTempHome(t)

	var buf bytes.Buffer
	if code := runRepair(&buf, []string{"--plan"}); code != 0 {
		t.Fatalf("exit = %d, want 0; output:\n%s", code, buf.String())
	}
	if !strings.Contains(buf.String(), "no tracked entries") {
		t.Errorf("healthy empty registry no longer prints the empty-plan line:\n%s", buf.String())
	}
}

// TestRunRestoreJSONReportsOutcomeAndWarnings pins the structured warning
// channel end to end (fresh-review finding: retained-copy outcomes went
// only to stderr, and the restore envelope's kept_copy echoed the
// requested --keep flag rather than the outcome). The engine's WarningFn
// and Outcome now flow into the envelope: warnings as an array, kept_copy
// as what actually happened.
func TestRunRestoreJSONReportsOutcomeAndWarnings(t *testing.T) {
	inTempHome(t)
	root := t.TempDir()
	src := filepath.Join(root, "item")
	ext := filepath.Join(root, "Vol", "item")
	if _, err := registry.Mutate(func(r *registry.Registry) error {
		r.Add(&registry.Entry{ID: "01K5ZQ00000000000000000001", Source: src, ExternalPath: ext, DiskUUID: "V-1", DiskName: "Vol"})
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	t.Run("retained copy reported as outcome with warnings", func(t *testing.T) {
		pinMoverSeams(t, nil, func(opts mover.RestoreOptions) error {
			opts.WarningFn("external copy retained at " + ext + " per --keep; the entry is now untracked")
			opts.Outcome.ExternalRetained = true
			return nil
		}, nil)

		var buf bytes.Buffer
		if code := runRestore(&buf, []string{"--json", src}); code != 0 {
			t.Fatalf("exit = %d, want 0; output:\n%s", code, buf.String())
		}
		var envelope map[string]any
		if err := json.Unmarshal(buf.Bytes(), &envelope); err != nil {
			t.Fatalf("not a JSON envelope: %v\n%s", err, buf.String())
		}
		if envelope["kept_copy"] != true {
			t.Errorf("kept_copy = %v, want true (the outcome, not the request)", envelope["kept_copy"])
		}
		warnings, ok := envelope["warnings"].([]any)
		if !ok || len(warnings) != 1 {
			t.Fatalf("warnings = %v, want one entry", envelope["warnings"])
		}
		if !strings.Contains(warnings[0].(string), "retained") {
			t.Errorf("warning = %q, want the retained-copy warning", warnings[0])
		}
	})

	t.Run("clean removal reports kept_copy false and no warnings", func(t *testing.T) {
		pinMoverSeams(t, nil, func(opts mover.RestoreOptions) error { return nil }, nil)

		var buf bytes.Buffer
		if code := runRestore(&buf, []string{"--json", src}); code != 0 {
			t.Fatalf("exit = %d, want 0; output:\n%s", code, buf.String())
		}
		var envelope map[string]any
		if err := json.Unmarshal(buf.Bytes(), &envelope); err != nil {
			t.Fatalf("not a JSON envelope: %v\n%s", err, buf.String())
		}
		if envelope["kept_copy"] != false {
			t.Errorf("kept_copy = %v, want false", envelope["kept_copy"])
		}
		if _, present := envelope["warnings"]; present {
			t.Errorf("warnings present on a clean restore: %v", envelope["warnings"])
		}
	})
}

// TestRunUndoJSONReportsOutcomeAndWarnings pins the undo side: the undo
// envelope previously had no kept_copy field at all, so a copy retained
// by detected drift was invisible to machine consumers.
func TestRunUndoJSONReportsOutcomeAndWarnings(t *testing.T) {
	inTempHome(t)
	root := t.TempDir()
	src := filepath.Join(root, "item")
	ext := filepath.Join(root, "Vol", "item")
	// Real post-move state so PlanUndo is admissible: the external copy
	// exists and the source is the symlink the move left behind.
	if err := os.MkdirAll(ext, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ext, "file.txt"), []byte("data"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(ext, src); err != nil {
		t.Fatal(err)
	}
	if _, err := registry.Mutate(func(r *registry.Registry) error {
		r.Add(&registry.Entry{ID: "01K5ZQ00000000000000000001", Source: src, ExternalPath: ext, DiskUUID: "V-1", DiskName: "Vol"})
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	pinMoverSeams(t, nil, nil, func(opts mover.UndoOptions) error {
		opts.WarningFn("external copy " + ext + " changed during the undo; leaving it in place")
		opts.Outcome.ExternalRetained = true
		return nil
	})

	var buf bytes.Buffer
	if code := runUndo(&buf, []string{"--json"}); code != 0 {
		t.Fatalf("exit = %d, want 0; output:\n%s", code, buf.String())
	}
	var envelope map[string]any
	if err := json.Unmarshal(buf.Bytes(), &envelope); err != nil {
		t.Fatalf("not a JSON envelope: %v\n%s", err, buf.String())
	}
	if envelope["kept_copy"] != true {
		t.Errorf("kept_copy = %v, want true", envelope["kept_copy"])
	}
	warnings, ok := envelope["warnings"].([]any)
	if !ok || len(warnings) != 1 || !strings.Contains(warnings[0].(string), "changed during the undo") {
		t.Errorf("warnings = %v, want the drift warning", envelope["warnings"])
	}
}
