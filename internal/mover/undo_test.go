package mover

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"extmover/internal/registry"
)

// swapCommit points the undo commit seam at an explicit registry path so
// tests exercise the real transaction body without touching the user's
// registry.
func swapCommit(t *testing.T, regPath string) {
	t.Helper()
	orig := seamCommit
	seamCommit = func(fn func(*registry.Registry) error) (*registry.Registry, error) {
		return registry.MutatePath(regPath, fn)
	}
	t.Cleanup(func() { seamCommit = orig })
}

// seedRegistry writes the given entries into a fresh registry file at
// regPath through the real transaction path.
func seedRegistry(t *testing.T, regPath string, entries ...*registry.Entry) {
	t.Helper()
	_, err := registry.MutatePath(regPath, func(r *registry.Registry) error {
		for _, e := range entries {
			r.Add(e)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("seed registry: %v", err)
	}
}

// mtimeSnapshot records the modification time of every real file and
// directory under root (symlinks excluded: copy tools do not preserve link
// mtimes and the fidelity layer does not verify them either).
func mtimeSnapshot(t *testing.T, root string) map[string]time.Time {
	t.Helper()
	m := map[string]time.Time{}
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.Type()&fs.ModeSymlink != 0 {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		m[filepath.ToSlash(rel)] = info.ModTime()
		return nil
	})
	if err != nil {
		t.Fatalf("mtime snapshot %s: %v", root, err)
	}
	return m
}

// TestUndoRoundTripPreservesFidelity is the golden path: forward move then
// undo restores the original tree byte-for-byte, with permission modes,
// extended attributes, and modification times intact, removes the external
// copy, and untracks the entry.
func TestUndoRoundTripPreservesFidelity(t *testing.T) {
	tests := []struct {
		name string
		// mtimeTolerance reflects the copy tool's timestamp precision:
		// ditto preserves nanoseconds, but the macOS rsync (openrsync)
		// truncates directory trees to whole seconds — a pre-existing
		// property of every directory move, forward or reversed.
		mtimeTolerance time.Duration
		setup          func(t *testing.T, home string) (src string, before map[string]manifestEntry, mtimes map[string]time.Time)
		isDir          bool
	}{{
		name:           "directory tree",
		mtimeTolerance: time.Second,
		setup: func(t *testing.T, home string) (string, map[string]manifestEntry, map[string]time.Time) {
			fx := makeFidelityFixture(t, filepath.Join(home, "src", "item"))
			before, err := buildManifest(fx.root)
			if err != nil {
				t.Fatalf("manifest source: %v", err)
			}
			return fx.root, before, mtimeSnapshot(t, fx.root)
		},
		isDir: true,
	}, {
		name:           "single file with xattr and old mtime",
		mtimeTolerance: 0,
		setup: func(t *testing.T, home string) (string, map[string]manifestEntry, map[string]time.Time) {
			src := filepath.Join(home, "src", "plain file ünïcode.txt")
			writeFile(t, src, "single file payload\n")
			old := time.Date(2024, 3, 4, 5, 6, 7, 0, time.UTC)
			if err := os.Chtimes(src, old, old); err != nil {
				t.Fatalf("chtimes: %v", err)
			}
			if xattrsSupportedInTests {
				setTestXattr(t, src, "com.example.shift", "single-file-xattr")
			}
			before, err := buildManifest(src)
			if err != nil {
				t.Fatalf("manifest source: %v", err)
			}
			return src, before, mtimeSnapshot(t, src)
		},
		isDir: false,
	}}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			home := t.TempDir()
			t.Setenv("HOME", home)
			regPath := filepath.Join(home, "registry.json")
			swapCommit(t, regPath)

			src, before, mtimes := tt.setup(t, home)

			dst := filepath.Join(home, "Volumes", "TestDisk", "extmover", filepath.Base(src))
			entry, err := Move(MoveOptions{Source: src, Destination: dst, DiskUUID: "U-1", DiskName: "TestDisk"})
			if err != nil {
				t.Fatalf("Move: %v", err)
			}
			entry.MovedAt = time.Date(2026, 9, 13, 10, 0, 0, 0, time.UTC)
			entry.ID = "01K5ZQ00000000000000000UND"
			seedRegistry(t, regPath, entry)

			if err := Undo(UndoOptions{Entry: entry}); err != nil {
				t.Fatalf("Undo: %v", err)
			}

			restored, err := buildManifest(src)
			if err != nil {
				t.Fatalf("manifest restored: %v", err)
			}
			if diffs := compareManifests(before, restored); len(diffs) > 0 {
				t.Fatalf("undo lost fidelity: %v", diffs)
			}
			if fi := mustLstat(t, src); fi.Mode()&os.ModeSymlink != 0 || fi.IsDir() != tt.isDir {
				t.Fatalf("restored source has wrong shape: %v", fi.Mode())
			}
			for rel, want := range mtimes {
				fi, err := os.Lstat(filepath.Join(src, filepath.FromSlash(rel)))
				if err != nil {
					t.Fatalf("lstat restored %s: %v", rel, err)
				}
				drift := fi.ModTime().Sub(want)
				if drift < 0 {
					drift = -drift
				}
				if drift > tt.mtimeTolerance {
					t.Errorf("%s mtime drifted across move+undo: got %v, want %v (tolerance %v)",
						rel, fi.ModTime(), want, tt.mtimeTolerance)
				}
			}
			if xattrsSupportedInTests {
				carrier := src
				if tt.isDir {
					carrier = filepath.Join(src, "attr.txt")
				}
				xa, err := xattrMap(carrier)
				if err != nil {
					t.Fatalf("xattr map restored: %v", err)
				}
				if _, ok := xa["com.example.shift"]; !ok {
					t.Errorf("com.example.shift did not survive the round trip: %v", xa)
				}
			}

			requireNotExist(t, dst, "external copy")
			requireNotExist(t, src+undoTempSuffix, "undo staging copy")

			onDisk, err := registry.MutatePath(regPath, func(*registry.Registry) error { return nil })
			if err != nil {
				t.Fatal(err)
			}
			if len(onDisk.Entries) != 0 {
				t.Fatalf("undo did not untrack the entry: %+v", onDisk.Entries)
			}
		})
	}
}

// TestUndoCarriesPostMoveEditsHome pins the documented semantics: content
// edited through the symlink after the move is the live data, so undo
// brings the edited content back instead of refusing. An edit through the
// symlink is manifest drift, so the accept path — re-baselining the
// current external state, what `extmover verify <src> --baseline` does —
// precedes the undo.
func TestUndoCarriesPostMoveEditsHome(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	regPath := filepath.Join(home, "registry.json")
	swapCommit(t, regPath)

	fx := makeFidelityFixture(t, filepath.Join(home, "src", "item"))
	dst := filepath.Join(home, "Volumes", "TestDisk", "item")
	entry, err := Move(MoveOptions{Source: fx.root, Destination: dst})
	if err != nil {
		t.Fatalf("Move: %v", err)
	}
	seedRegistry(t, regPath, entry)

	edited := "edited through the symlink after the move\n"
	if err := os.WriteFile(filepath.Join(fx.root, "doc.txt"), []byte(edited), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := Undo(UndoOptions{Entry: entry}); err == nil {
		t.Fatal("undo must refuse a post-move edit before it is re-baselined")
	}
	if _, err := WriteBaselineManifest(entry); err != nil {
		t.Fatalf("WriteBaselineManifest (the verify --baseline path): %v", err)
	}

	if err := Undo(UndoOptions{Entry: entry}); err != nil {
		t.Fatalf("Undo after re-baseline: %v", err)
	}
	assertFileContent(t, filepath.Join(fx.root, "doc.txt"), edited)
	requireNotExist(t, dst, "external copy")
}

// TestUndoChecksumRefusalLeavesEverythingIntact drives the checksum gate:
// a staged copy that fails manifest verification is discarded and nothing
// else — symlink, external copy, registry — is touched.
func TestUndoChecksumRefusalLeavesEverythingIntact(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	regPath := filepath.Join(home, "registry.json")
	swapCommit(t, regPath)

	fx := makeFidelityFixture(t, filepath.Join(home, "src", "item"))
	dst := filepath.Join(home, "Volumes", "TestDisk", "item")
	entry, err := Move(MoveOptions{Source: fx.root, Destination: dst})
	if err != nil {
		t.Fatalf("Move: %v", err)
	}
	seedRegistry(t, regPath, entry)
	externalBefore, err := buildManifest(dst)
	if err != nil {
		t.Fatalf("manifest external: %v", err)
	}
	regBefore, err := os.ReadFile(regPath)
	if err != nil {
		t.Fatal(err)
	}

	stubCopy(t, func(t *testing.T, staged string) {
		p := filepath.Join(staged, "doc.txt")
		data, err := os.ReadFile(p)
		if err != nil {
			t.Fatalf("read: %v", err)
		}
		data[0] ^= 0xFF
		if err := os.WriteFile(p, data, 0o644); err != nil {
			t.Fatalf("write: %v", err)
		}
	})

	err = Undo(UndoOptions{Entry: entry})
	if err == nil {
		t.Fatal("Undo succeeded despite a corrupt staging copy")
	}
	var fe *FidelityError
	if !errors.As(err, &fe) {
		t.Fatalf("error is %T (%v), want *FidelityError", err, err)
	}
	if fe.Phase != "undo" {
		t.Fatalf("FidelityError phase = %q, want undo", fe.Phase)
	}

	if got := linkTarget(t, fx.root); got != dst {
		t.Fatalf("source symlink rewritten after refused undo: %q", got)
	}
	externalNow, err := buildManifest(dst)
	if err != nil {
		t.Fatalf("manifest external after refusal: %v", err)
	}
	if diffs := compareManifests(externalBefore, externalNow); len(diffs) > 0 {
		t.Fatalf("external copy was modified by a refused undo: %v", diffs)
	}
	requireNotExist(t, fx.root+undoTempSuffix, "undo staging copy")
	regAfter, err := os.ReadFile(regPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(regBefore) != string(regAfter) {
		t.Error("registry changed despite checksum refusal")
	}
}

// TestUndoRefusesChangedTarget is the changed-target guard matrix: any
// state at the original location other than the recorded symlink refuses
// the undo before any write, leaving the target, the external copy, and
// the registry untouched.
func TestUndoRefusesChangedTarget(t *testing.T) {
	tests := []struct {
		name       string
		mutate     func(t *testing.T, src, dst string)
		wantErr    error
		wantSubstr string
	}{{
		name: "real file at original location",
		mutate: func(t *testing.T, src, dst string) {
			if err := os.Remove(src); err != nil {
				t.Fatal(err)
			}
			writeFile(t, src, "real data — must survive\n")
		},
		wantErr: ErrUnsafeSource,
	}, {
		name: "real directory at original location",
		mutate: func(t *testing.T, src, dst string) {
			if err := os.Remove(src); err != nil {
				t.Fatal(err)
			}
			writeFile(t, filepath.Join(src, "inner.txt"), "real data — must survive\n")
		},
		wantErr: ErrUnsafeSource,
	}, {
		name: "symlink repointed elsewhere",
		mutate: func(t *testing.T, src, dst string) {
			if err := os.Remove(src); err != nil {
				t.Fatal(err)
			}
			other := src + ".other"
			writeFile(t, other, "somewhere else\n")
			mustSymlink(t, other, src)
		},
		wantSubstr: "no longer points at",
	}, {
		name:       "original location removed",
		mutate:     func(t *testing.T, src, dst string) { os.Remove(src) },
		wantSubstr: "is gone",
	}}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			home := t.TempDir()
			t.Setenv("HOME", home)
			regPath := filepath.Join(home, "registry.json")
			swapCommit(t, regPath)

			fx := makeFidelityFixture(t, filepath.Join(home, "src", "item"))
			dst := filepath.Join(home, "Volumes", "TestDisk", "item")
			entry, err := Move(MoveOptions{Source: fx.root, Destination: dst})
			if err != nil {
				t.Fatalf("Move: %v", err)
			}
			seedRegistry(t, regPath, entry)
			regBefore, err := os.ReadFile(regPath)
			if err != nil {
				t.Fatal(err)
			}

			tt.mutate(t, fx.root, dst)

			if err := Undo(UndoOptions{Entry: entry}); err == nil {
				t.Fatal("Undo succeeded despite a changed target")
			} else {
				if tt.wantErr != nil && !errors.Is(err, tt.wantErr) {
					t.Fatalf("error = %v, want %v", err, tt.wantErr)
				}
				if tt.wantSubstr != "" && !strings.Contains(err.Error(), tt.wantSubstr) {
					t.Fatalf("error %q does not mention %q", err, tt.wantSubstr)
				}
			}

			requireNotExist(t, fx.root+undoTempSuffix, "undo staging copy")
			if _, err := os.Stat(dst); err != nil {
				t.Fatalf("external copy vanished during refused undo: %v", err)
			}
			regAfter, err := os.ReadFile(regPath)
			if err != nil {
				t.Fatal(err)
			}
			if string(regBefore) != string(regAfter) {
				t.Error("registry changed despite changed-target refusal")
			}
		})
	}
}

// TestUndoRefusesMidMoveMarkers proves the concurrency guard refuses while
// a move, restore, or undo staging file sits at the entry's paths.
func TestUndoRefusesMidMoveMarkers(t *testing.T) {
	markers := []string{".pre-symlink-backup", ".restore-tmp", undoTempSuffix}
	for _, suffix := range markers {
		t.Run(suffix, func(t *testing.T) {
			home := t.TempDir()
			t.Setenv("HOME", home)
			regPath := filepath.Join(home, "registry.json")
			swapCommit(t, regPath)

			fx := makeFidelityFixture(t, filepath.Join(home, "src", "item"))
			dst := filepath.Join(home, "Volumes", "TestDisk", "item")
			entry, err := Move(MoveOptions{Source: fx.root, Destination: dst})
			if err != nil {
				t.Fatalf("Move: %v", err)
			}
			seedRegistry(t, regPath, entry)
			writeFile(t, fx.root+suffix, "staging data")

			err = Undo(UndoOptions{Entry: entry})
			if err == nil {
				t.Fatal("Undo succeeded despite an in-progress marker")
			}
			if !strings.Contains(err.Error(), "another operation") {
				t.Fatalf("error %q does not name the marker guard", err)
			}
			if got := linkTarget(t, fx.root); got != dst {
				t.Fatalf("source symlink rewritten: %q", got)
			}
			if _, err := os.Stat(dst); err != nil {
				t.Fatalf("external copy removed by refused undo: %v", err)
			}
			if _, err := os.Stat(fx.root + suffix); err != nil {
				t.Fatalf("marker file vanished: %v", err)
			}
		})
	}
}

// TestUndoRefusesNewerMoveRegisteredMidFlight is the concurrency guard: a
// forward move that commits its entry while the undo copy runs re-routes
// the undo into a clean refusal inside the transaction, leaving the
// registry byte-for-byte untouched.
func TestUndoRefusesNewerMoveRegisteredMidFlight(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	regPath := filepath.Join(home, "registry.json")
	swapCommit(t, regPath)

	fx := makeFidelityFixture(t, filepath.Join(home, "src", "item"))
	dst := filepath.Join(home, "Volumes", "TestDisk", "item")
	entry, err := Move(MoveOptions{Source: fx.root, Destination: dst})
	if err != nil {
		t.Fatalf("Move: %v", err)
	}
	entry.ID = "01K5ZQ00000000000000000OLD"
	entry.MovedAt = time.Date(2026, 9, 13, 10, 0, 0, 0, time.UTC)
	seedRegistry(t, regPath, entry)
	regBefore, err := os.ReadFile(regPath)
	if err != nil {
		t.Fatal(err)
	}

	orig := seamCommit
	seamCommit = func(fn func(*registry.Registry) error) (*registry.Registry, error) {
		return registry.MutatePath(regPath, func(r *registry.Registry) error {
			// Simulate a concurrent forward move committing first.
			r.Add(&registry.Entry{
				ID:           "01K5ZQ00000000000000000NEW",
				Source:       "/somewhere/else",
				ExternalPath: "/Volumes/TestDisk/else",
				DiskUUID:     "U-2",
				DiskName:     "TestDisk",
				MovedAt:      entry.MovedAt.Add(time.Hour),
			})
			return fn(r)
		})
	}
	t.Cleanup(func() { seamCommit = orig })

	err = Undo(UndoOptions{Entry: entry})
	if err == nil {
		t.Fatal("Undo succeeded despite a newer registered move")
	}
	if !strings.Contains(err.Error(), "only the latest move can be undone") {
		t.Fatalf("error %q does not name the latest-move guard", err)
	}

	if got := linkTarget(t, fx.root); got != dst {
		t.Fatalf("source symlink rewritten by refused undo: %q", got)
	}
	if _, err := os.Stat(dst); err != nil {
		t.Fatalf("external copy removed by refused undo: %v", err)
	}
	requireNotExist(t, fx.root+undoTempSuffix, "undo staging copy")
	regAfter, err := os.ReadFile(regPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(regBefore) != string(regAfter) {
		t.Error("registry changed despite commit-time refusal")
	}
}

// TestUndoTransactionalityOnUnreadableRegistry proves that a commit that
// cannot even load the registry leaves every artifact intact: the corrupt
// file is not clobbered, the staging copy is cleaned, and the filesystem
// state is untouched.
func TestUndoTransactionalityOnUnreadableRegistry(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	regPath := filepath.Join(home, "registry.json")
	swapCommit(t, regPath)

	fx := makeFidelityFixture(t, filepath.Join(home, "src", "item"))
	dst := filepath.Join(home, "Volumes", "TestDisk", "item")
	entry, err := Move(MoveOptions{Source: fx.root, Destination: dst})
	if err != nil {
		t.Fatalf("Move: %v", err)
	}
	seedRegistry(t, regPath, entry)

	garbage := []byte("{not json at all")
	if err := os.WriteFile(regPath, garbage, 0o644); err != nil {
		t.Fatal(err)
	}

	err = Undo(UndoOptions{Entry: entry})
	if err == nil {
		t.Fatal("Undo succeeded despite an unreadable registry")
	}
	after, err := os.ReadFile(regPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != string(garbage) {
		t.Error("corrupt registry was overwritten by a failed undo")
	}
	if got := linkTarget(t, fx.root); got != dst {
		t.Fatalf("source symlink rewritten: %q", got)
	}
	if _, err := os.Stat(dst); err != nil {
		t.Fatalf("external copy removed: %v", err)
	}
	requireNotExist(t, fx.root+undoTempSuffix, "undo staging copy")
}

// TestPlanUndoChecks drives the reverse plan at the table level.
func TestPlanUndoChecks(t *testing.T) {
	freshReg := func(entries ...*registry.Entry) *registry.Registry {
		r := &registry.Registry{Version: 1, Entries: []*registry.Entry{}}
		for _, e := range entries {
			r.Add(e)
		}
		return r
	}
	base := func(t *testing.T) (*registry.Entry, *registry.Registry, string) {
		home := t.TempDir()
		t.Setenv("HOME", home)
		fx := makeFidelityFixture(t, filepath.Join(home, "src", "item"))
		dst := filepath.Join(home, "Volumes", "TestDisk", "item")
		entry, err := Move(MoveOptions{Source: fx.root, Destination: dst, DiskUUID: "U-1", DiskName: "TestDisk"})
		if err != nil {
			t.Fatalf("Move: %v", err)
		}
		return entry, freshReg(entry), home
	}

	t.Run("healthy plan is admissible with totals", func(t *testing.T) {
		entry, reg, _ := base(t)
		p := PlanUndo(reg, entry)
		if !p.Admissible {
			t.Fatalf("plan inadmissible: %+v", p)
		}
		if p.Source != entry.Source || p.Destination != entry.ExternalPath {
			t.Fatalf("plan paths = %s -> %s", p.Source, p.Destination)
		}
		if p.LogicalBytes != entry.SizeBytes || p.FileCount != 6 || p.DirCount != 3 || p.SymlinkCount != 1 {
			t.Fatalf("plan totals = %+v", p)
		}
		byName := map[string]PlanCheck{}
		for _, c := range p.Checks {
			byName[c.Name] = c
			if !c.OK {
				t.Errorf("check %s failed: %s", c.Name, c.Detail)
			}
		}
		for _, name := range []string{"entry_present", "entry_is_latest", "destination_present", "destination_readable", "source_is_recorded_symlink", "no_operation_in_progress"} {
			if _, ok := byName[name]; !ok {
				t.Errorf("check %q missing from plan", name)
			}
		}
	})

	t.Run("older entry is not the latest", func(t *testing.T) {
		entry, reg, _ := base(t)
		reg.Add(&registry.Entry{
			ID:           "01K5ZQ00000000000000000NEW",
			Source:       "/somewhere/else",
			ExternalPath: "/Volumes/TestDisk/else",
			MovedAt:      entry.MovedAt.Add(time.Hour),
		})
		p := PlanUndo(reg, entry)
		if p.Admissible {
			t.Fatal("plan admissible for a non-latest entry")
		}
		var c *PlanCheck
		for i := range p.Checks {
			if p.Checks[i].Name == "entry_is_latest" {
				c = &p.Checks[i]
			}
		}
		if c == nil || c.OK {
			t.Fatalf("entry_is_latest check = %+v, want failed", c)
		}
	})

	t.Run("missing external copy", func(t *testing.T) {
		entry, reg, _ := base(t)
		if err := os.RemoveAll(entry.ExternalPath); err != nil {
			t.Fatal(err)
		}
		p := PlanUndo(reg, entry)
		if p.Admissible {
			t.Fatal("plan admissible with the external copy gone")
		}
		err := (&UndoPlanError{Plan: p})
		if !errors.Is(err, ErrExternalMissing) {
			t.Fatalf("UndoPlanError does not unwrap to ErrExternalMissing: %v", err)
		}
	})

	t.Run("plan without registry skips registry checks", func(t *testing.T) {
		entry, _, _ := base(t)
		p := PlanUndo(nil, entry)
		if !p.Admissible {
			t.Fatalf("plan inadmissible: %+v", p)
		}
		for _, c := range p.Checks {
			if c.Name == "entry_present" || c.Name == "entry_is_latest" {
				t.Fatalf("registry check %s present without a registry", c.Name)
			}
		}
	})
}

// TestUndoRefusesForeignManifest is the undo twin of the restore identity
// case: a valid manifest belonging to another entry refuses the undo with
// a typed identity mismatch, leaving the symlink, the external tree, the
// staging path, the registry file, and the manifest file byte-identical.
func TestUndoRefusesForeignManifest(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	home := t.TempDir()
	t.Setenv("HOME", home)
	regPath := filepath.Join(home, "registry.json")
	swapCommit(t, regPath)

	fx := makeFidelityFixture(t, filepath.Join(home, "src", "item"))
	dst := filepath.Join(home, "Volumes", "TestDisk", "item")
	entry, err := Move(MoveOptions{Source: fx.root, Destination: dst})
	if err != nil {
		t.Fatalf("Move: %v", err)
	}
	seedRegistry(t, regPath, entry)
	other := foreignEntryWithManifest(t, home, "undo-foreign-other")
	copyForeignManifest(t, other, entry)

	externalBefore, err := buildManifest(dst)
	if err != nil {
		t.Fatalf("manifest external before undo: %v", err)
	}
	manifestBefore, err := os.ReadFile(ManifestPath(entry.ID))
	if err != nil {
		t.Fatal(err)
	}
	regBefore, err := os.ReadFile(regPath)
	if err != nil {
		t.Fatal(err)
	}

	err = Undo(UndoOptions{Entry: entry})
	if !errors.Is(err, ErrManifestIdentity) {
		t.Fatalf("err = %v, want ErrManifestIdentity", err)
	}
	var mm *ManifestIdentityMismatch
	if !errors.As(err, &mm) {
		t.Fatalf("error is %T (%v), want *ManifestIdentityMismatch", err, err)
	}

	if got := linkTarget(t, fx.root); got != dst {
		t.Fatalf("source symlink rewritten by refused undo: %q", got)
	}
	externalNow, err := buildManifest(dst)
	if err != nil {
		t.Fatalf("manifest external after refusal: %v", err)
	}
	if diffs := compareManifests(externalBefore, externalNow); len(diffs) > 0 {
		t.Fatalf("external copy modified by refused undo: %v", diffs)
	}
	requireNotExist(t, fx.root+undoTempSuffix, "undo staging copy")
	regAfter, err := os.ReadFile(regPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(regBefore) != string(regAfter) {
		t.Error("registry changed despite identity refusal")
	}
	manifestNow, err := os.ReadFile(ManifestPath(entry.ID))
	if err != nil {
		t.Fatal(err)
	}
	if string(manifestBefore) != string(manifestNow) {
		t.Error("manifest file rewritten by refused undo")
	}
}
