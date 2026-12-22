package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"extmover/internal/contract"
	"extmover/internal/disks"
	"extmover/internal/registry"
)

// planFile writes a fixture file under the plan fixture trees.
func planFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// planFixture builds a scanned root with two candidates inside the temp
// HOME, plus a destination volume mount outside both.
func planFixture(t *testing.T) (root, volMount string) {
	t.Helper()
	home := os.Getenv("HOME")
	root = filepath.Join(home, "Data")
	planFile(t, filepath.Join(root, "album", "a.txt"), strings.Repeat("a", 100))
	planFile(t, filepath.Join(root, "album", "b.txt"), strings.Repeat("b", 200))
	planFile(t, filepath.Join(root, "big.bin"), strings.Repeat("c", 300))
	volMount = filepath.Join(t.TempDir(), "PlanVol")
	if err := os.MkdirAll(volMount, 0o755); err != nil {
		t.Fatal(err)
	}
	return root, volMount
}

func decodePlanPayload(t *testing.T, out []byte) planPayload {
	t.Helper()
	cmd, payload, err := contract.DecodeEnvelope(out)
	if err != nil {
		t.Fatalf("DecodeEnvelope: %v", err)
	}
	if cmd != "plan" {
		t.Fatalf("cmd = %q, want plan", cmd)
	}
	var p planPayload
	if err := json.Unmarshal(payload, &p); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestPlanJSONReadModelIsReadOnly(t *testing.T) {
	pinClock(t)
	inTempHome(t)
	root, volMount := planFixture(t)
	writeRegistryFixture(t, nil)
	pinVolumes(t, []disks.Volume{{UUID: "V-1", Name: "TestDisk", MountPoint: volMount, FreeBytes: 4444, TotalBytes: 8888}})

	before := map[string]map[string]string{
		"root": snapshotTree(t, root),
		"home": snapshotTree(t, os.Getenv("HOME")),
	}

	var buf bytes.Buffer
	if code := runPlan(&buf, []string{root, "--to", "TestDisk", "--json"}); code != 0 {
		t.Fatalf("plan exit = %d, output:\n%s", code, buf.String())
	}

	p := decodePlanPayload(t, buf.Bytes())
	if !p.Complete {
		t.Fatalf("complete = false: unreadable=%+v refused=%+v", p.Unreadable, p.Refused)
	}
	if len(p.Roots) != 1 || p.Roots[0] != root {
		t.Fatalf("roots = %v, want [%s]", p.Roots, root)
	}
	// The envelope reports the destination and its free bytes.
	if p.Destination == nil || p.Destination.UUID != "V-1" || p.Destination.FreeBytes != 4444 {
		t.Fatalf("destination = %+v, want the selected volume with its free bytes", p.Destination)
	}

	album := filepath.Join(root, "album")
	bigBin := filepath.Join(root, "big.bin")
	if len(p.Candidates) != 2 {
		t.Fatalf("candidates = %+v, want album and big.bin", p.Candidates)
	}
	for _, c := range p.Candidates {
		switch c.Path {
		case album:
			if c.LogicalBytes != 300 || c.FileCount != 2 || c.DirCount != 1 {
				t.Fatalf("album = %+v, want 300 bytes in 2 files, 1 dir", c)
			}
			if c.ReclaimedBytes != c.PhysicalBytes || c.PhysicalBytes <= 0 {
				t.Fatalf("album reclaimed/physical = %d/%d, want reclaimed = physical > 0", c.ReclaimedBytes, c.PhysicalBytes)
			}
			if c.Plan == nil {
				t.Fatal("album plan missing, want the move dry-run verdict")
			}
			if want := filepath.Join(volMount, "extmover", "album"); c.Plan.Destination != want {
				t.Fatalf("album plan destination = %q, want %q", c.Plan.Destination, want)
			}
			if !c.Plan.Admissible {
				t.Fatalf("album plan inadmissible: %+v", c.Plan.Checks)
			}
		case bigBin:
			if c.Kind != "file" || c.LogicalBytes != 300 || c.FileCount != 1 {
				t.Fatalf("big.bin = %+v, want a 300-byte file candidate", c)
			}
		default:
			t.Fatalf("unexpected candidate %s", c.Path)
		}
	}
	if p.Totals.SelectedCount != 2 || p.Totals.LogicalBytes != 600 {
		t.Fatalf("totals = %+v, want 2 selected, 600 logical", p.Totals)
	}

	after := map[string]map[string]string{
		"root": snapshotTree(t, root),
		"home": snapshotTree(t, os.Getenv("HOME")),
	}
	if !equalSnapshots(before, after) {
		t.Fatal("plan modified the fixture tree, the registry, the journal, or the manifests")
	}
}

func equalSnapshots(a, b map[string]map[string]string) bool {
	return reflect.DeepEqual(a, b)
}

func TestPlanTextOutput(t *testing.T) {
	pinClock(t)
	inTempHome(t)
	root, volMount := planFixture(t)
	writeRegistryFixture(t, nil)
	pinVolumes(t, []disks.Volume{{UUID: "V-1", Name: "TestDisk", MountPoint: volMount, FreeBytes: 4444, TotalBytes: 8888}})

	var buf bytes.Buffer
	if code := runPlan(&buf, []string{root, "--to", "TestDisk"}); code != 0 {
		t.Fatalf("plan exit = %d, output:\n%s", code, buf.String())
	}
	out := buf.String()
	for _, want := range []string{
		"Reclaimable-space plan (read-only, nothing moved)",
		"TestDisk (" + volMount + ")",
		filepath.Join(root, "album"),
		"admissible",
		"selected: 2 candidate(s)",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("text output missing %q:\n%s", want, out)
		}
	}
}

func TestPlanInterruptedReturns130WithPartialEnvelope(t *testing.T) {
	pinClock(t)
	inTempHome(t)
	root, volMount := planFixture(t)
	writeRegistryFixture(t, nil)
	pinVolumes(t, []disks.Volume{{UUID: "V-1", Name: "TestDisk", MountPoint: volMount}})

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	var buf, errbuf bytes.Buffer
	pf, err := parsePlanArgs([]string{root, "--to", "TestDisk", "--json"})
	if err != nil {
		t.Fatal(err)
	}
	if code := runPlanContext(&buf, &errbuf, pf, ctx); code != 130 {
		t.Fatalf("interrupted plan exit = %d, want 130 (stderr: %s)", code, errbuf.String())
	}
	// The partial envelope is still written and marked incomplete.
	p := decodePlanPayload(t, buf.Bytes())
	if p.Complete {
		t.Fatal("complete = true, want false for an interrupted scan")
	}
	if p.Error != "" {
		t.Fatalf("error = %q, want empty (an interruption is not an error)", p.Error)
	}
	if !strings.Contains(errbuf.String(), "interrupted") {
		t.Fatalf("stderr notice missing:\n%s", errbuf.String())
	}
}

func TestPlanDestinationDefaultsToRegistryDisk(t *testing.T) {
	pinClock(t)
	inTempHome(t)
	root, volMount := planFixture(t)
	vol2Mount := filepath.Join(t.TempDir(), "SecondVol")
	if err := os.MkdirAll(vol2Mount, 0o755); err != nil {
		t.Fatal(err)
	}
	reg := &registry.Registry{Version: 1, DefaultDiskUUID: "V-2", Entries: []*registry.Entry{}}
	if err := os.MkdirAll(registry.Dir(), 0o755); err != nil {
		t.Fatal(err)
	}
	data, err := json.MarshalIndent(reg, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(registry.Path(), data, 0o644); err != nil {
		t.Fatal(err)
	}
	pinVolumes(t, []disks.Volume{
		{UUID: "V-1", Name: "FirstVol", MountPoint: volMount},
		{UUID: "V-2", Name: "SecondVol", MountPoint: vol2Mount},
	})

	var buf bytes.Buffer
	if code := runPlan(&buf, []string{root, "--json"}); code != 0 {
		t.Fatalf("plan exit = %d, output:\n%s", code, buf.String())
	}
	p := decodePlanPayload(t, buf.Bytes())
	if p.Destination == nil || p.Destination.UUID != "V-2" {
		t.Fatalf("destination = %+v, want the registry default V-2", p.Destination)
	}
}

func TestPlanWithoutMountedDisksFails(t *testing.T) {
	pinClock(t)
	inTempHome(t)
	root, _ := planFixture(t)
	writeRegistryFixture(t, nil)
	pinVolumes(t, nil)

	var buf bytes.Buffer
	if code := runPlan(&buf, []string{root, "--json"}); code != 1 {
		t.Fatalf("plan exit = %d, want 1 with no external disks", code)
	}
	p := decodePlanPayload(t, buf.Bytes())
	if p.Complete || p.Error != "no external disks mounted" {
		t.Fatalf("payload = %+v, want an error envelope with no disks", p)
	}
}

func TestParsePlanArgsAcceptsFlagsBeforeOrAfterRoots(t *testing.T) {
	tests := []struct {
		name  string
		args  []string
		roots []string
		to    string
		json  bool
	}{
		{name: "flags after", args: []string{"/a", "/b", "--to", "D", "--json"}, roots: []string{"/a", "/b"}, to: "D", json: true},
		{name: "flags before", args: []string{"--to", "D", "--json", "/a", "/b"}, roots: []string{"/a", "/b"}, to: "D", json: true},
		{name: "equals forms", args: []string{"--to=D", "--json", "/a"}, roots: []string{"/a"}, to: "D", json: true},
		{name: "single dash", args: []string{"/a", "-to", "D", "-json"}, roots: []string{"/a"}, to: "D", json: true},
		{name: "no flags", args: []string{"/a"}, roots: []string{"/a"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			pf, err := parsePlanArgs(tt.args)
			if err != nil {
				t.Fatalf("parsePlanArgs(%q) error = %v", tt.args, err)
			}
			if !equalStrings(pf.roots, tt.roots) || pf.toDisk != tt.to || pf.asJSON != tt.json {
				t.Fatalf("parsePlanArgs(%q) = %+v", tt.args, pf)
			}
		})
	}
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func TestParsePlanArgsRejectsInvalidInput(t *testing.T) {
	tests := [][]string{
		{},
		{"--to"},
		{"--unknown", "/a"},
		{"/a", "--to", "one", "--to=two"},
		{"/a", "--json", "--json"},
	}
	for _, args := range tests {
		if _, err := parsePlanArgs(args); err == nil {
			t.Fatalf("parsePlanArgs(%q) returned no error", args)
		}
	}
}

func TestUsageListsPlan(t *testing.T) {
	for _, want := range []string{"extmover plan <root>...", "[--to <disk>]"} {
		if !strings.Contains(usageText, want) {
			t.Fatalf("usage text missing %q", want)
		}
	}
}
