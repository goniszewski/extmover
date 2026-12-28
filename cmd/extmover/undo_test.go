package main

import (
	"bytes"
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"extmover/internal/contract"
	"extmover/internal/disks"
	"extmover/internal/registry"
)

func TestParseUndoArgs(t *testing.T) {
	tests := []struct {
		name    string
		args    []string
		want    undoFlags
		wantErr bool
	}{
		{
			name: "no flags means apply",
			args: nil,
			want: undoFlags{},
		},
		{
			name: "dry run",
			args: []string{"--dry-run"},
			want: undoFlags{dryRun: true},
		},
		{
			name: "apply explicit",
			args: []string{"--apply"},
			want: undoFlags{apply: true},
		},
		{
			name: "json with dry run in any order",
			args: []string{"--json", "--dry-run"},
			want: undoFlags{dryRun: true, asJSON: true},
		},
		{
			name:    "dry run and apply are exclusive",
			args:    []string{"--dry-run", "--apply"},
			wantErr: true,
		},
		{
			name:    "no path argument accepted",
			args:    []string{"/some/path"},
			wantErr: true,
		},
		{
			name:    "unknown flag",
			args:    []string{"--keep"},
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			uf, err := parseUndoArgs(tt.args)
			if tt.wantErr {
				if err == nil {
					t.Fatalf("parseUndoArgs(%q) returned no error", tt.args)
				}
				return
			}
			if err != nil {
				t.Fatalf("parseUndoArgs(%q) error = %v", tt.args, err)
			}
			if uf != tt.want {
				t.Fatalf("parseUndoArgs(%q) = %+v, want %+v", tt.args, uf, tt.want)
			}
		})
	}
}

// runUndoFixture performs a real move through the CLI so the undo tests
// exercise the same engine path a user would reach.
func runUndoFixture(t *testing.T) (src, dst string) {
	t.Helper()
	inTempHome(t)
	root := t.TempDir()
	src, volMount, dst := moveFixture(t, root)
	pinVolumes(t, []disks.Volume{{UUID: "V-1", Name: "TestDisk", MountPoint: volMount}})

	var buf bytes.Buffer
	if code := runMove(&buf, []string{src, "--to", "TestDisk", "--json"}); code != 0 {
		t.Fatalf("move exit = %d; output:\n%s", code, buf.String())
	}
	return src, dst
}

func decodeUndoEnvelope(t *testing.T, out []byte) undoPayload {
	t.Helper()
	cmd, payload, err := contract.DecodeEnvelope(out)
	if err != nil {
		t.Fatalf("DecodeEnvelope: %v (%.200s)", err, out)
	}
	if cmd != "undo" {
		t.Fatalf("cmd = %q, want undo", cmd)
	}
	var p undoPayload
	if err := json.Unmarshal(payload, &p); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestUndoDryRunJSONPlansWithoutWriting(t *testing.T) {
	pinClock(t)
	src, dst := runUndoFixture(t)

	var buf bytes.Buffer
	if code := runUndo(&buf, []string{"--dry-run", "--json"}); code != 0 {
		t.Fatalf("dry-run exit = %d, output:\n%s", code, buf.String())
	}

	p := decodeUndoEnvelope(t, buf.Bytes())
	if !p.DryRun || !p.Admissible {
		t.Fatalf("dry_run/admissible = %v/%v, want true/true", p.DryRun, p.Admissible)
	}
	if p.Source != src || p.Destination != dst {
		t.Fatalf("source/destination = %q/%q, want %q/%q", p.Source, p.Destination, src, dst)
	}
	if p.Plan == nil {
		t.Fatal("dry-run envelope carries no plan")
	}
	if p.Plan.LogicalBytes != 19 || p.Plan.FileCount != 3 || p.Plan.DirCount != 2 || p.Plan.SymlinkCount != 1 {
		t.Fatalf("plan totals = %+v", p.Plan)
	}
	for _, c := range p.Plan.Checks {
		if !c.OK {
			t.Errorf("check %s failed: %s", c.Name, c.Detail)
		}
	}
	if fi, err := os.Lstat(src); err != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("dry run disturbed the source symlink: %v/%v", fi, err)
	}
	reg, err := registry.Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(reg.Entries) != 1 {
		t.Fatalf("dry run changed the registry: %+v", reg.Entries)
	}
}

func TestUndoDryRunHumanOutput(t *testing.T) {
	pinClock(t)
	_, _ = runUndoFixture(t)

	var buf bytes.Buffer
	if code := runUndo(&buf, []string{"--dry-run"}); code != 0 {
		t.Fatalf("dry-run exit = %d; output:\n%s", code, buf.String())
	}
	out := buf.String()
	for _, want := range []string{"Undo plan (dry run, nothing written)", "[ok  ] entry_is_latest", "[ok  ] source_is_recorded_symlink", "19B"} {
		if !strings.Contains(out, want) {
			t.Errorf("human dry-run output missing %q; got:\n%s", want, out)
		}
	}
}

func TestUndoApplyRestoresAndUntracks(t *testing.T) {
	pinClock(t)
	src, dst := runUndoFixture(t)

	var buf bytes.Buffer
	if code := runUndo(&buf, []string{"--apply", "--json"}); code != 0 {
		t.Fatalf("undo exit = %d, output:\n%s", code, buf.String())
	}

	p := decodeUndoEnvelope(t, buf.Bytes())
	if p.DryRun || !p.Admissible || p.Error != "" {
		t.Fatalf("payload = %+v", p)
	}
	if p.Source != src || p.Destination != dst {
		t.Fatalf("source/destination = %q/%q", p.Source, p.Destination)
	}

	fi, err := os.Lstat(src)
	if err != nil || fi.Mode()&os.ModeSymlink != 0 || !fi.IsDir() {
		t.Fatalf("source must be a real directory after undo: %v/%v", fi, err)
	}
	data, err := os.ReadFile(filepath.Join(src, "doc.txt"))
	if err != nil || string(data) != "hello world" {
		t.Fatalf("restored content wrong: %q (%v)", data, err)
	}
	if _, err := os.Lstat(dst); err == nil {
		t.Fatal("external copy survived the undo")
	}
	if _, err := os.Lstat(src + ".undo-tmp"); err == nil {
		t.Fatal("undo staging copy left behind")
	}

	reg, err := registry.Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(reg.Entries) != 0 {
		t.Fatalf("undo did not untrack the entry: %+v", reg.Entries)
	}
}

// TestUndoDefaultIsApply pins the command convention: bare `extmover undo`
// performs the undo, exactly like bare `move` and `restore` perform theirs.
func TestUndoDefaultIsApply(t *testing.T) {
	pinClock(t)
	src, dst := runUndoFixture(t)

	var buf bytes.Buffer
	if code := runUndo(&buf, nil); code != 0 {
		t.Fatalf("undo exit = %d; output:\n%s", code, buf.String())
	}
	if fi, err := os.Lstat(src); err != nil || fi.Mode()&os.ModeSymlink != 0 {
		t.Fatalf("bare undo did not restore the original: %v/%v", fi, err)
	}
	if _, err := os.Lstat(dst); err == nil {
		t.Fatal("bare undo kept the external copy")
	}
}

// TestUndoWalksBackTheStack proves the single-latest semantics positively:
// with two registered moves, undo reverts the newest first, then the older
// one on the second invocation.
func TestUndoWalksBackTheStack(t *testing.T) {
	pinClock(t)
	inTempHome(t)
	root := t.TempDir()
	src1, volMount, _ := moveFixture(t, root)
	pinVolumes(t, []disks.Volume{{UUID: "V-1", Name: "TestDisk", MountPoint: volMount}})

	var buf bytes.Buffer
	if code := runMove(&buf, []string{src1, "--to", "TestDisk", "--json"}); code != 0 {
		t.Fatalf("first move exit = %d; output:\n%s", code, buf.String())
	}

	root2 := filepath.Join(root, "second")
	src2, volMount2, dst2 := moveFixture(t, root2)
	pinVolumes(t, []disks.Volume{{UUID: "V-1", Name: "TestDisk", MountPoint: volMount2}})
	buf.Reset()
	if code := runMove(&buf, []string{src2, "--to", "TestDisk", "--json"}); code != 0 {
		t.Fatalf("second move exit = %d; output:\n%s", code, buf.String())
	}

	// First undo reverts the newest move (src2).
	buf.Reset()
	if code := runUndo(&buf, []string{"--json"}); code != 0 {
		t.Fatalf("first undo exit = %d; output:\n%s", code, buf.String())
	}
	p := decodeUndoEnvelope(t, buf.Bytes())
	if p.Source != src2 || p.Destination != dst2 {
		t.Fatalf("first undo reverted %q -> %q, want %q -> %q", p.Source, p.Destination, src2, dst2)
	}
	if fi, err := os.Lstat(src2); err != nil || fi.Mode()&os.ModeSymlink != 0 {
		t.Fatalf("newest move not undone: %v/%v", fi, err)
	}
	if fi, err := os.Lstat(src1); err != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("older move must stay untouched: %v/%v", fi, err)
	}

	// Second undo reverts the older move.
	buf.Reset()
	if code := runUndo(&buf, []string{"--json"}); code != 0 {
		t.Fatalf("second undo exit = %d; output:\n%s", code, buf.String())
	}
	p = decodeUndoEnvelope(t, buf.Bytes())
	if p.Source != src1 {
		t.Fatalf("second undo reverted %q, want %q", p.Source, src1)
	}
	reg, err := registry.Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(reg.Entries) != 0 {
		t.Fatalf("registry not empty after two undos: %+v", reg.Entries)
	}
}

func TestUndoNothingRegistered(t *testing.T) {
	pinClock(t)
	inTempHome(t)

	// Consistent refusal policy: nothing to undo is a refused request, so
	// both modes exit 1 (previously 0, which scripts read as success while
	// the JSON envelope carried an error member).
	var buf bytes.Buffer
	if code := runUndo(&buf, nil); code != 1 {
		t.Fatalf("undo exit = %d, want 1; output:\n%s", code, buf.String())
	}
	if !strings.Contains(buf.String(), "Nothing to undo") {
		t.Fatalf("missing nothing-to-undo message: %s", buf.String())
	}

	buf.Reset()
	if code := runUndo(&buf, []string{"--json"}); code != 1 {
		t.Fatalf("json undo exit = %d, want 1; output:\n%s", code, buf.String())
	}
	p := decodeUndoEnvelope(t, buf.Bytes())
	if p.Admissible || p.Error == "" {
		t.Fatalf("payload = %+v, want inadmissible with error", p)
	}
}

func TestUndoRefusedChangedTargetLeavesNoTrace(t *testing.T) {
	pinClock(t)
	src, dst := runUndoFixture(t)

	// The user replaced the symlink with a real file after the move.
	if err := os.Remove(src); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, src, "real data — must survive\n")

	homeBefore := snapshotTree(t, os.Getenv("HOME"))

	var buf bytes.Buffer
	if code := runUndo(&buf, []string{"--json"}); code != 1 {
		t.Fatalf("undo exit = %d, want 1; output:\n%s", code, buf.String())
	}

	p := decodeUndoEnvelope(t, buf.Bytes())
	if p.Admissible || p.Error == "" {
		t.Fatalf("payload = %+v", p)
	}
	if p.Plan == nil {
		t.Fatal("refused undo must carry the plan")
	}
	failed := false
	for _, c := range p.Plan.Checks {
		if c.Name == "source_is_recorded_symlink" && !c.OK {
			failed = true
		}
	}
	if !failed {
		t.Fatalf("source_is_recorded_symlink must fail: %+v", p.Plan.Checks)
	}

	data, err := os.ReadFile(src)
	if err != nil || string(data) != "real data — must survive\n" {
		t.Fatalf("user's real file was damaged: %q (%v)", data, err)
	}
	if _, err := os.Lstat(dst); err != nil {
		t.Fatalf("external copy vanished during refusal: %v", err)
	}
	if !maps.Equal(homeBefore, snapshotTree(t, os.Getenv("HOME"))) {
		t.Fatal("refused undo changed the registry")
	}
}
