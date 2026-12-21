package main

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	"extmover/internal/disks"
	"extmover/internal/journal"
	"extmover/internal/monitor"
	"extmover/internal/registry"
)

// TestResolveSimpleConflictsOnlyTargetsSymlinkMissing verifies the opt-in
// automatic resolution touches exactly one conflict type: symlink-missing.
// Every other type — replaced, retargeted, external-missing, external-drift
// — must be reported and left for manual resolution, never applied.
func TestResolveSimpleConflictsOnlyTargetsSymlinkMissing(t *testing.T) {
	entry := func(source string) *registry.Entry {
		return &registry.Entry{ID: "E-" + source, Source: source, ExternalPath: "/Volumes/Ext/" + source, DiskUUID: "V-1"}
	}
	conflicts := []monitor.Conflict{
		{Entry: entry("missing"), Type: monitor.ConflictSymlinkMissing},
		{Entry: entry("replaced"), Type: monitor.ConflictSymlinkReplaced},
		{Entry: entry("retargeted"), Type: monitor.ConflictSymlinkRetargeted},
		{Entry: entry("extmissing"), Type: monitor.ConflictExternalMissing},
		{Entry: entry("drift"), Type: monitor.ConflictExternalDrift},
	}

	var applied []string
	apply := func(source string, _ []disks.Volume) (*registry.Entry, error) {
		applied = append(applied, source)
		return &registry.Entry{ID: "E-" + source, Source: source, ExternalPath: "/Volumes/Ext/" + source}, nil
	}
	var recorded []journal.Record
	record := func(r journal.Record) { recorded = append(recorded, r) }

	var buf bytes.Buffer
	remained := resolveSimpleConflictsWith(&buf, conflicts, false, nil, apply, record)

	if len(applied) != 1 || applied[0] != "missing" {
		t.Fatalf("applied = %v, want exactly [missing]", applied)
	}
	if len(remained) != 4 {
		t.Fatalf("remained = %d conflicts, want the 4 non-simple ones: %+v", len(remained), remained)
	}
	for _, c := range remained {
		if c.Type == monitor.ConflictSymlinkMissing {
			t.Errorf("symlink-missing conflict was not resolved: %+v", c)
		}
	}
	if len(recorded) != 1 || recorded[0].Event != journal.Repair || recorded[0].Source != "missing" {
		t.Fatalf("journaled = %+v, want one repair record for missing", recorded)
	}
	if !strings.Contains(buf.String(), "auto-resolved missing") {
		t.Fatalf("output missing the resolution notice:\n%s", buf.String())
	}
}

// TestResolveSimpleConflictsKeepsRefused tests that a symlink-missing
// conflict the guarded path refuses stays visible for manual resolution
// and is not journaled as repaired.
func TestResolveSimpleConflictsKeepsRefused(t *testing.T) {
	conflicts := []monitor.Conflict{
		{Entry: &registry.Entry{ID: "E-1", Source: "src", ExternalPath: "/Volumes/Ext/src"}, Type: monitor.ConflictSymlinkMissing},
	}
	apply := func(source string, _ []disks.Volume) (*registry.Entry, error) {
		return nil, errors.New("repair refused: pending move record")
	}
	recorded := 0
	record := func(r journal.Record) { recorded++ }

	var buf bytes.Buffer
	remained := resolveSimpleConflictsWith(&buf, conflicts, false, nil, apply, record)
	if len(remained) != 1 {
		t.Fatalf("remained = %d, want the refused conflict to stay visible", len(remained))
	}
	if recorded != 0 {
		t.Fatalf("journaled %d records for a refused resolution, want 0", recorded)
	}
	if !strings.Contains(buf.String(), "auto-resolve refused") {
		t.Fatalf("output missing the refusal notice:\n%s", buf.String())
	}
}
