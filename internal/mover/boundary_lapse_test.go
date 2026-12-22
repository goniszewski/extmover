package mover

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// The preview→mutation boundary: Move's shared preflight (PlanMove) is a
// preview, and any other process can lapse its predicates in the window
// before the first write. Whatever lapsed there — a deleted source, a
// source swapped for a symlink, a destination that appeared — must refuse
// the move with the plan-shaped error before any filesystem effect, never
// copy over or destroy the foreign state.
//
// The tests interfere from the OnPlan seam, which fires after the preflight
// and immediately before the first write: the deterministic stand-in for
// that window. Every fixture lives in one temp HOME (also pinned, so the
// manifest store stays inside it) and no test touches a host path.

// refuseCheckFailed asserts err is the plan-shaped refusal carrying a
// failed check of exactly name.
func refuseCheckFailed(t *testing.T, err error, name string) *PlanError {
	t.Helper()
	if err == nil {
		t.Fatalf("Move succeeded despite a lapsed %s predicate", name)
	}
	var pe *PlanError
	if !errors.As(err, &pe) {
		t.Fatalf("error is %T (%v), want *PlanError", err, err)
	}
	if pe.Plan.Admissible {
		t.Fatal("refusal plan is marked admissible")
	}
	for _, c := range pe.Plan.Checks {
		if c.Name == name {
			if c.OK {
				t.Fatalf("refusal plan reports %s as ok", name)
			}
			if c.Detail == "" {
				t.Fatalf("refusal plan reports %s failed with no detail", name)
			}
			return pe
		}
	}
	t.Fatalf("refusal plan has no failed %s check; checks: %+v", name, pe.Plan.Checks)
	return nil
}

// TestMoveLapseControl is the negative control: the OnPlan seam fires with
// no interference and the move completes exactly as without the harness.
func TestMoveLapseControl(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	fx := makeFidelityFixture(t, filepath.Join(home, "src", "item"))
	dst := filepath.Join(home, "Volumes", "TestDisk", "item")

	sawPlan := false
	entry, err := Move(MoveOptions{
		Source:      fx.root,
		Destination: dst,
		OnPlan:      func(plan Plan) { sawPlan = true },
	})
	if err != nil {
		t.Fatalf("control move failed: %v", err)
	}
	if !sawPlan {
		t.Fatal("OnPlan never fired; harness is not positioned in the window")
	}
	if got := linkTarget(t, fx.root); got != dst {
		t.Fatalf("source link target %q, want %q", got, dst)
	}
	requireNotExist(t, filepath.Join(home, "Volumes", "TestDisk", "item.pre-symlink-backup"), "backup")
	_ = entry
}

// TestMoveRefusesSourceDeletedAfterPreview: the source vanishes after the
// preview. The move must refuse with the plan-shaped source_exists refusal
// and write nothing at the destination.
func TestMoveRefusesSourceDeletedAfterPreview(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	fx := makeFidelityFixture(t, filepath.Join(home, "src", "item"))
	dst := filepath.Join(home, "Volumes", "TestDisk", "item")

	_, err := Move(MoveOptions{
		Source:      fx.root,
		Destination: dst,
		OnPlan:      func(Plan) { os.RemoveAll(fx.root) },
	})
	refuseCheckFailed(t, err, "source_exists")
	requireNotExist(t, dst, "destination copy")
	requireNotExist(t, fx.root+".pre-symlink-backup", "source backup")
}

// TestMoveRefusesSourceSwappedForSymlinkAfterPreview: the source tree is
// replaced by a symlink to foreign data after the preview. The move must
// refuse as an already-symlink source before copying anything: the foreign
// data stays exactly where it was and nothing is written at the
// destination.
func TestMoveRefusesSourceSwappedForSymlinkAfterPreview(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	fx := makeFidelityFixture(t, filepath.Join(home, "src", "item"))
	dst := filepath.Join(home, "Volumes", "TestDisk", "item")

	foreign := filepath.Join(home, "elsewhere", "stranger")
	foreignSentinel := filepath.Join(foreign, "keep.txt")
	writeFile(t, foreignSentinel, "foreign data\n")
	foreignBefore, err := buildManifest(foreign)
	if err != nil {
		t.Fatalf("manifest foreign: %v", err)
	}

	_, err = Move(MoveOptions{
		Source:      fx.root,
		Destination: dst,
		OnPlan: func(Plan) {
			os.RemoveAll(fx.root)
			mustSymlink(t, foreign, fx.root)
		},
	})
	refuseCheckFailed(t, err, "source_not_symlink")
	if !errors.Is(err, ErrAlreadySymlink) {
		t.Fatalf("refusal does not unwrap to ErrAlreadySymlink: %v", err)
	}
	if got := linkTarget(t, fx.root); got != foreign {
		t.Fatalf("foreign symlink disturbed: %q", got)
	}
	foreignNow, err := buildManifest(foreign)
	if err != nil {
		t.Fatalf("manifest foreign after refusal: %v", err)
	}
	if diffs := compareManifests(foreignBefore, foreignNow); len(diffs) > 0 {
		t.Fatalf("foreign data modified by refused move: %v", diffs)
	}
	requireNotExist(t, dst, "destination copy")
}

// TestMoveRefusesDestinationAppearedAfterPreview is the duplicate
// destination: a directory with its own content appears at the destination
// after the preview. Copying into it would merge, and the fidelity
// cleanup would then RemoveAll the foreign tree; the move must instead
// refuse before any write and leave the foreign content byte-identical.
func TestMoveRefusesDestinationAppearedAfterPreview(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	fx := makeFidelityFixture(t, filepath.Join(home, "src", "item"))
	dst := filepath.Join(home, "Volumes", "TestDisk", "item")

	_, err := Move(MoveOptions{
		Source:      fx.root,
		Destination: dst,
		OnPlan: func(Plan) {
			writeFile(t, filepath.Join(dst, "keep.txt"), "foreign data\n")
		},
	})
	// The foreign content must survive the refusal byte-for-byte, and none
	// of the source's own files may have been merged in beside it. These
	// state assertions come before the refusal-shape assertion, so a run
	// against an unguarded move names the destruction itself.
	assertFileContent(t, filepath.Join(dst, "keep.txt"), "foreign data\n")
	requireNotExist(t, filepath.Join(dst, "doc.txt"), "source file merged into foreign destination")
	if fi := mustLstat(t, fx.root); fi.Mode()&os.ModeSymlink != 0 {
		t.Fatal("source was replaced by a symlink")
	}
	requireNotExist(t, fx.root+".pre-symlink-backup", "source backup")
	refuseCheckFailed(t, err, "destination_free")
}

// TestMoveRefusesDestinationFileAppearedAfterPreview is the single-file
// twin: a foreign file appears at the destination after the preview, where
// the ditto path would overwrite it silently and the move would complete
// on top of third-party data. The move must refuse and leave the foreign
// file's content exactly as it was.
func TestMoveRefusesDestinationFileAppearedAfterPreview(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	src := filepath.Join(home, "src", "plain.txt")
	writeFile(t, src, "source payload\n")
	dst := filepath.Join(home, "Volumes", "TestDisk", "plain.txt")

	_, err := Move(MoveOptions{
		Source:      src,
		Destination: dst,
		OnPlan: func(Plan) {
			writeFile(t, dst, "foreign payload\n")
		},
	})
	// The foreign file must still hold its own content: asserted before the
	// refusal-shape assertion, so a run against an unguarded move names the
	// silent overwrite itself.
	assertFileContent(t, dst, "foreign payload\n")
	if fi := mustLstat(t, src); fi.Mode()&os.ModeSymlink != 0 {
		t.Fatal("source was replaced by a symlink")
	}
	requireNotExist(t, src+".pre-symlink-backup", "source backup")
	refuseCheckFailed(t, err, "destination_free")
}
