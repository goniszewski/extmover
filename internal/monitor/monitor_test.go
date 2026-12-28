package monitor

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"extmover/internal/registry"
)

func testRegistry(entries ...*registry.Entry) func() (*registry.Registry, error) {
	return func() (*registry.Registry, error) {
		return &registry.Registry{Entries: entries}, nil
	}
}

func TestScanOnceHealthyEntry(t *testing.T) {
	// Pin HOME: a healthy entry now reaches the stored-manifest drift
	// check, which must never read the real registry dir.
	t.Setenv("HOME", t.TempDir())
	dir := t.TempDir()
	extDir := filepath.Join(dir, "external")
	srcDir := filepath.Join(dir, "source")

	// Create external data.
	if err := os.MkdirAll(extDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(extDir, "file.txt"), []byte("data"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Create symlink at source pointing to external.
	if err := os.MkdirAll(filepath.Dir(srcDir), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(extDir, srcDir); err != nil {
		t.Fatal(err)
	}

	entry := &registry.Entry{
		ID:           "test-1",
		Source:       srcDir,
		ExternalPath: extDir,
	}

	m := New(WithRegistryLoader(testRegistry(entry)))
	conflicts, err := m.ScanOnce()
	if err != nil {
		t.Fatal(err)
	}
	if len(conflicts) != 0 {
		t.Errorf("healthy entry should have no conflicts, got: %v", conflicts)
	}
}

func TestScanOnceSymlinkReplaced(t *testing.T) {
	dir := t.TempDir()
	extDir := filepath.Join(dir, "external")
	srcDir := filepath.Join(dir, "source")

	// Create external data.
	if err := os.MkdirAll(extDir, 0o755); err != nil {
		t.Fatal(err)
	}

	// Create a REAL directory at source (simulating app update replacing symlink).
	if err := os.MkdirAll(srcDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srcDir, "new-data.txt"), []byte("new"), 0o644); err != nil {
		t.Fatal(err)
	}

	entry := &registry.Entry{
		ID:           "test-2",
		Source:       srcDir,
		ExternalPath: extDir,
	}

	m := New(WithRegistryLoader(testRegistry(entry)))
	conflicts, err := m.ScanOnce()
	if err != nil {
		t.Fatal(err)
	}
	if len(conflicts) != 1 {
		t.Fatalf("expected 1 conflict, got %d", len(conflicts))
	}
	if conflicts[0].Type != ConflictSymlinkReplaced {
		t.Errorf("Type = %q, want %q", conflicts[0].Type, ConflictSymlinkReplaced)
	}
	if conflicts[0].SourceState != "directory" {
		t.Errorf("SourceState = %q, want directory", conflicts[0].SourceState)
	}
}

func TestScanOnceSymlinkRetargeted(t *testing.T) {
	dir := t.TempDir()
	extDir := filepath.Join(dir, "external")
	otherDir := filepath.Join(dir, "other")
	srcDir := filepath.Join(dir, "source")

	os.MkdirAll(extDir, 0o755)
	os.MkdirAll(otherDir, 0o755)

	// Symlink points to wrong target.
	if err := os.Symlink(otherDir, srcDir); err != nil {
		t.Fatal(err)
	}

	entry := &registry.Entry{
		ID:           "test-3",
		Source:       srcDir,
		ExternalPath: extDir,
	}

	m := New(WithRegistryLoader(testRegistry(entry)))
	conflicts, err := m.ScanOnce()
	if err != nil {
		t.Fatal(err)
	}
	if len(conflicts) != 1 {
		t.Fatalf("expected 1 conflict, got %d", len(conflicts))
	}
	if conflicts[0].Type != ConflictSymlinkRetargeted {
		t.Errorf("Type = %q, want %q", conflicts[0].Type, ConflictSymlinkRetargeted)
	}
}

func TestScanOnceSymlinkMissing(t *testing.T) {
	dir := t.TempDir()
	extDir := filepath.Join(dir, "external")
	srcDir := filepath.Join(dir, "nonexistent")

	os.MkdirAll(extDir, 0o755)
	// Don't create srcDir — it's missing.

	entry := &registry.Entry{
		ID:           "test-4",
		Source:       srcDir,
		ExternalPath: extDir,
	}

	m := New(WithRegistryLoader(testRegistry(entry)))
	conflicts, err := m.ScanOnce()
	if err != nil {
		t.Fatal(err)
	}
	if len(conflicts) != 1 {
		t.Fatalf("expected 1 conflict, got %d", len(conflicts))
	}
	if conflicts[0].Type != ConflictSymlinkMissing {
		t.Errorf("Type = %q, want %q", conflicts[0].Type, ConflictSymlinkMissing)
	}
}

func TestScanOnceExternalMissing(t *testing.T) {
	dir := t.TempDir()
	extDir := filepath.Join(dir, "nonexistent-external")
	srcDir := filepath.Join(dir, "source")

	// Create symlink pointing to nonexistent external.
	if err := os.Symlink(extDir, srcDir); err != nil {
		t.Fatal(err)
	}

	entry := &registry.Entry{
		ID:           "test-5",
		Source:       srcDir,
		ExternalPath: extDir,
	}

	m := New(WithRegistryLoader(testRegistry(entry)))
	conflicts, err := m.ScanOnce()
	if err != nil {
		t.Fatal(err)
	}
	if len(conflicts) != 1 {
		t.Fatalf("expected 1 conflict, got %d", len(conflicts))
	}
	if conflicts[0].Type != ConflictExternalMissing {
		t.Errorf("Type = %q, want %q", conflicts[0].Type, ConflictExternalMissing)
	}
}

func TestScanOnceMultipleEntries(t *testing.T) {
	// Pin HOME: entry 1 is healthy and reaches the stored-manifest
	// drift check, which must never read the real registry dir.
	t.Setenv("HOME", t.TempDir())
	dir := t.TempDir()

	// Entry 1: healthy.
	ext1 := filepath.Join(dir, "ext1")
	src1 := filepath.Join(dir, "src1")
	os.MkdirAll(ext1, 0o755)
	os.Symlink(ext1, src1)

	// Entry 2: symlink replaced.
	ext2 := filepath.Join(dir, "ext2")
	src2 := filepath.Join(dir, "src2")
	os.MkdirAll(ext2, 0o755)
	os.MkdirAll(src2, 0o755) // real dir, not symlink

	// Entry 3: external missing.
	ext3 := filepath.Join(dir, "nonexistent")
	src3 := filepath.Join(dir, "src3")
	os.Symlink(ext3, src3)

	entries := []*registry.Entry{
		{ID: "1", Source: src1, ExternalPath: ext1},
		{ID: "2", Source: src2, ExternalPath: ext2},
		{ID: "3", Source: src3, ExternalPath: ext3},
	}

	m := New(WithRegistryLoader(testRegistry(entries...)))
	conflicts, err := m.ScanOnce()
	if err != nil {
		t.Fatal(err)
	}
	if len(conflicts) != 2 {
		t.Errorf("expected 2 conflicts (entries 2 and 3), got %d: %v", len(conflicts), conflicts)
	}
}

func TestScanOnceRegistryError(t *testing.T) {
	m := New(WithRegistryLoader(func() (*registry.Registry, error) {
		return nil, os.ErrNotExist
	}))
	_, err := m.ScanOnce()
	if err == nil {
		t.Error("expected error when registry load fails")
	}
}

func TestMonitorStartStop(t *testing.T) {
	dir := t.TempDir()
	extDir := filepath.Join(dir, "external")
	srcDir := filepath.Join(dir, "source")
	os.MkdirAll(extDir, 0o755)
	os.MkdirAll(srcDir, 0o755) // real dir = conflict

	entry := &registry.Entry{ID: "1", Source: srcDir, ExternalPath: extDir}

	m := New(
		WithInterval(50*time.Millisecond),
		WithRegistryLoader(testRegistry(entry)),
	)

	ctx, cancel := context.WithCancel(context.Background())
	ch := m.Start(ctx)

	// Should receive conflicts within a reasonable time.
	select {
	case conflicts := <-ch:
		if len(conflicts) == 0 {
			t.Error("expected conflicts on first scan")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for conflicts")
	}

	cancel()
	// Channel should close after cancellation.
	select {
	case _, ok := <-ch:
		if ok {
			// May receive one more batch before close; that's fine.
			<-ch // drain
		}
	case <-time.After(2 * time.Second):
		t.Fatal("channel did not close after cancel")
	}
}

func TestPlanResolutionSymlinkReplaced(t *testing.T) {
	c := Conflict{
		Entry: &registry.Entry{
			Source:       "/Users/test/.npm",
			ExternalPath: "/Volumes/Ext/.npm",
		},
		Type:        ConflictSymlinkReplaced,
		SourceState: "directory",
	}
	plan := PlanResolution(c)
	if !plan.PreservesBoth {
		t.Error("symlink-replaced resolution should preserve both sides")
	}
	if len(plan.Steps) == 0 {
		t.Error("should have resolution steps")
	}
	if plan.Command == "" {
		t.Error("should have a command")
	}
	// Steps should mention preserving the new data.
	found := false
	for _, s := range plan.Steps {
		if strings.Contains(s, "aside") || strings.Contains(s, "backup") || strings.Contains(s, "merge") {
			found = true
		}
	}
	if !found {
		t.Error("steps should mention preserving new data")
	}
}

func TestPlanResolutionExternalMissing(t *testing.T) {
	c := Conflict{
		Entry: &registry.Entry{
			Source:       "/Users/test/.npm",
			ExternalPath: "/Volumes/Ext/.npm",
		},
		Type: ConflictExternalMissing,
	}
	plan := PlanResolution(c)
	// External missing can't preserve both sides (data is gone).
	if plan.PreservesBoth {
		t.Error("external-missing should not claim to preserve both sides")
	}
	// Should warn against deleting the symlink.
	found := false
	for _, s := range plan.Steps {
		if strings.Contains(s, "Do NOT delete") || strings.Contains(s, "do not delete") {
			found = true
		}
	}
	if !found {
		t.Error("steps should warn against deleting the symlink")
	}
}

func TestPlanResolutionAllTypes(t *testing.T) {
	types := []ConflictType{
		ConflictSymlinkReplaced,
		ConflictSymlinkRetargeted,
		ConflictSymlinkMissing,
		ConflictExternalMissing,
		ConflictExternalDrift,
	}
	for _, ct := range types {
		c := Conflict{
			Entry: &registry.Entry{Source: "/src", ExternalPath: "/ext"},
			Type:  ct,
		}
		plan := PlanResolution(c)
		if len(plan.Steps) == 0 {
			t.Errorf("type %q: no resolution steps", ct)
		}
	}
}
