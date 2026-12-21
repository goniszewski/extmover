package profiles

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"extmover/internal/disks"
)

func validProfile() *Profile {
	return &Profile{
		Version:     1,
		Name:        "test-profile",
		Description: "A test profile",
		Volume:      VolumeRef{UUID: "TEST-UUID-123"},
		Entries: []Entry{
			{Source: "~/Library/Caches", Preset: "homebrew-cache"},
			{Source: "~/.npm", Preset: "npm-cache"},
		},
	}
}

func TestValidateValidProfile(t *testing.T) {
	p := validProfile()
	errs := Validate(p)
	if len(errs) != 0 {
		t.Errorf("expected no errors, got: %v", errs)
	}
}

func TestValidateErrors(t *testing.T) {
	tests := []struct {
		name    string
		mutate  func(*Profile)
		wantErr string
	}{
		{
			name:    "wrong version",
			mutate:  func(p *Profile) { p.Version = 99 },
			wantErr: "unsupported version",
		},
		{
			name:    "missing name",
			mutate:  func(p *Profile) { p.Name = "" },
			wantErr: "name is required",
		},
		{
			name:    "missing volume",
			mutate:  func(p *Profile) { p.Volume = VolumeRef{} },
			wantErr: "volume.uuid or volume.name is required",
		},
		{
			name:    "no entries",
			mutate:  func(p *Profile) { p.Entries = nil },
			wantErr: "at least one entry",
		},
		{
			name:    "empty source",
			mutate:  func(p *Profile) { p.Entries[0].Source = "" },
			wantErr: "source is required",
		},
		{
			name:    "unknown preset",
			mutate:  func(p *Profile) { p.Entries[0].Preset = "nonexistent" },
			wantErr: "unknown preset",
		},
		{
			name: "duplicate source",
			mutate: func(p *Profile) {
				p.Entries[1].Source = p.Entries[0].Source
			},
			wantErr: "duplicate source",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := validProfile()
			tt.mutate(p)
			errs := Validate(p)
			found := false
			for _, e := range errs {
				if strings.Contains(e.Message, tt.wantErr) {
					found = true
					break
				}
			}
			if !found {
				t.Errorf("expected error containing %q, got: %v", tt.wantErr, errs)
			}
		})
	}
}

func TestResolveVolume(t *testing.T) {
	vols := []disks.Volume{
		{UUID: "UUID-1", Name: "Disk1", MountPoint: "/Volumes/Disk1"},
		{UUID: "UUID-2", Name: "Disk2", MountPoint: "/Volumes/Disk2"},
	}

	t.Run("by UUID", func(t *testing.T) {
		v, err := ResolveVolume(VolumeRef{UUID: "UUID-2"}, vols)
		if err != nil {
			t.Fatal(err)
		}
		if v.Name != "Disk2" {
			t.Errorf("Name = %q, want Disk2", v.Name)
		}
	})

	t.Run("by name", func(t *testing.T) {
		v, err := ResolveVolume(VolumeRef{Name: "Disk1"}, vols)
		if err != nil {
			t.Fatal(err)
		}
		if v.UUID != "UUID-1" {
			t.Errorf("UUID = %q, want UUID-1", v.UUID)
		}
	})

	t.Run("UUID not found", func(t *testing.T) {
		_, err := ResolveVolume(VolumeRef{UUID: "MISSING"}, vols)
		if err == nil {
			t.Error("expected error for missing UUID")
		}
	})

	t.Run("name not found", func(t *testing.T) {
		_, err := ResolveVolume(VolumeRef{Name: "Missing"}, vols)
		if err == nil {
			t.Error("expected error for missing name")
		}
	})

	t.Run("UUID preferred over name", func(t *testing.T) {
		// Both match different volumes; UUID should win.
		v, err := ResolveVolume(VolumeRef{UUID: "UUID-1", Name: "Disk2"}, vols)
		if err != nil {
			t.Fatal(err)
		}
		if v.UUID != "UUID-1" {
			t.Errorf("UUID = %q, want UUID-1 (UUID should be preferred)", v.UUID)
		}
	})

	t.Run("empty ref", func(t *testing.T) {
		_, err := ResolveVolume(VolumeRef{}, vols)
		if err == nil {
			t.Error("expected error for empty ref")
		}
	})
}

func TestResolve(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)

	vols := []disks.Volume{
		{UUID: "UUID-1", Name: "External", MountPoint: "/Volumes/External"},
	}

	p := &Profile{
		Version: 1,
		Name:    "test",
		Volume:  VolumeRef{UUID: "UUID-1"},
		Entries: []Entry{
			{Source: "~/.npm", Preset: "npm-cache"},
			{Source: "/absolute/path", Destination: "custom/dest"},
		},
	}

	resolved, err := Resolve(p, vols)
	if err != nil {
		t.Fatal(err)
	}
	if len(resolved) != 2 {
		t.Fatalf("expected 2 resolved entries, got %d", len(resolved))
	}

	// First entry: ~ expansion + default destination.
	if resolved[0].ExpandedSource != filepath.Join(home, ".npm") {
		t.Errorf("ExpandedSource = %q, want %q", resolved[0].ExpandedSource, filepath.Join(home, ".npm"))
	}
	if resolved[0].ResolvedDest != "/Volumes/External/extmover/.npm" {
		t.Errorf("ResolvedDest = %q, want /Volumes/External/extmover/.npm", resolved[0].ResolvedDest)
	}
	if resolved[0].PresetInfo == nil {
		t.Error("PresetInfo should be set for npm-cache")
	}

	// Second entry: absolute source + relative destination under volume.
	if resolved[1].ExpandedSource != "/absolute/path" {
		t.Errorf("ExpandedSource = %q, want /absolute/path", resolved[1].ExpandedSource)
	}
	if resolved[1].ResolvedDest != "/Volumes/External/extmover/custom/dest" {
		t.Errorf("ResolvedDest = %q, want /Volumes/External/extmover/custom/dest", resolved[1].ResolvedDest)
	}
}

func TestResolveVolumeNotMounted(t *testing.T) {
	p := validProfile()
	_, err := Resolve(p, []disks.Volume{})
	if err == nil {
		t.Error("expected error when volume not mounted")
	}
}

func TestLoadSave(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "profile.json")

	original := validProfile()
	if err := Save(original, path); err != nil {
		t.Fatal(err)
	}

	loaded, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}

	if loaded.Version != original.Version {
		t.Errorf("Version = %d, want %d", loaded.Version, original.Version)
	}
	if loaded.Name != original.Name {
		t.Errorf("Name = %q, want %q", loaded.Name, original.Name)
	}
	if len(loaded.Entries) != len(original.Entries) {
		t.Errorf("Entries count = %d, want %d", len(loaded.Entries), len(original.Entries))
	}
	if loaded.Volume.UUID != original.Volume.UUID {
		t.Errorf("Volume.UUID = %q, want %q", loaded.Volume.UUID, original.Volume.UUID)
	}
}

func TestLoadNonexistent(t *testing.T) {
	_, err := Load("/nonexistent/profile.json")
	if err == nil {
		t.Error("expected error for nonexistent file")
	}
}

func TestLoadInvalidJSON(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "bad.json")
	if err := os.WriteFile(path, []byte("not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := Load(path)
	if err == nil {
		t.Error("expected error for invalid JSON")
	}
}

func TestDiff(t *testing.T) {
	a := validProfile()
	b := validProfile()

	// Identical profiles: no diffs.
	if diffs := Diff(a, b); len(diffs) != 0 {
		t.Errorf("identical profiles should have no diffs, got: %v", diffs)
	}

	// Modified profile.
	b.Name = "new-name"
	b.Entries = append(b.Entries, Entry{Source: "~/.cargo", Preset: "cargo-cache"})
	b.Entries[0].Preset = "different-preset"

	diffs := Diff(a, b)
	joined := strings.Join(diffs, "\n")

	if !strings.Contains(joined, "name") {
		t.Errorf("diff should mention name change: %v", diffs)
	}
	if !strings.Contains(joined, "added entry") {
		t.Errorf("diff should mention added entry: %v", diffs)
	}
	if !strings.Contains(joined, "preset") {
		t.Errorf("diff should mention preset change: %v", diffs)
	}
}

func TestDiffRemovedEntry(t *testing.T) {
	a := validProfile()
	b := validProfile()
	b.Entries = b.Entries[:1] // remove second entry

	diffs := Diff(a, b)
	joined := strings.Join(diffs, "\n")
	if !strings.Contains(joined, "removed entry") {
		t.Errorf("diff should mention removed entry: %v", diffs)
	}
}

func TestExpandHome(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)

	tests := []struct {
		input string
		want  string
	}{
		{"~", home},
		{"~/foo", filepath.Join(home, "foo")},
		{"/abs/path", "/abs/path"},
		{"relative", "relative"},
		{"", ""},
	}
	for _, tt := range tests {
		got := expandHome(tt.input)
		if got != tt.want {
			t.Errorf("expandHome(%q) = %q, want %q", tt.input, got, tt.want)
		}
	}
}

func resolvedSources(srcs ...string) []ResolvedEntry {
	entries := make([]ResolvedEntry, len(srcs))
	for i, s := range srcs {
		entries[i] = ResolvedEntry{ExpandedSource: s, ResolvedDest: "/Volumes/Ext/" + filepath.Base(s)}
	}
	return entries
}

func TestPlanScheduleIndependent(t *testing.T) {
	sched := PlanSchedule(resolvedSources("/Users/x/a", "/Users/x/b", "/Users/x/c"))
	if len(sched.Levels) != 1 || len(sched.Levels[0]) != 3 {
		t.Fatalf("Levels = %v, want one level with all three entries", sched.Levels)
	}
	for i := range sched.Deps {
		if len(sched.Deps[i]) != 0 {
			t.Errorf("Deps[%d] = %v, want none", i, sched.Deps[i])
		}
	}
}

func TestPlanScheduleNestedChain(t *testing.T) {
	// Parent listed first, as a user naturally would write it: the
	// schedule must still move the deepest descendant first.
	sched := PlanSchedule(resolvedSources("/Users/x/a", "/Users/x/a/b", "/Users/x/a/b/c"))
	if len(sched.Levels) != 3 {
		t.Fatalf("Levels = %v, want 3 levels", sched.Levels)
	}
	if sched.Levels[0][0] != 2 || sched.Levels[1][0] != 1 || sched.Levels[2][0] != 0 {
		t.Fatalf("Levels = %v, want [[2] [1] [0]] (deepest first)", sched.Levels)
	}
	if len(sched.Deps[0]) != 2 || len(sched.Deps[1]) != 1 || len(sched.Deps[2]) != 0 {
		t.Fatalf("Deps = %v, want parent depending on child and grandchild", sched.Deps)
	}
}

func TestPlanScheduleSharedAncestor(t *testing.T) {
	sched := PlanSchedule(resolvedSources("/Users/x/a", "/Users/x/a/b", "/Users/x/a/c"))
	if len(sched.Levels) != 2 {
		t.Fatalf("Levels = %v, want 2 levels", sched.Levels)
	}
	if len(sched.Levels[0]) != 2 || sched.Levels[1][0] != 0 {
		t.Fatalf("Levels = %v, want siblings together in level 0, parent in level 1", sched.Levels)
	}
}

func TestPlanSchedulePrefixBoundary(t *testing.T) {
	// /foo/bar must not be treated as nesting /foo/barley.
	sched := PlanSchedule(resolvedSources("/foo/bar", "/foo/barley"))
	if len(sched.Levels) != 1 || len(sched.Levels[0]) != 2 {
		t.Fatalf("Levels = %v, want one independent level", sched.Levels)
	}
}

func TestPlanScheduleEmpty(t *testing.T) {
	sched := PlanSchedule(nil)
	if len(sched.Levels) != 0 || len(sched.Deps) != 0 {
		t.Fatalf("PlanSchedule(nil) = %+v, want empty", sched)
	}
}
