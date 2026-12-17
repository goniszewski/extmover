package mover

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/oklog/ulid/v2"

	"extmover/internal/disks"
	"extmover/internal/registry"
)

var (
	ErrDiskOffline     = errors.New("external disk is offline")
	ErrExternalMissing = errors.New("external copy not found")
	ErrAlreadySymlink  = errors.New("source is already a symlink")
	ErrUnsafeSource    = errors.New("source path holds a real file or directory, refusing to replace it with a symlink")
)

// Temp-name conventions of the swap files Repair and Restore stage beside
// the source before renaming it into place. Exported so read-only residue
// detection (repair --plan) inspects exactly the paths an interrupted
// operation would have left, instead of restating the names.
const (
	RepairTmpSuffix  = ".repair-tmp"
	RestoreTmpSuffix = ".restore-tmp"
)

type MoveOptions struct {
	Source      string
	Destination string // full destination path (not parent dir)
	DiskUUID    string
	DiskName    string
	ProgressFn  func(line string)
	// OnPlan, when non-nil, receives the shared preflight plan right before
	// the first write of an admissible move. It is informational only: a
	// callback can never make the move proceed or refuse — admissibility
	// stays entirely with the plan itself.
	OnPlan func(plan Plan)
}

type RestoreOptions struct {
	Entry      *registry.Entry
	KeepCopy   bool
	ProgressFn func(line string)
}

func Move(opts MoveOptions) (*registry.Entry, error) {
	src, err := filepath.Abs(opts.Source)
	if err != nil {
		return nil, fmt.Errorf("resolve source: %w", err)
	}

	if opts.Destination != "" {
		opts.Destination, err = filepath.Abs(opts.Destination)
		if err != nil {
			return nil, fmt.Errorf("resolve destination: %w", err)
		}
	}

	// The shared preflight decides admissibility for every entry point
	// (CLI, TUI, Finder service): exactly these checks also back
	// `move --dry-run --json`, so a GUI and the engine cannot disagree
	// about what may move. Nothing has been written when it refuses.
	plan := PlanMove(PlanOptions{
		Source:      src,
		Destination: opts.Destination,
		Volume:      disks.Volume{UUID: opts.DiskUUID, Name: opts.DiskName},
	})
	if !plan.Admissible {
		return nil, &PlanError{Plan: plan}
	}
	if opts.OnPlan != nil {
		opts.OnPlan(plan)
	}

	// The preflight is a preview, and another process can lapse its
	// predicates before the move's first write: deleting the source,
	// swapping it for a symlink, or creating the destination. Copying would
	// then overwrite or merge into the foreign state — and a later fidelity
	// refusal would RemoveAll that destination, destroying third-party
	// data. Re-test exactly the lapse-able predicates here; anything lapsed
	// refuses with the plan-shaped error before any filesystem effect.
	if lapsed := lapseRecheck(src, opts.Destination); len(lapsed) > 0 {
		refused := plan
		refused.Checks = lapsed
		refused.Admissible = false
		return nil, &PlanError{Plan: refused}
	}

	fi, err := os.Lstat(src)
	if err != nil {
		return nil, fmt.Errorf("stat source: %w", err)
	}

	dst := opts.Destination

	if err := sameDestinationVolume(dst, opts.DiskUUID); err != nil {
		return nil, err
	}

	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return nil, fmt.Errorf("create destination parent: %w", err)
	}

	marker := src + MoveBackupSuffix
	if err := os.Mkdir(marker, 0o700); err != nil {
		return nil, fmt.Errorf("reserve recovery path %q (an existing path is never replaced): %w", marker, err)
	}
	markerInfo, err := os.Lstat(marker)
	if err != nil {
		return nil, err
	}
	defer removeEmptyMoveMarker(marker, markerInfo)

	backup := filepath.Join(marker, "original")
	stage, err := os.MkdirTemp(filepath.Dir(dst), ".extmover-copy-")
	if err != nil {
		return nil, fmt.Errorf("create private destination staging: %w", err)
	}
	stageInfo, err := os.Lstat(stage)
	if err != nil {
		return nil, err
	}
	defer func() {
		if stillSame(stage, stageInfo) == nil {
			_ = os.RemoveAll(stage)
		}
	}()
	staged := filepath.Join(stage, "copy")

	srcManifest, err := buildManifest(src)
	if err != nil {
		return nil, fmt.Errorf("manifest source: %w", err)
	}
	if err := copyPath(src, staged, fi.IsDir(), opts.ProgressFn); err != nil {
		return nil, fmt.Errorf("copy: %w", err)
	}
	if err := syncMoveTree(staged); err != nil {
		return nil, fmt.Errorf("sync external copy: %w", err)
	}
	dstManifest, err := buildManifest(staged)
	if err != nil {
		return nil, fmt.Errorf("manifest copy: %w", err)
	}
	if diffs := compareManifests(srcManifest, dstManifest); len(diffs) > 0 {
		return nil, newFidelityError("move", dst, diffs)
	}
	stagedInfo, err := os.Lstat(staged)
	if err != nil {
		return nil, err
	}
	entry := &registry.Entry{
		ID: ulid.Make().String(), Source: src, ExternalPath: dst,
		DiskUUID: opts.DiskUUID, DiskName: opts.DiskName, SizeBytes: plan.LogicalBytes,
	}
	if err := persistManifest(entry.ID, src, dst, dstManifest); err != nil {
		return nil, fmt.Errorf("persist integrity manifest before moving: %w", err)
	}
	intent := PendingMove{Version: pendingMoveVersion, ID: entry.ID, Source: src,
		Original: backup, ExternalPath: dst, StagedPath: staged, DiskUUID: entry.DiskUUID}
	if err := persistPendingMove(intent); err != nil {
		return nil, fmt.Errorf("source unchanged; save pending-move record: %w", err)
	}
	if err := checkMoveNodes(src, dst, fi, marker, markerInfo, stage, stageInfo, entry.DiskUUID); err != nil {
		return nil, fmt.Errorf("source unchanged; inspect pending move %s: %w", entry.ID, err)
	}
	if err := moveExclusive(staged, dst); err != nil {
		// Exclusive publish did not happen. Nothing needs recovery.
		if clearErr := retirePendingMove(entry.ID); clearErr != nil {
			return nil, fmt.Errorf("destination not installed: %w; pending record not retired: %v", err, clearErr)
		}
		return nil, fmt.Errorf("destination not installed (existing data never overwritten): %w", err)
	}
	if err := syncManifestDir(filepath.Dir(dst)); err != nil {
		return nil, fmt.Errorf("source unchanged, verified copy left at %q: syncing destination name: %w", dst, err)
	}
	if err := stillSame(src, fi); err != nil {
		return nil, fmt.Errorf("verified copy left at %q: %w", dst, err)
	}
	if err := moveExclusive(src, backup); err != nil {
		return nil, fmt.Errorf("verified destination retained at %q; stage original: %w", dst, err)
	}
	if err := installMoveLink(dst, src); err != nil {
		if undoErr := moveExclusive(backup, src); undoErr != nil {
			return nil, fmt.Errorf("create link: %w; rollback refused: %v; original at %q, verified copy at %q", err, undoErr, backup, dst)
		}
		return nil, fmt.Errorf("create link: %w; original restored, verified copy retained at %q", err, dst)
	}

	// Do not attempt to roll back a possibly visible registry update on a
	// failed sync. Preserve both copies and report their exact locations.
	retained := func(err error) error {
		return fmt.Errorf("%w; original retained at %q, verified copy at %q", err, backup, dst)
	}
	for _, dir := range []string{marker, filepath.Dir(src)} {
		if err := syncManifestDir(dir); err != nil {
			return nil, retained(fmt.Errorf("sync local move: %w", err))
		}
	}
	_, err = moveRegister(func(r *registry.Registry) error {
		if !r.AddIfNew(entry) {
			return fmt.Errorf("source %q already registered; no existing entry was replaced", src)
		}
		return nil
	}, func() {
		if err := reclaimMovedOriginal(entry, backup, fi, stagedInfo, markerInfo, dstManifest); err != nil {
			entry.ReclaimWarning = fmt.Sprintf("cleanup incomplete: %v; inspect recovery path %q and external copy %q", err, backup, dst)
			return
		}
		if err := syncManifestDir(marker); err != nil {
			entry.ReclaimWarning = fmt.Sprintf("original removed, but cleanup could not be synced; inspect pending move %s: %v", entry.ID, err)
			return
		}
		if err := retirePendingMove(entry.ID); err != nil {
			entry.ReclaimWarning = fmt.Sprintf("original reclaimed, but recovery record retirement failed for %s: %v", entry.ID, err)
		}
	})
	if err != nil {
		return nil, retained(fmt.Errorf("register verified move: %w", err))
	}
	return entry, nil
}

// lapseRecheck re-tests, immediately before the first write, the plan
// predicates another process can lapse between the shared preflight and
// the move: the source still exists, is still not a symlink, and nothing
// has appeared at the destination. Each lapse is reported as the failed
// check of the same name the preflight uses, so the refusal renders — and
// unwraps to ErrAlreadySymlink — exactly like a preflight refusal.
func lapseRecheck(src, dst string) []PlanCheck {
	var checks []PlanCheck
	fi, err := os.Lstat(src)
	switch {
	case err != nil:
		checks = append(checks, PlanCheck{Name: "source_exists", OK: false,
			Detail: "source disappeared after preflight: " + src + " (" + err.Error() + ")"})
	case fi.Mode()&os.ModeSymlink != 0:
		checks = append(checks, PlanCheck{Name: "source_not_symlink", OK: false,
			Detail: "source became a symlink after preflight: " + src})
	}
	if _, err := os.Lstat(dst); err == nil {
		checks = append(checks, PlanCheck{Name: "destination_free", OK: false,
			Detail: "destination appeared after preflight: " + dst})
	}
	return checks
}

// isMountPointPath is a package-level seam so tests can inject the
// mount-point classification.
var isMountPointPath = isMountPoint

// isMountPoint reports whether path is the root of a mounted volume: either
// its device differs from its parent directory's device, or the cleaned
// path is syntactically a /Volumes/<name> root — the syntactic branch also
// catches a vanished or unmounted mount point that Stat can no longer
// classify.
func isMountPoint(path string) bool {
	cleaned := filepath.Clean(path)
	if fi, err := os.Stat(cleaned); err == nil {
		if parent, err := os.Stat(filepath.Dir(cleaned)); err == nil {
			dev, devOK := devOf(fi)
			parentDev, parentDevOK := devOf(parent)
			if devOK && parentDevOK && dev != parentDev {
				return true
			}
		}
	}
	rest, ok := strings.CutPrefix(cleaned, "/Volumes/")
	return ok && rest != "" && !strings.Contains(rest, "/")
}

// devOf extracts a FileInfo's device id; ok is false when the platform's
// syscall stat type is unavailable, so only the syntactic check applies.
func devOf(fi os.FileInfo) (uint64, bool) {
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, false
	}
	return uint64(st.Dev), true
}

// Test seams for volume changes and a stopped restore. No production caller
// can override these through configuration or CLI flags.
var restoreVolumeCheck = sameDestinationVolume
var restorePublish = moveExclusive

func Restore(opts RestoreOptions) error {
	e := opts.Entry
	if isMountPointPath(e.ExternalPath) {
		return fmt.Errorf("refusing to restore: external path %s is a volume root, not a tracked external copy", e.ExternalPath)
	}

	src, ext := e.Source, e.ExternalPath
	marker := src + RestoreTmpSuffix
	// A fixed, exclusively created directory is both a per-source
	// reservation and a discoverable location after interruption. Never
	// copy into, or remove, staging left by another operation.
	checkOtherOperations := func() error {
		for _, path := range []string{src + MoveBackupSuffix, src + undoTempSuffix} {
			if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
				return fmt.Errorf("pending move recovery or reverse operation at %q; run repair --plan before restoring", path)
			}
		}
		moves, _ := InspectPendingMoves(nil)
		for _, p := range moves {
			if p.Source == src {
				return fmt.Errorf("pending move %s; run repair --plan before restoring", p.ID)
			}
		}
		return nil
	}
	if err := checkOtherOperations(); err != nil {
		return err
	}
	if err := restoreVolumeCheck(ext, e.DiskUUID); err != nil {
		return fmt.Errorf("restore: %w", err)
	}

	fi, err := os.Lstat(src)
	if err != nil {
		return fmt.Errorf("stat source symlink: %w", err)
	}
	target, err := os.Readlink(src)
	lexicalTarget := target
	if !filepath.IsAbs(lexicalTarget) {
		lexicalTarget = filepath.Join(filepath.Dir(src), lexicalTarget)
	}
	if err != nil || filepath.Clean(lexicalTarget) != filepath.Clean(ext) {
		return fmt.Errorf("restore refused: %q is not the recorded symlink to %q", src, ext)
	}

	extFi, err := os.Lstat(ext)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return ErrDiskOffline
		}
		return fmt.Errorf("inspect external copy: %w", err)
	}
	if !extFi.IsDir() && !extFi.Mode().IsRegular() {
		return fmt.Errorf("restore refused: external path %q is not a real file or directory", ext)
	}
	checkExternal := func() error {
		if err := restoreVolumeCheck(ext, e.DiskUUID); err != nil {
			return err
		}
		return stillSame(ext, extFi)
	}

	if err := os.Mkdir(marker, 0o700); err != nil {
		return fmt.Errorf("reserve restore staging %q (existing data never replaced): %w", marker, err)
	}
	markerInfo, err := os.Lstat(marker)
	if err != nil {
		return fmt.Errorf("inspect restore staging: %w", err)
	}
	tmp, oldLink := filepath.Join(marker, "copy"), filepath.Join(marker, "link")
	cleanup := true
	defer func() {
		if cleanup && stillSame(marker, markerInfo) == nil {
			_ = os.RemoveAll(marker)
		}
	}()

	extManifest, err := buildManifest(ext)
	if err != nil {
		return fmt.Errorf("manifest external: %w", err)
	}
	if err := storedManifestGate("restore", e, extManifest); err != nil {
		return err
	}
	if err := copyPath(ext, tmp, extFi.IsDir(), opts.ProgressFn); err != nil {
		return fmt.Errorf("copy back: %w", err)
	}
	tmpManifest, err := buildManifest(tmp)
	if err != nil {
		return fmt.Errorf("manifest restore copy: %w", err)
	}
	if diffs := compareManifests(extManifest, tmpManifest); len(diffs) > 0 {
		return newFidelityError("restore", tmp, diffs)
	}
	if err := syncMoveTree(tmp); err != nil {
		return fmt.Errorf("sync restore copy: %w", err)
	}
	stagedInfo, err := os.Lstat(tmp)
	if err != nil {
		return fmt.Errorf("inspect staged restore: %w", err)
	}

	if err := checkOtherOperations(); err != nil {
		return err
	}
	for _, check := range []func() error{
		checkExternal,
		func() error { return stillSame(src, fi) },
		func() error { return stillSame(marker, markerInfo) },
	} {
		if err := check(); err != nil {
			return fmt.Errorf("restore refused before publication: %w", err)
		}
	}
	current, err := buildManifest(ext)
	if err != nil {
		return fmt.Errorf("recheck external before restoring: %w", err)
	}
	if diffs := compareManifests(extManifest, current); len(diffs) > 0 {
		return newFidelityError("restore", ext, diffs)
	}
	if err := checkExternal(); err != nil {
		return fmt.Errorf("restore refused before publication: %w", err)
	}
	if err := stillSame(src, fi); err != nil {
		return fmt.Errorf("restore refused before publication: %w", err)
	}
	if err := stillSame(tmp, stagedInfo); err != nil {
		return fmt.Errorf("restore refused before publication: %w", err)
	}

	if err := moveExclusive(src, oldLink); err != nil {
		return fmt.Errorf("stage old symlink: %w", err)
	}
	cleanup = false // A failed rollback must not discard the staged link.
	if err := restorePublish(tmp, src); err != nil {
		if rollbackErr := moveExclusive(oldLink, src); rollbackErr != nil {
			return fmt.Errorf("publish restored copy: %w; rollback refused: %v; inspect staging %q and external %q", err, rollbackErr, marker, ext)
		}
		cleanup = true
		return fmt.Errorf("publish restored copy: %w; original link preserved", err)
	}
	retained := func(err error) error {
		return fmt.Errorf("restored copy at %q, external data not removed; inspect %q: %w", src, marker, err)
	}
	if err := syncManifestDir(filepath.Dir(src)); err != nil {
		return retained(err)
	}
	if err := syncManifestDir(marker); err != nil {
		return retained(err)
	}
	if !opts.KeepCopy {
		if err := stillSame(src, stagedInfo); err != nil {
			return retained(err)
		}
		installed, err := buildManifest(src)
		if err != nil {
			return retained(err)
		}
		if diffs := compareManifests(extManifest, installed); len(diffs) > 0 {
			return retained(newFidelityError("restore cleanup", src, diffs))
		}
		if err := checkExternal(); err != nil {
			return retained(err)
		}
		current, err := buildManifest(ext)
		if err != nil {
			return retained(err)
		}
		if diffs := compareManifests(extManifest, current); len(diffs) > 0 {
			return retained(newFidelityError("restore cleanup", ext, diffs))
		}
		if err := checkExternal(); err != nil {
			return retained(err)
		}
		if err := stillSame(src, stagedInfo); err != nil {
			return retained(err)
		}
		if err := os.RemoveAll(ext); err != nil {
			return fmt.Errorf("restored copy at %q; external cleanup incomplete at %q, inspect %q: %w", src, ext, marker, err)
		}
	}
	cleanup = true
	return nil
}

// Repair relinks a tracked entry whose source symlink is broken or missing.
//
// The source path is classified with Lstat before any mutation: a real file
// or directory there is refused with ErrUnsafeSource and left byte-for-byte
// intact. The replacement target is the recorded external path, or — after a
// remount — the same relative path under the disk's current mount point,
// verified to exist before anything is written. A missing source is linked
// directly; an existing symlink is replaced by creating the new link beside
// it and renaming it over the old one, so a failure leaves the prior link in
// place. The entry's ExternalPath is updated only after the replacement
// symlink is in place — or, when the link already sits on the live target
// (the crash window of an interrupted repair), immediately: the completion
// is then registry-only and writes nothing to the filesystem.
func Repair(e *registry.Entry, currentMountPoint string) error {
	if _, err := os.Lstat(e.Source + MoveBackupSuffix); !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("pending move recovery at %q; run repair --plan before changing the link", e.Source+MoveBackupSuffix)
	}
	if _, err := os.Lstat(e.Source + RestoreTmpSuffix); !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("pending restore recovery at %q; run repair --plan before changing the link", e.Source+RestoreTmpSuffix)
	}
	hadSymlink := false
	fi, err := os.Lstat(e.Source)
	switch {
	case err == nil && fi.Mode()&os.ModeSymlink != 0:
		hadSymlink = true
	case err == nil:
		return fmt.Errorf("%w: %s", ErrUnsafeSource, e.Source)
	case errors.Is(err, fs.ErrNotExist):
		// source missing — recreated below
	default:
		return fmt.Errorf("stat source: %w", err)
	}

	desired := e.ExternalPath
	if _, err := os.Stat(desired); err != nil {
		if currentMountPoint == "" {
			return ErrDiskOffline
		}
		// Disk is mounted but the recorded path is gone — recompute the
		// external path under the new mount point and verify it exists.
		oldMount := volumeRoot(e.ExternalPath)
		if oldMount == "" {
			return ErrExternalMissing
		}
		rel := strings.TrimPrefix(e.ExternalPath, oldMount)
		newExternal := filepath.Join(currentMountPoint, rel)
		if _, err := os.Stat(newExternal); err != nil {
			return ErrExternalMissing
		}
		desired = newExternal
	}

	if hadSymlink {
		if target, err := os.Readlink(e.Source); err == nil &&
			filepath.Clean(target) == filepath.Clean(desired) {
			// Already linked to the live target — the filesystem needs no
			// change, but a previous repair may have crashed between the
			// link swap and the registry persist, leaving the entry
			// recorded under the old mount point. Complete the repair
			// registry-side only; the caller persists e.
			if desired != e.ExternalPath {
				e.ExternalPath = desired
			}
			return nil
		}
		// Build the replacement beside the old link and swap it in, so a
		// failure leaves the prior link in place.
		tmp := e.Source + RepairTmpSuffix
		_ = os.Remove(tmp)
		if err := os.Symlink(desired, tmp); err != nil {
			return fmt.Errorf("create repaired symlink: %w", err)
		}
		if err := os.Rename(tmp, e.Source); err != nil {
			os.Remove(tmp)
			return fmt.Errorf("replace symlink: %w", err)
		}
	} else if err := os.Symlink(desired, e.Source); err != nil {
		return fmt.Errorf("create repaired symlink: %w", err)
	}

	if desired != e.ExternalPath {
		e.ExternalPath = desired
	}
	return nil
}

// copyPath is a package-level variable so tests can substitute copy
// implementations that simulate corrupted or incomplete copies.
var copyPath = func(src, dst string, isDir bool, progressFn func(string)) error {
	if isDir {
		return rsyncDir(src, dst, progressFn)
	}
	return dittoFile(src, dst)
}

// --extended-attributes (Apple rsync 2.6.9 -E, openrsync) preserves extended
// attributes so copies pass the manifest's xattr comparison; -a already
// covers modes, timestamps, and symlinks, -H hard links.
func rsyncDir(src, dst string, progressFn func(string)) error {
	srcArg := strings.TrimRight(src, "/") + "/"
	cmd := exec.Command("rsync", "-aH", "--extended-attributes", "--progress", srcArg, dst+"/")
	if progressFn != nil {
		pr, pw := io.Pipe()
		cmd.Stdout = pw
		cmd.Stderr = pw
		if err := cmd.Start(); err != nil {
			pw.Close()
			return err
		}
		// Close pw when the process exits so the scanner sees EOF.
		errCh := make(chan error, 1)
		go func() {
			err := cmd.Wait()
			pw.Close()
			errCh <- err
		}()
		scanner := bufio.NewScanner(pr)
		for scanner.Scan() {
			progressFn(scanner.Text())
		}
		return <-errCh
	}
	return cmd.Run()
}

func dittoFile(src, dst string) error {
	return exec.Command("ditto", src, dst).Run()
}

// volumeRoot returns the /Volumes/<name> prefix of a path, or "".
func volumeRoot(path string) string {
	if !strings.HasPrefix(path, "/Volumes/") {
		return ""
	}
	parts := strings.SplitN(path[len("/Volumes/"):], "/", 2)
	return "/Volumes/" + parts[0]
}
