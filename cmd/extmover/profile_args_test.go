package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"extmover/internal/disks"
	"extmover/internal/registry"
)

// writeProfileFixture writes a minimal valid profile referencing the pinned
// volume and returns its path.
func writeProfileFixture(t *testing.T, root, name, volumeUUID string, srcs ...string) string {
	t.Helper()
	entries := make([]map[string]any, len(srcs))
	for i, s := range srcs {
		entries[i] = map[string]any{"source": s}
	}
	profile := map[string]any{
		"version": 1,
		"name":    name,
		"volume":  map[string]any{"uuid": volumeUUID},
		"entries": entries,
	}
	data, err := json.Marshal(profile)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, name+".json")
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// TestProfileApplyDryRunBothOrders pins the fixed --dry-run delegation: both
// documented invocation orders must print the plan and exit 0, and must not
// move anything or write the registry. The old code re-passed the raw args
// (still containing --dry-run) to runProfilePlan, whose flag set rejects
// them, so every invocation failed.
func TestProfileApplyDryRunBothOrders(t *testing.T) {
	inTempHome(t)
	root := t.TempDir()
	volMount := filepath.Join(root, "Vol")
	if err := os.MkdirAll(volMount, 0o755); err != nil {
		t.Fatal(err)
	}
	pinVolumes(t, []disks.Volume{{UUID: "V-1", Name: "Vol", MountPoint: volMount}})

	src := filepath.Join(root, "alpha")
	if err := os.MkdirAll(src, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "file.txt"), []byte("alpha"), 0o600); err != nil {
		t.Fatal(err)
	}
	profilePath := writeProfileFixture(t, root, "profile", "V-1", src)

	for _, args := range [][]string{
		{"--dry-run", profilePath},
		{profilePath, "--dry-run"},
		{"--dry-run", "--json", profilePath},
		{profilePath, "--json", "--dry-run"},
	} {
		var buf bytes.Buffer
		if code := runProfileApply(&buf, args); code != 0 {
			t.Errorf("runProfileApply(%v) exit = %d; output:\n%s", args, code, buf.String())
			continue
		}
		if !strings.Contains(buf.String(), "alpha") {
			t.Errorf("runProfileApply(%v) output does not show the plan:\n%s", args, buf.String())
		}
	}

	// Nothing was moved and nothing was registered.
	if _, err := os.Readlink(src); err == nil {
		t.Error("source became a symlink despite --dry-run")
	}
	if _, err := os.Stat(filepath.Join(src, "file.txt")); err != nil {
		t.Errorf("source data missing after --dry-run: %v", err)
	}
	reg, err := registry.LoadReadOnly()
	if err != nil {
		t.Fatal(err)
	}
	if len(reg.Entries) != 0 {
		t.Errorf("registry has %d entries after --dry-run, want 0", len(reg.Entries))
	}
}

// TestProfileSubcommandsAcceptFlagsAfterPositional pins the interspersed
// argument parsing: the documented `<file> --json` form must work for every
// profile subcommand that takes flags, and unknown options must be refused
// loudly rather than silently ignored.
func TestProfileSubcommandsAcceptFlagsAfterPositional(t *testing.T) {
	inTempHome(t)
	root := t.TempDir()
	volMount := filepath.Join(root, "Vol")
	if err := os.MkdirAll(volMount, 0o755); err != nil {
		t.Fatal(err)
	}
	pinVolumes(t, []disks.Volume{{UUID: "V-1", Name: "Vol", MountPoint: volMount}})

	src := filepath.Join(root, "alpha")
	if err := os.MkdirAll(src, 0o755); err != nil {
		t.Fatal(err)
	}
	profilePath := writeProfileFixture(t, root, "profile", "V-1", src)
	otherPath := writeProfileFixture(t, root, "other", "V-1", src)

	t.Run("validate flags after file", func(t *testing.T) {
		var buf bytes.Buffer
		if code := runProfileValidate(&buf, []string{profilePath, "--json"}); code != 0 {
			t.Fatalf("exit = %d; output:\n%s", code, buf.String())
		}
		if !strings.Contains(buf.String(), `"cmd":"profile-validate"`) && !strings.Contains(buf.String(), `"cmd": "profile-validate"`) {
			t.Errorf("output is not a profile-validate envelope:\n%s", buf.String())
		}
	})

	t.Run("plan flags after file", func(t *testing.T) {
		var buf bytes.Buffer
		if code := runProfilePlan(&buf, []string{profilePath, "--json"}); code != 0 {
			t.Fatalf("exit = %d; output:\n%s", code, buf.String())
		}
		if !strings.Contains(buf.String(), "profile-plan") {
			t.Errorf("output is not a profile-plan envelope:\n%s", buf.String())
		}
	})

	t.Run("plan flags before file still works", func(t *testing.T) {
		var buf bytes.Buffer
		if code := runProfilePlan(&buf, []string{"--json", profilePath}); code != 0 {
			t.Fatalf("exit = %d; output:\n%s", code, buf.String())
		}
	})

	t.Run("export refuses a positional file", func(t *testing.T) {
		// The old code silently ignored a positional argument, so
		// `profile export my.json` printed JSON to stdout and wrote no
		// file — a silent no-op of the user's apparent intent.
		var buf bytes.Buffer
		if code := runProfileExport(&buf, []string{filepath.Join(root, "out.json")}); code == 0 {
			t.Fatal("export accepted a positional argument that it ignores")
		}
	})

	t.Run("export flags work in both orders", func(t *testing.T) {
		outPath := filepath.Join(root, "exported.json")
		var buf bytes.Buffer
		if code := runProfileExport(&buf, []string{"--out", outPath, "--name", "n1"}); code != 0 {
			t.Fatalf("flags-first exit = %d; output:\n%s", code, buf.String())
		}
		var buf2 bytes.Buffer
		if code := runProfileExport(&buf2, []string{"--name", "n2", "--out", outPath}); code != 0 {
			t.Fatalf("second order exit = %d; output:\n%s", code, buf2.String())
		}
		if _, err := os.Stat(outPath); err != nil {
			t.Errorf("export did not write %s: %v", outPath, err)
		}
	})

	t.Run("diff takes two files", func(t *testing.T) {
		// diff exits 1 when the profiles differ (diff(1) semantics) and
		// prints the differences.
		var buf bytes.Buffer
		if code := runProfileDiff(&buf, []string{profilePath, otherPath}); code != 1 {
			t.Fatalf("exit = %d, want 1 for differing profiles; output:\n%s", code, buf.String())
		}
		if !strings.Contains(buf.String(), "Differences") {
			t.Errorf("output does not report the differences:\n%s", buf.String())
		}
		// Identical profiles exit 0.
		identical := filepath.Join(root, "identical.json")
		data, err := os.ReadFile(profilePath)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(identical, data, 0o600); err != nil {
			t.Fatal(err)
		}
		var buf2 bytes.Buffer
		if code := runProfileDiff(&buf2, []string{profilePath, identical}); code != 0 {
			t.Fatalf("identical profiles exit = %d, want 0; output:\n%s", code, buf2.String())
		}
	})

	t.Run("unknown option is refused loudly", func(t *testing.T) {
		var buf bytes.Buffer
		if code := runProfilePlan(&buf, []string{profilePath, "--bogus"}); code == 0 {
			t.Fatal("plan accepted an unknown option")
		}
	})
}

// TestSplitInterspersed pins the helper's edge cases directly.
func TestSplitInterspersed(t *testing.T) {
	known := map[string]bool{"json": false, "parallel": true}

	flags, pos, err := splitInterspersed([]string{"a", "--json", "b", "--parallel", "3"}, known)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(pos, ",") != "a,b" {
		t.Errorf("positionals = %v", pos)
	}
	if strings.Join(flags, " ") != "--json --parallel 3" {
		t.Errorf("flagArgs = %v", flags)
	}

	if _, _, err := splitInterspersed([]string{"--bogus"}, known); err == nil {
		t.Error("unknown option not refused")
	}
	if _, _, err := splitInterspersed([]string{"--parallel"}, known); err == nil {
		t.Error("value flag without value not refused")
	}

	flags, pos, err = splitInterspersed([]string{"--json=true", "x", "--", "--not-a-flag"}, known)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(flags, " ") != "--json=true" {
		t.Errorf("equals form flagArgs = %v", flags)
	}
	if strings.Join(pos, ",") != "x,--not-a-flag" {
		t.Errorf("after -- positionals = %v", pos)
	}
}

// TestProfileExportRefusesMultiVolumeRegistry pins the fail-closed export:
// a registry spanning several disks must not export a profile that would
// silently retarget every entry to the first entry's disk on apply.
func TestProfileExportRefusesMultiVolumeRegistry(t *testing.T) {
	inTempHome(t)
	_, err := registry.Mutate(func(r *registry.Registry) error {
		r.Add(&registry.Entry{ID: "01K5ZQ00000000000000000E1", Source: "/a", ExternalPath: "/Volumes/One/extmover/a", DiskUUID: "U-1", DiskName: "One"})
		r.Add(&registry.Entry{ID: "01K5ZQ00000000000000000E2", Source: "/b", ExternalPath: "/Volumes/Two/extmover/b", DiskUUID: "U-2", DiskName: "Two"})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	var buf bytes.Buffer
	if code := runProfileExport(&buf, nil); code != 1 {
		t.Fatalf("exit = %d, want 1 for a multi-volume registry; output:\n%s", code, buf.String())
	}
	// Single-volume registries still export fine (positive control).
	_, err = registry.Mutate(func(r *registry.Registry) error {
		r.Remove("01K5ZQ00000000000000000E2")
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	var buf2 bytes.Buffer
	if code := runProfileExport(&buf2, []string{"--json"}); code != 0 {
		t.Fatalf("single-volume export exit = %d; output:\n%s", code, buf2.String())
	}
	if !strings.Contains(buf2.String(), "U-1") {
		t.Errorf("single-volume export lost the volume reference:\n%s", buf2.String())
	}
}

// TestHelpFlagDoesNotHijackFlagValues pins that main's uniform --help
// handling does not steal a flag's value (fresh-review finding F21):
// `profile export --name --help` sets the name to "--help"; it must not
// print usage and exit 0 before the command's parser sees the args.
func TestHelpFlagDoesNotHijackFlagValues(t *testing.T) {
	if _, ok := helpFlag("profile", []string{"export", "--name", "--help"}); ok {
		t.Error("helpFlag fired on --help used as the value of --name")
	}
	if _, ok := helpFlag("move", []string{"--help"}); !ok {
		t.Error("helpFlag did not fire on a bare --help")
	}
	if _, ok := helpFlag("move", []string{"src", "--help"}); !ok {
		t.Error("helpFlag did not fire on --help after a positional")
	}
	if _, ok := helpFlag("move", []string{"--to", "-h"}); ok {
		t.Error("helpFlag fired on -h used as the value of --to")
	}
}

// TestProfileApplyDryRunRefusesParallel pins the no-silent-no-op rule
// (fresh-review finding F21): --parallel used to be accepted and silently
// dropped on the --dry-run path, which delegates to plan and runs no moves.
func TestProfileApplyDryRunRefusesParallel(t *testing.T) {
	inTempHome(t)
	root := t.TempDir()
	volMount := filepath.Join(root, "Vol")
	if err := os.MkdirAll(volMount, 0o755); err != nil {
		t.Fatal(err)
	}
	pinVolumes(t, []disks.Volume{{UUID: "V-1", Name: "Vol", MountPoint: volMount}})
	src := filepath.Join(root, "alpha")
	if err := os.MkdirAll(src, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "file.txt"), []byte("data"), 0o600); err != nil {
		t.Fatal(err)
	}
	profilePath := writeTestProfile(t, root, src)

	var buf bytes.Buffer
	var stderr string
	code := 0
	stderr = captureStderr(t, func() {
		code = runProfileApply(&buf, []string{"--dry-run", "--parallel", "4", profilePath})
	})
	if code != 1 {
		t.Errorf("exit = %d, want 1 for --dry-run --parallel", code)
	}
	if !strings.Contains(stderr, "--parallel") {
		t.Errorf("stderr = %q, want it to name --parallel", stderr)
	}
	// The plain dry run still works.
	buf.Reset()
	if code := runProfileApply(&buf, []string{"--dry-run", profilePath}); code != 0 {
		t.Errorf("plain --dry-run exit = %d, want 0; output:\n%s", code, buf.String())
	}
}
