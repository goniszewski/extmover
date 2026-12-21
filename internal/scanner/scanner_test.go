package scanner

import (
	"os"
	"path/filepath"
	"testing"

	"extmover/internal/disks"
	"extmover/internal/registry"
)

// chdir moves the test's working directory and restores it on cleanup
// (t.Chdir needs a newer language version than go.mod pins).
func chdir(t *testing.T, dir string) {
	t.Helper()
	orig, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.Chdir(orig); err != nil {
			t.Errorf("restore working directory: %v", err)
		}
	})
}

// scanFixture builds a fake external volume at <root>/Volumes/Ext holding
// one project, and a home directory beside it, so links can be aimed at the
// volume root or at a strict descendant of the mount point.
func scanFixture(t *testing.T) (home, volMount string, vols []disks.Volume) {
	t.Helper()
	root := t.TempDir()
	volMount = filepath.Join(root, "Volumes", "Ext")
	if err := os.MkdirAll(filepath.Join(volMount, "proj"), 0o755); err != nil {
		t.Fatal(err)
	}
	home = filepath.Join(root, "home")
	if err := os.MkdirAll(home, 0o755); err != nil {
		t.Fatal(err)
	}
	return home, volMount, []disks.Volume{{UUID: "V-1", Name: "Ext", MountPoint: volMount}}
}

// TestScanSkipsVolumeRootLinks: a convenience link to a whole volume — and
// its trailing-slash form — is never a candidate. Only strict descendants
// of a mount point are importable, so a link like ~/Ext can never become a
// restorable entry whose restore empties the volume.
func TestScanSkipsVolumeRootLinks(t *testing.T) {
	home, volMount, vols := scanFixture(t)
	for name, target := range map[string]string{
		"RootLink":      volMount,
		"RootLinkSlash": volMount + "/",
		"ProjLink":      filepath.Join(volMount, "proj"),
	} {
		if err := os.Symlink(target, filepath.Join(home, name)); err != nil {
			t.Fatal(err)
		}
	}

	cands, err := Scan([]string{home}, vols, &registry.Registry{})
	if err != nil {
		t.Fatal(err)
	}
	if len(cands) != 1 {
		t.Fatalf("Scan returned %d candidates, want exactly the descendant link: %+v", len(cands), cands)
	}
	if want := filepath.Join(home, "ProjLink"); cands[0].Source != want {
		t.Fatalf("Source = %q, want %q", cands[0].Source, want)
	}
	if want := filepath.Join(volMount, "proj"); cands[0].ExternalPath != want {
		t.Fatalf("ExternalPath = %q, want cleaned %q", cands[0].ExternalPath, want)
	}
}

// TestScanNormalizesRelativeRoots: walking a relative root records absolute
// sources — a relative source would resolve against whatever directory a
// later command runs in and defeat the already-registered check — and a
// second scan of the same tree finds nothing new.
func TestScanNormalizesRelativeRoots(t *testing.T) {
	home, volMount, vols := scanFixture(t)
	if err := os.Symlink(volMount+"/proj/", filepath.Join(home, "proj")); err != nil {
		t.Fatal(err)
	}
	chdir(t, filepath.Dir(home))

	cands, err := Scan([]string{"home"}, vols, &registry.Registry{})
	if err != nil {
		t.Fatal(err)
	}
	if len(cands) != 1 {
		t.Fatalf("Scan returned %d candidates: %+v", len(cands), cands)
	}
	if !filepath.IsAbs(cands[0].Source) {
		t.Fatalf("Source %q is relative; registry sources must be absolute", cands[0].Source)
	}
	if want := filepath.Join(volMount, "proj"); cands[0].ExternalPath != want {
		t.Fatalf("ExternalPath = %q, want cleaned %q", cands[0].ExternalPath, want)
	}

	reg := &registry.Registry{Entries: []*registry.Entry{{Source: cands[0].Source}}}
	again, err := Scan([]string{"home"}, vols, reg)
	if err != nil {
		t.Fatal(err)
	}
	if len(again) != 0 {
		t.Fatalf("second scan re-found a registered source: %+v", again)
	}
}

// TestScanExpandsTildeRoot: a root argument the shell did not expand (for
// example, one that was quoted) is walked as $HOME/<name>, not literally.
func TestScanExpandsTildeRoot(t *testing.T) {
	_, volMount, vols := scanFixture(t)
	tmpHome := t.TempDir()
	docs := filepath.Join(tmpHome, "docs")
	if err := os.MkdirAll(docs, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(volMount, "proj"), filepath.Join(docs, "proj")); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", tmpHome)

	cands, err := Scan([]string{"~/docs"}, vols, &registry.Registry{})
	if err != nil {
		t.Fatal(err)
	}
	if len(cands) != 1 {
		t.Fatalf("Scan returned %d candidates: %+v", len(cands), cands)
	}
	if want := filepath.Join(docs, "proj"); cands[0].Source != want {
		t.Fatalf("Source = %q, want %q", cands[0].Source, want)
	}
}

// TestScanSkipsMissingRoot keeps today's tolerance: an absent root is
// skipped without an error.
func TestScanSkipsMissingRoot(t *testing.T) {
	home, _, vols := scanFixture(t)
	cands, err := Scan([]string{filepath.Join(home, "missing")}, vols, &registry.Registry{})
	if err != nil {
		t.Fatalf("Scan errored on a missing root: %v", err)
	}
	if len(cands) != 0 {
		t.Fatalf("Scan returned candidates for a missing root: %+v", cands)
	}
}

// TestScanFindsNestedSubPathLink pins the reported import scenario: a link
// nested one directory below the scan root (Downloads/archives) whose
// target is a strict descendant of the volume mount point, spelled with a
// trailing slash (mac_mini_ext/Downloads-archive/), is imported with the
// cleaned target path.
func TestScanFindsNestedSubPathLink(t *testing.T) {
	home, volMount, vols := scanFixture(t)
	downloads := filepath.Join(home, "Downloads")
	if err := os.MkdirAll(downloads, 0o755); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(volMount, "proj") + "/"
	if err := os.Symlink(target, filepath.Join(downloads, "archives")); err != nil {
		t.Fatal(err)
	}

	cands, err := Scan([]string{home}, vols, &registry.Registry{})
	if err != nil {
		t.Fatal(err)
	}
	if len(cands) != 1 {
		t.Fatalf("Scan returned %d candidates, want the nested sub-path link: %+v", len(cands), cands)
	}
	if want := filepath.Join(downloads, "archives"); cands[0].Source != want {
		t.Fatalf("Source = %q, want %q", cands[0].Source, want)
	}
	if want := filepath.Join(volMount, "proj"); cands[0].ExternalPath != want {
		t.Fatalf("ExternalPath = %q, want cleaned %q", cands[0].ExternalPath, want)
	}
	if cands[0].DiskUUID != "V-1" {
		t.Fatalf("DiskUUID = %q, want V-1", cands[0].DiskUUID)
	}
}
