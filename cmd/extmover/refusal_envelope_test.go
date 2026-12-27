package main

import (
	"bytes"
	"os"
	"strings"
	"testing"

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
