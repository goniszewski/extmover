package mover

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"extmover/internal/registry"
)

// copyBarrier substitutes copyPath with a fast in-process copy gated on a
// barrier that blocks BEFORE the staging path is created. This is the
// interleaving the old check-then-act marker scan could not see: an
// operation blocked here has passed every start-up check but created no
// marker yet, so a second operation starting now sails through the old
// start-only scan and reaches the copy phase concurrently. The fixed code
// refuses the second operation at its exclusive marker reservation, before
// the copy phase.
func copyBarrier(t *testing.T) (arrived chan struct{}, release chan struct{}) {
	t.Helper()
	arrived = make(chan struct{}, 2)
	release = make(chan struct{})
	prev := copyPath
	copyPath = func(ctx context.Context, from, to string, isDir bool, fn func(string)) error {
		arrived <- struct{}{}
		<-release
		if isDir {
			return copyDirFast(from, to)
		}
		data, err := os.ReadFile(from)
		if err != nil {
			return err
		}
		info, err := os.Stat(from)
		if err != nil {
			return err
		}
		return os.WriteFile(to, data, info.Mode().Perm())
	}
	t.Cleanup(func() { copyPath = prev })
	return arrived, release
}

// singleFileMovedEntry builds a moved single-file entry with a fast
// in-process copy, so the concurrency tests exercise the file swap path
// (where the old unguarded os.Remove(src) could delete a concurrently
// restored regular file).
func singleFileMovedEntry(t *testing.T) (src, dst string, entry *registry.Entry) {
	t.Helper()
	root := t.TempDir()
	t.Setenv("HOME", filepath.Join(root, "home"))
	src = filepath.Join(root, "src", "document.txt")
	dst = filepath.Join(root, "volume", "document.txt")
	if err := os.MkdirAll(filepath.Dir(src), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, src, "important payload\n")

	prev := copyPath
	copyPath = func(_ context.Context, from, to string, isDir bool, _ func(string)) error {
		if isDir {
			return copyDirFast(from, to)
		}
		data, err := os.ReadFile(from)
		if err != nil {
			return err
		}
		info, err := os.Stat(from)
		if err != nil {
			return err
		}
		return os.WriteFile(to, data, info.Mode().Perm())
	}
	t.Cleanup(func() { copyPath = prev })

	entry, err := Move(MoveOptions{Source: src, Destination: dst})
	if err != nil {
		t.Fatalf("setup move: %v", err)
	}
	return src, dst, entry
}

// TestRestoreConcurrentMutualExclusion is the P0 regression test for
// concurrent restores of the same entry: the old code staged both copies at
// the shared path <source>.restore-tmp with only a start-up marker scan, so
// two restores that both passed the scan before either created its staging
// path interleaved their destructive steps — one restore's os.Remove(src)
// could delete the other's freshly restored file, and the external copy was
// then deleted, destroying both copies. The exclusive marker reservation
// must make the second restore refuse before the copy phase.
func TestRestoreConcurrentMutualExclusion(t *testing.T) {
	src, dst, entry := singleFileMovedEntry(t)
	arrived, release := copyBarrier(t)

	errA := make(chan error, 1)
	go func() { errA <- Restore(RestoreOptions{Entry: entry}) }()
	<-arrived // first restore is inside the copy phase, staging not yet created

	errB := make(chan error, 1)
	go func() { errB <- Restore(RestoreOptions{Entry: entry}) }()
	select {
	case <-arrived:
		// The second restore reached the copy phase while the first was
		// in flight — the old check-then-act behavior.
		close(release)
		<-errA
		<-errB
		t.Fatal("second restore reached the copy phase while the first was in flight — mutual exclusion is broken")
	case err := <-errB:
		if err == nil {
			close(release)
			<-errA
			t.Fatal("second restore succeeded while the first was in flight")
		}
		if !strings.Contains(err.Error(), "operation marker") {
			t.Fatalf("error = %v, want it to name the operation marker", err)
		}
	}

	// The refused restore must not have disturbed the in-flight operation.
	if _, lerr := os.Lstat(src + RestoreTmpSuffix); lerr != nil {
		t.Fatalf("first operation's marker disturbed by the refused restore: %v", lerr)
	}
	if got := linkTarget(t, src); got != dst {
		t.Fatalf("source link changed by the refused restore: %q", got)
	}

	close(release)
	if err := <-errA; err != nil {
		t.Fatalf("first restore: %v", err)
	}

	// Exactly one copy survives, at the source; no residue.
	if fi := mustLstat(t, src); fi.Mode()&os.ModeSymlink != 0 {
		t.Fatal("source still a symlink after the completed restore")
	}
	assertFileContent(t, src, "important payload\n")
	requireNotExist(t, dst, "external copy")
	requireNotExist(t, src+RestoreTmpSuffix, "restore marker")
}

// TestUndoConcurrentMutualExclusion is the undo twin: a second undo of the
// same entry must refuse before the copy phase while the first is in
// flight (the old code had no reservation at all — only a plan-time marker
// scan — so a second undo could enter the copy phase concurrently and race
// on the shared staging path).
func TestUndoConcurrentMutualExclusion(t *testing.T) {
	src, dst, entry := singleFileMovedEntry(t)
	regPath := filepath.Join(filepath.Dir(src), "..", "home", "registry.json")
	regPath = filepath.Clean(regPath)
	swapCommit(t, regPath)
	seedRegistry(t, regPath, entry)
	arrived, release := copyBarrier(t)

	errA := make(chan error, 1)
	go func() { errA <- Undo(UndoOptions{Entry: entry}) }()
	<-arrived

	errB := make(chan error, 1)
	go func() { errB <- Undo(UndoOptions{Entry: entry}) }()
	select {
	case <-arrived:
		close(release)
		<-errA
		<-errB
		t.Fatal("second undo reached the copy phase while the first was in flight — mutual exclusion is broken")
	case err := <-errB:
		if err == nil {
			close(release)
			<-errA
			t.Fatal("second undo succeeded while the first was in flight")
		}
		if !strings.Contains(err.Error(), "another operation") {
			t.Fatalf("error = %v, want it to name the operation guard", err)
		}
	}

	if _, lerr := os.Lstat(src + UndoTmpSuffix); lerr != nil {
		t.Fatalf("first operation's marker disturbed by the refused undo: %v", lerr)
	}
	if got := linkTarget(t, src); got != dst {
		t.Fatalf("source link changed by the refused undo: %q", got)
	}

	close(release)
	if err := <-errA; err != nil {
		t.Fatalf("first undo: %v", err)
	}

	if fi := mustLstat(t, src); fi.Mode()&os.ModeSymlink != 0 {
		t.Fatal("source still a symlink after the completed undo")
	}
	assertFileContent(t, src, "important payload\n")
	requireNotExist(t, dst, "external copy")
	requireNotExist(t, src+UndoTmpSuffix, "undo marker")
}

// TestRestoreRefusesExternalEditDuringCopy is the P0 regression test for
// edits made through the managed symlink while the restore copy runs: the
// edit lands in the external tree, in a file the staging copy already
// verified, so the pre-copy manifest comparison cannot see it. The old code
// deleted the external tree anyway, destroying the edit. The re-verification
// immediately before the swap must refuse cleanly instead.
func TestRestoreRefusesExternalEditDuringCopy(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	fx := makeFidelityFixture(t, filepath.Join(home, "src", "item"))
	dst := filepath.Join(home, "Volumes", "TestDisk", "item")
	entry, err := Move(MoveOptions{Source: fx.root, Destination: dst})
	if err != nil {
		t.Fatalf("Move: %v", err)
	}

	const edit = "edit through the symlink during the copy\n"
	prev := copyPath
	copyPath = func(ctx context.Context, from, to string, isDir bool, fn func(string)) error {
		if err := prev(ctx, from, to, isDir, fn); err != nil {
			return err
		}
		// The copy is done and verified against the pre-copy manifest;
		// now the user edits through the symlink — the write lands in
		// the external tree.
		p := filepath.Join(dst, "doc.txt")
		data, rerr := os.ReadFile(p)
		if rerr != nil {
			return rerr
		}
		return os.WriteFile(p, append(data, edit...), 0o644)
	}
	t.Cleanup(func() { copyPath = prev })

	err = Restore(RestoreOptions{Entry: entry})
	if !errors.Is(err, ErrExternalChangedMidOperation) {
		t.Fatalf("error = %v, want ErrExternalChangedMidOperation", err)
	}

	// Clean refusal: symlink intact, external copy intact WITH the edit,
	// no staging residue.
	if got := linkTarget(t, fx.root); got != dst {
		t.Fatalf("source symlink rewritten by the refused restore: %q", got)
	}
	assertFileContent(t, filepath.Join(dst, "doc.txt"), fx.payload+edit)
	requireNotExist(t, fx.root+RestoreTmpSuffix, "restore marker")
}

// TestUndoRefusesExternalEditDuringCopy is the undo twin of the mid-copy
// edit guard: the refusal leaves the symlink, the external tree (with the
// edit), the registry, and the staging path byte-identical.
func TestUndoRefusesExternalEditDuringCopy(t *testing.T) {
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

	const edit = "edit through the symlink during the copy\n"
	prev := copyPath
	copyPath = func(ctx context.Context, from, to string, isDir bool, fn func(string)) error {
		if err := prev(ctx, from, to, isDir, fn); err != nil {
			return err
		}
		p := filepath.Join(dst, "doc.txt")
		data, rerr := os.ReadFile(p)
		if rerr != nil {
			return rerr
		}
		return os.WriteFile(p, append(data, edit...), 0o644)
	}
	t.Cleanup(func() { copyPath = prev })

	err = Undo(UndoOptions{Entry: entry})
	if !errors.Is(err, ErrExternalChangedMidOperation) {
		t.Fatalf("error = %v, want ErrExternalChangedMidOperation", err)
	}

	if got := linkTarget(t, fx.root); got != dst {
		t.Fatalf("source symlink rewritten by the refused undo: %q", got)
	}
	assertFileContent(t, filepath.Join(dst, "doc.txt"), fx.payload+edit)
	regAfter, err := os.ReadFile(regPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(regBefore) != string(regAfter) {
		t.Error("registry changed despite the mid-copy-edit refusal")
	}
	requireNotExist(t, fx.root+UndoTmpSuffix, "undo marker")
}

// TestUndoRefusesVolumeRootExternalPath mirrors Restore's mount-point
// refusal for Undo: an entry whose external path classifies as a volume
// root must never be undone — the undo would copy the whole volume home
// and then RemoveAll the volume itself.
func TestUndoRefusesVolumeRootExternalPath(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	root := t.TempDir()
	volMount := filepath.Join(root, "Volumes", "Ext")
	if err := os.MkdirAll(filepath.Join(volMount, "other-project"), 0o755); err != nil {
		t.Fatal(err)
	}
	keep := filepath.Join(volMount, "other-project", "keep.txt")
	writeFile(t, keep, testPayload)

	home := filepath.Join(root, "home")
	if err := os.MkdirAll(home, 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(home, "Ext")
	mustSymlink(t, volMount, link)

	orig := isMountPointPath
	isMountPointPath = func(path string) bool { return path == volMount }
	t.Cleanup(func() { isMountPointPath = orig })

	e := &registry.Entry{
		ID:           "01K5ZQ00000000000000000VOL",
		Source:       link,
		ExternalPath: volMount,
		MovedAt:      time.Now(),
	}
	err := Undo(UndoOptions{Entry: e})
	if err == nil {
		t.Fatal("undo must refuse a mount-point external path")
	}
	if !strings.Contains(err.Error(), volMount) {
		t.Fatalf("refusal %q does not name the path %q", err, volMount)
	}
	assertFileContent(t, keep, testPayload)
	if got := linkTarget(t, link); got != volMount {
		t.Fatalf("source symlink changed: %q", got)
	}
	requireNotExist(t, link+UndoTmpSuffix, "undo marker")
}

// TestRepairRefusesVolumeRootRelinkTarget pins the same guard for Repair:
// relinking a mount point would make the managed symlink point at an
// entire volume, setting up a later restore or undo to wipe it.
func TestRepairRefusesVolumeRootRelinkTarget(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	root := t.TempDir()
	volMount := filepath.Join(root, "Volumes", "Ext")
	if err := os.MkdirAll(volMount, 0o755); err != nil {
		t.Fatal(err)
	}
	keep := filepath.Join(volMount, "keep.txt")
	writeFile(t, keep, testPayload)

	home := filepath.Join(root, "home")
	if err := os.MkdirAll(home, 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(home, "Ext")
	vanished := filepath.Join(root, "vanished")
	mustSymlink(t, vanished, link)

	orig := isMountPointPath
	isMountPointPath = func(path string) bool { return path == volMount }
	t.Cleanup(func() { isMountPointPath = orig })

	e := &registry.Entry{Source: link, ExternalPath: volMount}
	err := Repair(e, "")
	if err == nil {
		t.Fatal("repair must refuse a volume-root relink target")
	}
	if !strings.Contains(err.Error(), "volume root") {
		t.Fatalf("refusal %q does not name the volume-root guard", err)
	}
	if got := linkTarget(t, link); got != vanished {
		t.Fatalf("source symlink changed by the refused repair: %q", got)
	}
	assertFileContent(t, keep, testPayload)
	requireNotExist(t, link+RepairTmpSuffix, "repair tmp")
}

// TestUndoRollsBackSwapOnPersistFailure is the P1 regression test for a
// registry persist failure after the commit body ran: the old code left the
// filesystem swapped (restored copy at the source, symlink gone) with the
// registry unchanged, stranding the user with no guided recovery. The
// rollback must restore the exact pre-undo filesystem state.
func TestUndoRollsBackSwapOnPersistFailure(t *testing.T) {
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
	extBefore, err := buildManifest(dst)
	if err != nil {
		t.Fatalf("manifest external: %v", err)
	}

	// Simulate saveAtomic failing after fn returned nil: the commit body
	// executes against a shadow copy of the registry (performing the real
	// filesystem swap), then the persist fails, leaving the real registry
	// file untouched — exactly the failure saveAtomic guarantees.
	orig := seamCommit
	seamCommit = func(fn func(*registry.Registry) error) (*registry.Registry, error) {
		shadow := regPath + ".shadow"
		data, rerr := os.ReadFile(regPath)
		if rerr != nil {
			return nil, rerr
		}
		if werr := os.WriteFile(shadow, data, 0o644); werr != nil {
			return nil, werr
		}
		defer os.Remove(shadow)
		if _, merr := registry.MutatePath(shadow, fn); merr != nil {
			return nil, merr
		}
		return nil, errors.New("simulated registry persist failure")
	}
	t.Cleanup(func() { seamCommit = orig })

	err = Undo(UndoOptions{Entry: entry})
	if err == nil {
		t.Fatal("undo succeeded despite the persist failure")
	}
	if !strings.Contains(err.Error(), "simulated registry persist failure") {
		t.Fatalf("error = %v, want the persist failure", err)
	}

	// The filesystem is back to its pre-undo state: the original symlink
	// (same target), the external copy byte-identical, no residue.
	if got := linkTarget(t, fx.root); got != dst {
		t.Fatalf("source is not the recorded symlink after rollback: %q", got)
	}
	if fi := mustLstat(t, fx.root); fi.Mode()&os.ModeSymlink == 0 {
		t.Fatal("source holds a real file after rollback — swap not rolled back")
	}
	extNow, err := buildManifest(dst)
	if err != nil {
		t.Fatalf("manifest external after rollback: %v", err)
	}
	if diffs := compareManifests(extBefore, extNow); len(diffs) > 0 {
		t.Fatalf("external copy modified by the failed undo: %v", diffs)
	}
	regAfter, err := os.ReadFile(regPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(regBefore) != string(regAfter) {
		t.Error("registry changed despite the failed persist")
	}
	requireNotExist(t, fx.root+UndoTmpSuffix, "undo marker")
}

// TestUndoPostCommitExternalChangeKeepsCopy pins the post-commit guard: a
// direct write to the external copy landing in the window between the
// commit and the external deletion (a window that includes the registry
// transaction, which can block on another process's lock) must keep the
// external copy and warn, never delete the newer data.
func TestUndoPostCommitExternalChangeKeepsCopy(t *testing.T) {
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

	const lateEdit = "late direct edit to the external copy\n"
	orig := seamCommit
	seamCommit = func(fn func(*registry.Registry) error) (*registry.Registry, error) {
		reg, merr := registry.MutatePath(regPath, fn)
		if merr != nil {
			return nil, merr
		}
		// The commit persisted; now a write lands in the external tree
		// before Undo deletes it.
		p := filepath.Join(dst, "doc.txt")
		data, rerr := os.ReadFile(p)
		if rerr != nil {
			return nil, rerr
		}
		if werr := os.WriteFile(p, append(data, lateEdit...), 0o644); werr != nil {
			return nil, werr
		}
		return reg, nil
	}
	t.Cleanup(func() { seamCommit = orig })

	var undoErr error
	stderr := captureStderr(t, func() {
		undoErr = Undo(UndoOptions{Entry: entry})
	})
	if undoErr != nil {
		t.Fatalf("undo: %v", undoErr)
	}

	// The late edit survives: the external copy was kept, not deleted.
	content, rerr := os.ReadFile(filepath.Join(dst, "doc.txt"))
	if rerr != nil {
		t.Fatalf("external copy deleted despite the late change: %v", rerr)
	}
	if !strings.Contains(string(content), lateEdit) {
		t.Fatal("late edit lost")
	}
	if !strings.Contains(stderr, "changed during the undo") {
		t.Fatalf("stderr %q does not warn about the retained external copy", stderr)
	}

	// The restored copy is at the source and no residue remains.
	if fi := mustLstat(t, fx.root); fi.Mode()&os.ModeSymlink != 0 {
		t.Fatal("source still a symlink after the committed undo")
	}
	assertFileContent(t, filepath.Join(fx.root, "doc.txt"), fx.payload)
	requireNotExist(t, fx.root+UndoTmpSuffix, "undo marker")
}

// TestRestorePostSwapExternalChangeKeepsCopy pins the post-swap guard (the
// Restore twin of TestUndoPostCommitExternalChangeKeepsCopy): a direct write
// to the external copy landing in the window between the pre-swap re-verify
// and the external deletion — a window that includes the swap, the directory
// sync, and the registry untrack, which can block on another process's lock —
// must keep the external copy and warn, never delete the newer data.
// Previously Restore's only post-swap guard was stillSame (inode identity,
// no content), so a content edit in that window was silently destroyed.
func TestRestorePostSwapExternalChangeKeepsCopy(t *testing.T) {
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

	const lateEdit = "late direct edit to the external copy\n"
	orig := seamCommit
	seamCommit = func(fn func(*registry.Registry) error) (*registry.Registry, error) {
		reg, merr := registry.MutatePath(regPath, fn)
		if merr != nil {
			return nil, merr
		}
		// The untrack persisted; now a write lands in the external tree
		// before Restore deletes it.
		p := filepath.Join(dst, "doc.txt")
		data, rerr := os.ReadFile(p)
		if rerr != nil {
			return nil, rerr
		}
		if werr := os.WriteFile(p, append(data, lateEdit...), 0o644); werr != nil {
			return nil, werr
		}
		return reg, nil
	}
	t.Cleanup(func() { seamCommit = orig })

	var restoreErr error
	stderr := captureStderr(t, func() {
		restoreErr = Restore(RestoreOptions{Entry: entry, Untrack: true})
	})
	if restoreErr != nil {
		t.Fatalf("restore: %v", restoreErr)
	}

	// The late edit survives: the external copy was kept, not deleted.
	content, rerr := os.ReadFile(filepath.Join(dst, "doc.txt"))
	if rerr != nil {
		t.Fatalf("external copy deleted despite the late change: %v", rerr)
	}
	if !strings.Contains(string(content), lateEdit) {
		t.Fatal("late edit lost")
	}
	if !strings.Contains(stderr, "changed during the restore") {
		t.Fatalf("stderr %q does not warn about the retained external copy", stderr)
	}

	// The restored copy is at the source and no residue remains.
	if fi := mustLstat(t, fx.root); fi.Mode()&os.ModeSymlink != 0 {
		t.Fatal("source still a symlink after the committed restore")
	}
	assertFileContent(t, filepath.Join(fx.root, "doc.txt"), fx.payload)
	requireNotExist(t, fx.root+RestoreTmpSuffix, "restore marker")
}

// TestRepairRefusesOperationMarkers pins that Repair refuses while any
// operation marker sits at the source — previously it guarded only the
// move-backup suffix, so a leftover .restore-tmp or .undo-tmp (an
// interrupted restore/undo holding a partial copy and possibly the parked
// previous symlink) did not stop a relink. The refusal must leave the
// link, the marker, and its contents byte-identical.
func TestRepairRefusesOperationMarkers(t *testing.T) {
	for _, suffix := range []string{RestoreTmpSuffix, UndoTmpSuffix} {
		t.Run(suffix, func(t *testing.T) {
			t.Setenv("HOME", t.TempDir())
			root := t.TempDir()
			ext := filepath.Join(root, "Volumes", "Ext", "item")
			writeFile(t, filepath.Join(ext, "doc.txt"), testPayload)

			link := filepath.Join(root, "home", "item")
			if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
				t.Fatal(err)
			}
			vanished := filepath.Join(root, "vanished")
			mustSymlink(t, vanished, link)

			// The interrupted operation's marker with a partial copy inside.
			marker := link + suffix
			writeFile(t, filepath.Join(marker, "half.txt"), "partial")

			e := &registry.Entry{Source: link, ExternalPath: ext}
			err := Repair(e, "")
			if err == nil {
				t.Fatal("repair must refuse while an operation marker sits at the source")
			}
			if !strings.Contains(err.Error(), "operation marker at") {
				t.Fatalf("refusal %q does not name the marker guard", err)
			}
			// Everything untouched: link target, marker contents, external copy.
			if got := linkTarget(t, link); got != vanished {
				t.Fatalf("source symlink changed by the refused repair: %q", got)
			}
			assertFileContent(t, filepath.Join(marker, "half.txt"), "partial")
			assertFileContent(t, filepath.Join(ext, "doc.txt"), testPayload)
			requireNotExist(t, link+RepairTmpSuffix, "repair tmp")
		})
	}
}

// TestMoveRefusesOperationMarkers pins that Move refuses when an operation
// marker sits at the source — previously Move reserved only its own
// .pre-symlink-backup and never scanned for a leftover .restore-tmp or
// .undo-tmp, so moving onto an interrupted restore/undo's source stranded
// that operation's staging and parked symlink (downstream guards failed
// closed, but the half-state confused every later recovery path). The
// refusal is plan-shaped, before any write, and leaves the source, the
// marker, and its contents byte-identical.
func TestMoveRefusesOperationMarkers(t *testing.T) {
	for _, suffix := range []string{RestoreTmpSuffix, UndoTmpSuffix, MoveBackupSuffix} {
		t.Run(suffix, func(t *testing.T) {
			t.Setenv("HOME", t.TempDir())
			root := t.TempDir()
			src := filepath.Join(root, "src")
			writeFile(t, filepath.Join(src, "doc.txt"), testPayload)
			dst := filepath.Join(root, "Volumes", "Ext", "item")

			// The interrupted operation's marker with a partial copy inside.
			marker := src + suffix
			writeFile(t, filepath.Join(marker, "half.txt"), "partial")

			_, err := Move(MoveOptions{Source: src, Destination: dst})
			if err == nil {
				t.Fatal("move must refuse while an operation marker sits at the source")
			}
			var pe *PlanError
			if !errors.As(err, &pe) {
				t.Fatalf("error = %v, want a plan-shaped PlanError refusal", err)
			}
			found := false
			for _, c := range pe.Plan.Checks {
				if c.Name == "no_operation_marker" && !c.OK {
					found = true
				}
			}
			if !found {
				t.Fatalf("plan checks do not name the marker guard: %+v", pe.Plan.Checks)
			}
			// Byte-identical refusal: source, marker contents, no destination,
			// and no move marker created (except the planted one itself).
			assertFileContent(t, filepath.Join(src, "doc.txt"), testPayload)
			assertFileContent(t, filepath.Join(marker, "half.txt"), "partial")
			requireNotExist(t, dst, "destination")
			if suffix != MoveBackupSuffix {
				requireNotExist(t, src+MoveBackupSuffix, "move marker")
			}
		})
	}
}
