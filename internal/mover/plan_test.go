package mover

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"extmover/internal/disks"
)

// planFixture builds a small source tree with known logical size
// (11 + 6 + 2 = 19 bytes in 3 files, 2 dirs, 1 symlink) inside root, plus a
// fake external volume directory. It returns the source path, the volume
// mount point, and the default destination under the volume.
func planFixture(t *testing.T, root string) (src, volMount, dst string) {
	t.Helper()
	src = filepath.Join(root, "source", "item")
	volMount = filepath.Join(root, "TestDisk")
	dst = filepath.Join(volMount, "extmover", "item")

	writeFile(t, filepath.Join(src, "doc.txt"), "hello world")
	writeFile(t, filepath.Join(src, "sub", "nested.txt"), "nested")
	writeFile(t, filepath.Join(src, "run.sh"), "x\n")
	mustSymlink(t, "doc.txt", filepath.Join(src, "alias"))
	if err := os.Chmod(filepath.Join(src, "run.sh"), 0o755); err != nil {
		t.Fatal(err)
	}
	return src, volMount, dst
}

func planVol(mountPoint string) disks.Volume {
	return disks.Volume{UUID: "VOL-UUID-1", Name: "TestDisk", MountPoint: mountPoint}
}

func checkByName(p Plan) map[string]PlanCheck {
	m := make(map[string]PlanCheck, len(p.Checks))
	for _, c := range p.Checks {
		m[c.Name] = c
	}
	return m
}

func TestPlanMoveValidPlan(t *testing.T) {
	root := t.TempDir()
	t.Setenv("HOME", root)
	src, volMount, dst := planFixture(t, root)

	p := PlanMove(PlanOptions{Source: src, Destination: dst, Volume: planVol(volMount)})

	if !p.Admissible {
		t.Fatalf("plan must be admissible: %+v", p)
	}
	if p.SourceKind != "directory" {
		t.Fatalf("source_kind = %q, want directory", p.SourceKind)
	}
	if p.LogicalBytes != 19 {
		t.Fatalf("logical_bytes = %d, want 19", p.LogicalBytes)
	}
	if p.FileCount != 3 || p.DirCount != 2 || p.SymlinkCount != 1 || p.OtherCount != 0 {
		t.Fatalf("counts = f%d d%d s%d o%d, want 3/2/1/0", p.FileCount, p.DirCount, p.SymlinkCount, p.OtherCount)
	}
	byName := checkByName(p)
	for _, name := range []string{"source_exists", "source_not_symlink", "source_readable", "destination_free", "volume_identity", "volume_external", "volume_capacity"} {
		c, ok := byName[name]
		if !ok {
			t.Fatalf("check %q missing from plan", name)
		}
		if !c.OK {
			t.Fatalf("check %q failed: %s", name, c.Detail)
		}
	}
	// The destination parent is only created during the actual move; the
	// plan must warn about that rather than create it.
	if _, err := os.Stat(filepath.Join(volMount, "extmover")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("dry run created the destination parent: %v", err)
	}
	found := false
	for _, w := range p.Warnings {
		if strings.Contains(w, "created during the actual move") {
			found = true
		}
	}
	if !found {
		t.Fatalf("valid plan must warn about the destination parent: %v", p.Warnings)
	}
}

func TestPlanMoveDetectsBlockingStates(t *testing.T) {
	t.Run("missing source", func(t *testing.T) {
		root := t.TempDir()
		t.Setenv("HOME", root)
		_, volMount, dst := planFixture(t, root)
		p := PlanMove(PlanOptions{Source: filepath.Join(root, "source", "gone"), Destination: dst, Volume: planVol(volMount)})
		if p.Admissible || p.SourceKind != "missing" {
			t.Fatalf("admissible=%v kind=%q", p.Admissible, p.SourceKind)
		}
		if c := checkByName(p)["source_exists"]; c.OK {
			t.Fatal("source_exists must fail for a missing source")
		}
	})

	t.Run("source already a symlink", func(t *testing.T) {
		root := t.TempDir()
		t.Setenv("HOME", root)
		payload := filepath.Join(root, "ext", "item")
		writeFile(t, payload, "data")
		link := filepath.Join(root, "item")
		mustSymlink(t, payload, link)
		_, volMount, _ := planFixture(t, root)

		p := PlanMove(PlanOptions{Source: link, Destination: filepath.Join(volMount, "extmover", "item"), Volume: planVol(volMount)})
		if p.Admissible || p.SourceKind != "symlink" {
			t.Fatalf("admissible=%v kind=%q", p.Admissible, p.SourceKind)
		}
		if c := checkByName(p)["source_not_symlink"]; c.OK {
			t.Fatal("source_not_symlink must fail for a symlink source")
		}
	})

	t.Run("unreadable source subtree", func(t *testing.T) {
		root := t.TempDir()
		t.Setenv("HOME", root)
		src, volMount, dst := planFixture(t, root)
		sealed := filepath.Join(src, "sub")
		if err := os.Chmod(sealed, 0o000); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { os.Chmod(sealed, 0o755) })

		p := PlanMove(PlanOptions{Source: src, Destination: dst, Volume: planVol(volMount)})
		if p.Admissible {
			t.Fatal("plan must be inadmissible when a subtree is unreadable")
		}
		c := checkByName(p)["source_readable"]
		if c.OK {
			t.Fatal("source_readable must fail")
		}
		if !strings.Contains(c.Detail, sealed) {
			t.Fatalf("readability detail must name the unreadable path: %s", c.Detail)
		}
	})

	t.Run("unreadable file", func(t *testing.T) {
		root := t.TempDir()
		t.Setenv("HOME", root)
		src, volMount, dst := planFixture(t, root)
		sealed := filepath.Join(src, "doc.txt")
		if err := os.Chmod(sealed, 0o000); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { os.Chmod(sealed, 0o644) })

		p := PlanMove(PlanOptions{Source: src, Destination: dst, Volume: planVol(volMount)})
		if p.Admissible {
			t.Fatal("plan must be inadmissible when a file cannot be opened")
		}
		if c := checkByName(p)["source_readable"]; c.OK {
			t.Fatal("source_readable must fail for an unreadable file")
		}
	})

	t.Run("destination collision", func(t *testing.T) {
		root := t.TempDir()
		t.Setenv("HOME", root)
		src, volMount, dst := planFixture(t, root)
		writeFile(t, dst, "occupied")

		p := PlanMove(PlanOptions{Source: src, Destination: dst, Volume: planVol(volMount)})
		if p.Admissible {
			t.Fatal("plan must be inadmissible on collision")
		}
		if c := checkByName(p)["destination_free"]; c.OK || !strings.Contains(c.Detail, dst) {
			t.Fatalf("destination_free must fail naming the path: %+v", c)
		}
	})

	t.Run("destination escapes declared mount point", func(t *testing.T) {
		root := t.TempDir()
		t.Setenv("HOME", root)
		src, volMount, _ := planFixture(t, root)
		p := PlanMove(PlanOptions{Source: src, Destination: filepath.Join(root, "elsewhere", "item"), Volume: planVol(volMount)})
		if p.Admissible {
			t.Fatal("plan must be inadmissible when the destination escapes the volume")
		}
		if c := checkByName(p)["volume_identity"]; c.OK {
			t.Fatal("volume_identity must fail")
		}
	})

	t.Run("declared mount point hosts the internal volume", func(t *testing.T) {
		root := t.TempDir()
		t.Setenv("HOME", root)
		src, _, _ := planFixture(t, root)
		internal := "/Volumes/InternalDisk"

		orig := seamVolumeDevices
		seamVolumeDevices = func(path string) (int64, int64, error) { return 42, 42, nil }
		t.Cleanup(func() { seamVolumeDevices = orig })

		p := PlanMove(PlanOptions{Source: src, Destination: filepath.Join(internal, "extmover", "item"), Volume: disks.Volume{UUID: "U", Name: "InternalDisk", MountPoint: internal}})
		if p.Admissible {
			t.Fatal("plan must refuse the internal volume")
		}
		if c := checkByName(p)["volume_external"]; c.OK {
			t.Fatal("volume_external must fail for the internal volume")
		}
	})
}

func TestPlanMoveCapacity(t *testing.T) {
	root := t.TempDir()
	t.Setenv("HOME", root)
	src, volMount, dst := planFixture(t, root)

	t.Run("insufficient space refuses", func(t *testing.T) {
		orig := seamVolumeFree
		seamVolumeFree = func(string) (int64, error) { return 18, nil } // need = 19*105/100 = 19
		t.Cleanup(func() { seamVolumeFree = orig })
		p := PlanMove(PlanOptions{Source: src, Destination: dst, Volume: planVol(volMount)})
		if p.Admissible {
			t.Fatal("plan must be inadmissible without free space")
		}
		c := checkByName(p)["volume_capacity"]
		if c.OK || !strings.Contains(c.Detail, "insufficient free space") {
			t.Fatalf("volume_capacity must fail with detail: %+v", c)
		}
	})

	t.Run("exactly the 5% margin passes", func(t *testing.T) {
		orig := seamVolumeFree
		seamVolumeFree = func(string) (int64, error) { return 20, nil }
		t.Cleanup(func() { seamVolumeFree = orig })
		p := PlanMove(PlanOptions{Source: src, Destination: dst, Volume: planVol(volMount)})
		if !p.Admissible {
			t.Fatalf("plan must be admissible at need+1 bytes: %+v", p)
		}
	})

	t.Run("unqueryable space passes with warning", func(t *testing.T) {
		orig := seamVolumeFree
		seamVolumeFree = func(string) (int64, error) { return 0, os.ErrPermission }
		t.Cleanup(func() { seamVolumeFree = orig })
		p := PlanMove(PlanOptions{Source: src, Destination: dst, Volume: planVol(volMount)})
		if !p.Admissible {
			t.Fatalf("capacity must not block when unqueryable: %+v", p)
		}
		found := false
		for _, w := range p.Warnings {
			if strings.Contains(w, "capacity not verified") {
				found = true
			}
		}
		if !found {
			t.Fatalf("unqueryable capacity must warn: %v", p.Warnings)
		}
	})
}

func TestPlanMoveSymlinkAncestorWarnsButAdmits(t *testing.T) {
	root := t.TempDir()
	t.Setenv("HOME", root)
	_, volMount, _ := planFixture(t, root)

	// A source reached through a symlinked directory (the macOS /tmp case)
	// stays admissible but must be reported.
	realDir := filepath.Join(root, "real")
	writeFile(t, filepath.Join(realDir, "item", "doc.txt"), "hello world")
	link := filepath.Join(root, "link")
	mustSymlink(t, "real", link)
	src := filepath.Join(link, "item")

	p := PlanMove(PlanOptions{Source: src, Destination: filepath.Join(volMount, "extmover", "item"), Volume: planVol(volMount)})
	if !p.Admissible {
		t.Fatalf("ancestor symlink must warn, not refuse: %+v", p)
	}
	found := false
	for _, w := range p.Warnings {
		if strings.Contains(w, "ancestor") && strings.Contains(w, link) {
			found = true
		}
	}
	if !found {
		t.Fatalf("ancestor warning missing: %v", p.Warnings)
	}
}

// snapshotTree hashes every node under root (symlinks by target text) so a
// test can prove an operation changed nothing. Unreadable subtrees are
// recorded as their error text — deterministic on both sides of a
// comparison — rather than failing the snapshot.
func snapshotTree(t *testing.T, root string) map[string]string {
	t.Helper()
	snap := map[string]string{}
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			snap[path] = "error:" + err.Error()
			if d != nil && d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if d.Type()&fs.ModeSymlink != 0 {
			target, err := os.Readlink(path)
			if err != nil {
				return err
			}
			snap[path] = "link:" + target
			return nil
		}
		if d.IsDir() {
			snap[path] = "dir"
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		sum := sha256.Sum256(data)
		snap[path] = hex.EncodeToString(sum[:])
		return nil
	})
	if err != nil {
		t.Fatalf("snapshot %s: %v", root, err)
	}
	return snap
}

// TestMoveUsesSamePreflight proves the engine and the dry run cannot
// disagree: for every inadmissible fixture Move refuses with exactly the
// same failed checks PlanMove reported, and refuses before writing
// anything — the fixture tree stays byte-identical, no destination parent,
// no backup.
func TestMoveUsesSamePreflight(t *testing.T) {
	cases := []struct {
		name      string
		mutate    func(t *testing.T, root, src, volMount, dst string)
		wantFails []string
	}{
		{
			name:      "collision",
			mutate:    func(t *testing.T, root, src, volMount, dst string) { writeFile(t, dst, "occupied") },
			wantFails: []string{"destination_free"},
		},
		{
			name: "missing source",
			mutate: func(t *testing.T, root, src, volMount, dst string) {
				if err := os.RemoveAll(src); err != nil {
					t.Fatal(err)
				}
			},
			wantFails: []string{"source_exists"},
		},
		{
			name: "symlink source",
			mutate: func(t *testing.T, root, src, volMount, dst string) {
				if err := os.RemoveAll(src); err != nil {
					t.Fatal(err)
				}
				mustSymlink(t, filepath.Join(root, "elsewhere"), src)
			},
			wantFails: []string{"source_not_symlink"},
		},
		{
			name: "unreadable subtree",
			mutate: func(t *testing.T, root, src, volMount, dst string) {
				if err := os.Chmod(filepath.Join(src, "sub"), 0o000); err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { os.Chmod(filepath.Join(src, "sub"), 0o755) })
			},
			wantFails: []string{"source_readable"},
		},
		{
			name: "insufficient space",
			mutate: func(t *testing.T, root, src, volMount, dst string) {
				orig := seamVolumeFree
				seamVolumeFree = func(string) (int64, error) { return 1, nil }
				t.Cleanup(func() { seamVolumeFree = orig })
			},
			wantFails: []string{"volume_capacity"},
		},
	}

	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			root := t.TempDir()
			t.Setenv("HOME", root)
			src, volMount, dst := planFixture(t, root)
			tt.mutate(t, root, src, volMount, dst)
			before := snapshotTree(t, root)
			_, dstPreexists := os.Lstat(dst)

			opts := PlanOptions{Source: src, Destination: dst, Volume: planVol(volMount)}
			plan := PlanMove(opts)
			if plan.Admissible {
				t.Fatalf("fixture must be inadmissible: %+v", plan)
			}
			if !maps.Equal(before, snapshotTree(t, root)) {
				t.Fatal("PlanMove wrote to the fixture tree")
			}

			entry, err := Move(MoveOptions{Source: src, Destination: dst, DiskUUID: "VOL-UUID-1", DiskName: "TestDisk"})
			if err == nil {
				t.Fatal("Move must refuse an inadmissible plan")
			}
			if entry != nil {
				t.Fatalf("Move returned an entry on refusal: %+v", entry)
			}
			var pe *PlanError
			if !errors.As(err, &pe) {
				t.Fatalf("error is %T (%v), want *PlanError", err, err)
			}
			var gotFailed []string
			for _, c := range pe.Plan.Checks {
				if !c.OK {
					gotFailed = append(gotFailed, c.Name)
				}
			}
			if strings.Join(gotFailed, ",") != strings.Join(tt.wantFails, ",") {
				t.Fatalf("Move refused for %v, want %v (engine/plan disagreement)", gotFailed, tt.wantFails)
			}

			// Refusal happens before any write: the fixture tree is
			// byte-identical after the plan and after the refused move, and
			// no backup appeared. The extmover parent must not appear either
			// — unless the fixture's pre-existing collision created it.
			if !maps.Equal(before, snapshotTree(t, root)) {
				t.Fatal("tree changed across the refused move")
			}
			mustBeAbsent := []string{src + ".pre-symlink-backup"}
			if dstPreexists != nil { // dst did not pre-exist
				mustBeAbsent = append(mustBeAbsent, filepath.Join(volMount, "extmover"))
			}
			for _, p := range mustBeAbsent {
				if _, err := os.Lstat(p); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("%s exists after a refused move: %v", p, err)
				}
			}
		})
	}
}

// TestMoveSymlinkSourceSentinelMatches pins backward compatibility: the
// historic sentinel error is still matched through a plan refusal.
func TestMoveSymlinkSourceSentinelMatches(t *testing.T) {
	root := t.TempDir()
	t.Setenv("HOME", root)
	payload := filepath.Join(root, "ext", "item")
	writeFile(t, payload, "data")
	link := filepath.Join(root, "item")
	mustSymlink(t, payload, link)
	_, volMount, _ := planFixture(t, root)

	_, err := Move(MoveOptions{Source: link, Destination: filepath.Join(volMount, "extmover", "item")})
	if !errors.Is(err, ErrAlreadySymlink) {
		t.Fatalf("errors.Is(err, ErrAlreadySymlink) = false, err = %v", err)
	}
}

// TestMoveRecordsLogicalBytes pins the registry-size semantics: a moved
// entry records the logical byte total the preflight measured.
func TestMoveRecordsLogicalBytes(t *testing.T) {
	root := t.TempDir()
	t.Setenv("HOME", root)
	src, _, dst := planFixture(t, root)

	entry, err := Move(MoveOptions{Source: src, Destination: dst, DiskUUID: "VOL-UUID-1", DiskName: "TestDisk"})
	if err != nil {
		t.Fatalf("Move: %v", err)
	}
	if entry.SizeBytes != 19 {
		t.Fatalf("entry.SizeBytes = %d, want 19 (logical bytes)", entry.SizeBytes)
	}
}
