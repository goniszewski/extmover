package monitor

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"extmover/internal/mover"
	"extmover/internal/registry"
)

// moveMonitorFixture pins HOME to a disposable dir, builds a small source
// tree and moves it to a synthetic external volume with mover.Move, so the
// entry carries a real stored manifest — the same fixture shape the mover
// package's own drift tests use. It returns the registered entry; after
// Move, entry.Source is a symlink to entry.ExternalPath.
func moveMonitorFixture(t *testing.T, home, name string) *registry.Entry {
	t.Helper()
	src := filepath.Join(home, "src", name)
	if err := os.MkdirAll(filepath.Join(src, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "doc.txt"), []byte("payload\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "sub", "nested.txt"), []byte("nested\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(home, "Volumes", "TestDisk", name)
	entry, err := mover.Move(mover.MoveOptions{Source: src, Destination: dst})
	if err != nil {
		t.Fatalf("Move %s: %v", name, err)
	}
	return entry
}

// corruptExternalByte flips one byte of the external copy's doc.txt
// without changing its size — the drift only a content hash can catch.
func corruptExternalByte(t *testing.T, externalPath string) {
	t.Helper()
	p := filepath.Join(externalPath, "doc.txt")
	data, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	data[0] ^= 0xFF
	if err := os.WriteFile(p, data, 0o644); err != nil {
		t.Fatal(err)
	}
}

// TestScanOnceDetectsExternalDrift is the acceptance test for real
// detection: after a verified move, a same-size byte flip in the external
// copy must surface as an external-drift conflict on ScanOnce.
func TestScanOnceDetectsExternalDrift(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	entry := moveMonitorFixture(t, home, "item")

	corruptExternalByte(t, entry.ExternalPath)
	corrupted, err := os.ReadFile(filepath.Join(entry.ExternalPath, "doc.txt"))
	if err != nil {
		t.Fatal(err)
	}

	m := New(WithRegistryLoader(testRegistry(entry)))
	conflicts, err := m.ScanOnce()
	if err != nil {
		t.Fatal(err)
	}
	if len(conflicts) != 1 {
		t.Fatalf("expected exactly 1 conflict, got %d: %+v", len(conflicts), conflicts)
	}
	c := conflicts[0]
	if c.Type != ConflictExternalDrift {
		t.Errorf("Type = %q, want %q", c.Type, ConflictExternalDrift)
	}
	if c.Entry.ID != entry.ID {
		t.Errorf("conflict for wrong entry: %q, want %q", c.Entry.ID, entry.ID)
	}
	if !strings.Contains(c.Detail, "doc.txt") {
		t.Errorf("Detail %q should name the drifted path", c.Detail)
	}
	if !strings.Contains(c.Detail, "1 changed") {
		t.Errorf("Detail %q should carry the drift counts", c.Detail)
	}

	// The scan is read-only: the corrupted external file is untouched.
	after, err := os.ReadFile(filepath.Join(entry.ExternalPath, "doc.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if string(corrupted) != string(after) {
		t.Error("ScanOnce modified the external copy")
	}
}

// TestScanOnceNoDriftWhenExternalUnmodified is the negative control: an
// unmodified external copy must produce no external-drift conflict.
func TestScanOnceNoDriftWhenExternalUnmodified(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	entry := moveMonitorFixture(t, home, "item")

	m := New(WithRegistryLoader(testRegistry(entry)))
	conflicts, err := m.ScanOnce()
	if err != nil {
		t.Fatal(err)
	}
	if len(conflicts) != 0 {
		t.Errorf("unmodified external copy must not drift, got: %+v", conflicts)
	}
}

// TestScanOnceSkipsEntryWithoutStoredManifest pins the chosen behavior for
// entries with no baseline (pre-manifest moves, imports): the absence of a
// baseline is not drift, so the monitor stays silent instead of crying
// wolf on every imported entry. extmover verify surfaces the missing
// baseline when the user explicitly inspects the entry.
func TestScanOnceSkipsEntryWithoutStoredManifest(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	entry := moveMonitorFixture(t, home, "item")

	if err := os.Remove(mover.ManifestPath(entry.ID)); err != nil {
		t.Fatal(err)
	}
	// Corrupt the copy too: with no baseline there is nothing to compare
	// against, and the monitor must still not invent a drift conflict.
	corruptExternalByte(t, entry.ExternalPath)

	m := New(WithRegistryLoader(testRegistry(entry)))
	conflicts, err := m.ScanOnce()
	if err != nil {
		t.Fatal(err)
	}
	if len(conflicts) != 0 {
		t.Errorf("entry without a stored manifest must not emit drift, got: %+v", conflicts)
	}
}

// TestScanOnceSkipsForeignManifest pins the chosen behavior for a manifest
// copied from another entry: that is a baseline-integrity failure, not
// content drift. The monitor refuses to hold the external copy to another
// entry's baseline and stays silent; extmover verify fails loudly with the
// identity mismatch, and restore/undo refuse via the stored-manifest gate.
func TestScanOnceSkipsForeignManifest(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	entryA := moveMonitorFixture(t, home, "a")
	entryB := moveMonitorFixture(t, home, "b")

	foreign, err := os.ReadFile(mover.ManifestPath(entryA.ID))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(mover.ManifestPath(entryB.ID), foreign, 0o644); err != nil {
		t.Fatal(err)
	}
	// Corrupt B's copy as well: the identity refusal happens before any
	// comparison, so even real content differences must not be reported
	// against a baseline the monitor refuses to trust.
	corruptExternalByte(t, entryB.ExternalPath)

	m := New(WithRegistryLoader(testRegistry(entryA, entryB)))
	conflicts, err := m.ScanOnce()
	if err != nil {
		t.Fatal(err)
	}
	if len(conflicts) != 0 {
		t.Errorf("foreign manifest must not emit external-drift, got: %+v", conflicts)
	}
}

// TestPlanResolutionExternalDrift asserts the resolution plan for real
// external-drift detection is manual-only and preserves both sides: no
// command to auto-run, no step that deletes data, and the verify /
// re-baseline hints carry the entry's real source path.
func TestPlanResolutionExternalDrift(t *testing.T) {
	src := "/Users/test/.npm"
	c := Conflict{
		Entry: &registry.Entry{
			ID:           "entry-1",
			Source:       src,
			ExternalPath: "/Volumes/Ext/.npm",
		},
		Type:   ConflictExternalDrift,
		Detail: "1 changed, 0 missing, 0 unexpected: changed: doc.txt",
	}
	plan := PlanResolution(c)

	if !plan.PreservesBoth {
		t.Error("external-drift resolution must preserve both sides")
	}
	if plan.Command != "" {
		t.Errorf("external-drift must be manual-only, got command %q", plan.Command)
	}
	if len(plan.Steps) == 0 {
		t.Fatal("external-drift plan must have steps")
	}
	joined := strings.Join(plan.Steps, "\n")
	for _, want := range []string{
		"extmover verify " + src,
		"extmover verify " + src + " --baseline",
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("plan steps do not contain %q:\n%s", want, joined)
		}
	}
	if strings.Contains(joined, "<source>") {
		t.Errorf("plan steps must use the real source path, not a placeholder:\n%s", joined)
	}
	if strings.Contains(joined, "repair") {
		t.Errorf("external-drift plan must not recommend a repair command:\n%s", joined)
	}
}

// TestExternalDriftPlanSaysThroughLinkEditsAreNormal pins the honest
// messaging (fresh-review finding F6): the monitor cannot distinguish
// edits made through the managed symlink — ordinary use — from changes
// made directly on the volume, so the resolution plan must say that
// instead of implying the data changed behind the user's back.
func TestExternalDriftPlanSaysThroughLinkEditsAreNormal(t *testing.T) {
	entry := &registry.Entry{ID: "E-drift-msg", Source: "/Users/x/a", ExternalPath: "/Volumes/D/a"}
	c := Conflict{Entry: entry, Type: ConflictExternalDrift}
	plan := PlanResolution(c)
	joined := strings.Join(plan.Steps, "\n")
	if !strings.Contains(joined, "through the managed symlink") {
		t.Errorf("plan steps do not explain through-symlink edits: %v", plan.Steps)
	}
	if strings.Contains(joined, "behind") {
		t.Errorf("plan steps still claim the data changed behind the user's back: %v", plan.Steps)
	}
	if plan.Command != "" {
		t.Errorf("Command = %q, want empty (manual-only)", plan.Command)
	}
}
