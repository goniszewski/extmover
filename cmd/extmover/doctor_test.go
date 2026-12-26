package main

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"extmover/internal/registry"
)

// TestDoctorJSONEnvelope pins the new `doctor --json` read model: a clean
// contract envelope on stdout carrying the shared classification, the
// problem count, and the size-refresh outcome.
func TestDoctorJSONEnvelope(t *testing.T) {
	inTempHome(t)

	var buf bytes.Buffer
	if code := runDoctor(&buf, []string{"--json"}); code != 0 {
		t.Fatalf("exit = %d, want 0 for an empty registry; output:\n%s", code, buf.String())
	}
	out := buf.String()
	for _, want := range []string{`"doctor"`, `"problems": 0`, `"entries"`} {
		if !strings.Contains(out, want) {
			t.Errorf("envelope missing %s:\n%s", want, out)
		}
	}
}

// TestDoctorJSONReportsProblems pins that doctor still exits 1 when entries
// need attention, while emitting the envelope (machine consumers read the
// envelope, not just the exit code).
func TestDoctorJSONReportsProblems(t *testing.T) {
	inTempHome(t)
	_, err := registry.Mutate(func(r *registry.Registry) error {
		r.Add(&registry.Entry{
			ID:           "01K5ZQ00000000000000000DOC",
			Source:       "/nonexistent/source",
			ExternalPath: "/nonexistent/external",
			MovedAt:      time.Now(),
		})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	var buf bytes.Buffer
	if code := runDoctor(&buf, []string{"--json"}); code != 1 {
		t.Fatalf("exit = %d, want 1 with a broken entry; output:\n%s", code, buf.String())
	}
	if !strings.Contains(buf.String(), `"problems": 1`) {
		t.Errorf("envelope does not report the problem:\n%s", buf.String())
	}
}

// TestDoctorRefusesArguments pins that doctor no longer silently ignores
// its arguments: unknown flags and stray positionals are refused loudly.
func TestDoctorRefusesArguments(t *testing.T) {
	inTempHome(t)
	for _, args := range [][]string{{"--bogus"}, {"stray"}, {"--json", "stray"}} {
		var buf bytes.Buffer
		if code := runDoctor(&buf, args); code != 1 {
			t.Errorf("runDoctor(%v) exit = %d, want 1", args, code)
		}
	}
}
