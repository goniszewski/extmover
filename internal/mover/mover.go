package mover

import (
	"bufio"
	"context"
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
	// ErrLinkRetargeted marks a source symlink that no longer points at
	// the recorded external copy. Restore (like Undo) refuses in this
	// state: proceeding would destroy the foreign link and delete the
	// recorded external copy the managed link no longer references.
	ErrLinkRetargeted = errors.New("source symlink no longer points at the recorded external copy")
)

// Operation-marker conventions. Move reserves <source>.pre-symlink-backup
// as its recovery directory; Restore and Undo reserve <source>.restore-tmp
// and <source>.undo-tmp as exclusive operation markers (created with
// os.Mkdir, so a pre-existing marker refuses the operation) that hold their
// unique staging directory and, during the swap, the parked previous
// symlink. Exported so read-only residue detection (repair --plan)
// inspects exactly the paths an interrupted operation would have left,
// instead of restating the names.
const (
	RepairTmpSuffix  = ".repair-tmp"
	RestoreTmpSuffix = ".restore-tmp"
)

type MoveOptions struct {
	Context     context.Context
	Source      string
	Destination string // full destination path (not parent dir)
	DiskUUID    string
	DiskName    string
	ProgressFn  func(line string)
	// ProgressCallback, when non-nil, receives structured progress events
	// at each phase boundary and during the copy. It supplements ProgressFn
	// (raw rsync lines) with machine-readable phase/byte/file counts.
	ProgressCallback func(ProgressEvent)
	// OnPlan, when non-nil, receives the shared preflight plan right before
	// the first write of an admissible move. It is informational only: a
	// callback can never make the move proceed or refuse — admissibility
	// stays entirely with the plan itself.
	OnPlan func(plan Plan)
}

type RestoreOptions struct {
	Context         context.Context
	Entry           *registry.Entry
	KeepCopy        bool
	ProgressFn      func(line string)
	ProgressCallback func(ProgressEvent)
	// Untrack removes the entry inside a registry transaction after the
	// swap succeeds and before the external copy is deleted. On failure
	// the swap is rolled back (the parked symlink goes back, the staged
	// copy returns to staging) and the external copy is left intact, so
	// the refusal leaves the filesystem and registry exactly as they
	// were. All shipped callers (CLI and TUI) pass true; the completion
	// then means the entry is already gone and callers only reload
	// their view.
	Untrack bool
	// WarningFn, when non-nil, receives every non-fatal warning (which
	// also goes to stderr): a retained external copy, a skipped cleanup,
	// a divergence detected with KeepCopy. These used to bypass
	// ProgressFn entirely and go straight to os.Stderr — invisible under
	// the TUI alt screen, discarded by the macOS app, and absent from
	// JSON envelopes (fresh-review finding). The CLI captures them into
	// the envelope's warnings array; the TUI renders them as progress
	// lines.
	WarningFn func(string)
	// Outcome, when non-nil, is filled in before Restore returns nil with
	// how the operation actually ended, so callers report the outcome
	// instead of echoing the request (fresh-review finding: the restore
	// envelope's kept_copy echoed the --keep flag while drift or a failed
	// removal had silently retained the copy).
	Outcome *OperationOutcome
}

// OperationOutcome reports how a restore or undo actually ended beyond
// success or failure.
type OperationOutcome struct {
	// ExternalRetained is true when the external copy still exists at the
	// recorded path after the operation — requested (KeepCopy) or kept
	// because re-verification or removal failed.
	ExternalRetained bool
}

// warnBoth emits a non-fatal warning on both channels: stderr (the human
// channel, where these warnings have always gone) and the options'
// WarningFn when set (the structured channel), so a retained copy or a
// skipped cleanup is never invisible to machine consumers.
func warnBoth(fn func(string), format string, args ...any) {
	msg := fmt.Sprintf(format, args...)
	fmt.Fprintf(os.Stderr, "warning: %s\n", msg)
	if fn != nil {
		fn(msg)
	}
}

// ctxOrBackground returns opts.Context, or context.Background() when nil,
// so existing call sites that leave Context unset keep working.
func ctxOrBackground(ctx context.Context) context.Context {
	if ctx == nil {
		return context.Background()
	}
	return ctx
}

func Move(opts MoveOptions) (*registry.Entry, error) {
	ctx := ctxOrBackground(opts.Context)
	progress := &progressEmitter{structured: opts.ProgressCallback, raw: opts.ProgressFn}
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

	if err := sameDestinationVolumePath(dst, opts.DiskUUID); err != nil {
		return nil, err
	}

	// Remember which destination parent directories do not exist yet, so a
	// refused move can remove the ones it created — refusals must leave
	// the filesystem byte-identical. The deferred removal runs after the
	// staging/marker cleanups (registered later, so they run first) and
	// only ever removes EMPTY directories, so it is a no-op once the
	// verified copy has been published at dst.
	var createdParents []string
	for d := filepath.Dir(dst); ; d = filepath.Dir(d) {
		if _, err := os.Lstat(d); err == nil {
			break // first existing ancestor: everything above it exists too
		} else if !errors.Is(err, os.ErrNotExist) && !errors.Is(err, syscall.ENAMETOOLONG) {
			// Any other error (EACCES etc.) is ambiguous — stop rather
			// than risk collecting a pre-existing directory we did not
			// create. ENAMETOOLONG proves the path cannot exist, so it
			// is safe to keep walking up.
			break
		}
		createdParents = append(createdParents, d)
		if parent := filepath.Dir(d); parent == d {
			break
		}
	}
	// Registered before MkdirAll so a PARTIAL MkdirAll failure (ENOSPC,
	// ENAMETOOLONG partway down) also cleans up the directories it managed
	// to create — the removal is empty-only, so it is a no-op for
	// directories that pre-existed or already hold the published copy.
	defer func() {
		for _, d := range createdParents {
			_ = os.Remove(d) // deepest first; fails harmlessly on non-empty dirs
		}
	}()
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

	// Symmetric with Restore/Undo (reserve exclusively, then scan): a
	// foreign operation marker that appeared between the preflight recheck
	// and this reservation means another operation started on this source
	// in that window — refuse rather than race it. The deferred cleanup
	// above removes our own empty marker on the way out.
	for _, suffix := range []string{RestoreTmpSuffix, UndoTmpSuffix} {
		foreign := src + suffix
		if _, err := os.Lstat(foreign); err == nil {
			return nil, fmt.Errorf("operation marker at %q appeared while reserving the move (restore or undo in flight or interrupted); inspect and remove it manually before moving — repair --plan only sees registered entries", foreign)
		} else if !errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("inspect operation markers at %q: %w", foreign, err)
		}
	}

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

	// Cancellation is honoured up to the point the verified copy is
	// published at its destination. Before that point the deferred
	// cleanups above remove the staging directory and the empty marker,
	// leaving the source untouched. After moveExclusive(staged, dst)
	// the pending-move record owns recovery; ctx is not consulted between
	// the atomic renames so a cancel cannot strand a half-published state.
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("move cancelled before copy: %w", err)
	}

	progress.emitPhase(PhaseManifest, "building source manifest")
	srcManifest, err := buildManifest(src)
	if err != nil {
		return nil, fmt.Errorf("manifest source: %w", err)
	}
	totalBytes, totalFiles := manifestTotals(srcManifest)

	progress.emit(ProgressEvent{
		Phase:      PhaseCopy,
		BytesTotal: totalBytes,
		FilesTotal: totalFiles,
		Message:    "copying to external volume",
	})
	if err := copyPath(ctx, src, staged, fi.IsDir(), opts.ProgressFn); err != nil {
		return nil, fmt.Errorf("copy: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("move cancelled after copy: %w", err)
	}
	progress.emit(ProgressEvent{
		Phase:      PhaseVerify,
		BytesDone:  totalBytes,
		BytesTotal: totalBytes,
		FilesDone:  totalFiles,
		FilesTotal: totalFiles,
		Message:    "verifying copy fidelity",
	})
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
		// The record was never written, so the persisted manifest would
		// be orphaned (keyed by an entry ID that was never registered).
		if rmErr := removeStoredManifest(entry.ID); rmErr != nil {
			return nil, fmt.Errorf("source unchanged; save pending-move record: %w (and removing the orphaned manifest failed: %v)", err, rmErr)
		}
		return nil, fmt.Errorf("source unchanged; save pending-move record: %w", err)
	}
	// Re-validate the destination volume first: if it is gone, the
	// staging copy may still be on the disk when it remounts, so the
	// pending record and the persisted manifest are kept as recovery
	// handles and the error says where everything is.
	if err := sameDestinationVolumePath(dst, entry.DiskUUID); err != nil {
		return nil, fmt.Errorf("destination volume unavailable before publish: %w — pending record %s and manifest kept for recovery (staging at %q); inspect with repair --plan when the volume returns", err, entry.ID, stage)
	}
	// Then the mutable nodes. A substituted node refuses cleanly: the
	// deferred cleanups remove our staging and marker (stillSame-guarded),
	// so the pending record and the persisted manifest are retired too —
	// no residue, nothing left to recover.
	if err := checkMoveNodes(src, marker, stage, fi, markerInfo, stageInfo); err != nil {
		if clearErr := retirePendingMove(entry.ID); clearErr != nil {
			return nil, fmt.Errorf("move refused before publish: %w (and retiring the pending record failed: %v; record left for recovery)", err, clearErr)
		}
		if rmErr := removeStoredManifest(entry.ID); rmErr != nil {
			return nil, fmt.Errorf("move refused before publish: %w (and removing the orphaned manifest failed: %v)", err, rmErr)
		}
		return nil, fmt.Errorf("move refused before publish (source, marker, or staging changed during the copy): %w", err)
	}
	// Last clean refusal point: once the first publish rename runs, the
	// operation runs to completion (ctx is deliberately not consulted
	// between the atomic renames, so a cancel cannot strand a
	// half-published state). A cancel here retires the pending record and
	// discards the staging copy — the source is untouched and nothing
	// needs recovery.
	if err := ctx.Err(); err != nil {
		if clearErr := retirePendingMove(entry.ID); clearErr != nil {
			return nil, fmt.Errorf("move cancelled before publish: %w (and retiring the pending record failed: %v; record left for recovery)", err, clearErr)
		}
		if rmErr := removeStoredManifest(entry.ID); rmErr != nil {
			return nil, fmt.Errorf("move cancelled before publish: %w (and removing the orphaned manifest failed: %v)", err, rmErr)
		}
		return nil, fmt.Errorf("move cancelled before publish: %w", err)
	}
	// Last size refusal point: if registering this move would grow the
	// registry past the read limit, refuse now — while the source is
	// untouched and the pending record and manifest retire cleanly —
	// instead of failing at register time after the publish renames.
	if err := checkRegisterSize(entry); err != nil {
		if clearErr := retirePendingMove(entry.ID); clearErr != nil {
			return nil, fmt.Errorf("move refused before publish: %w (and retiring the pending record failed: %v; record left for recovery)", err, clearErr)
		}
		if rmErr := removeStoredManifest(entry.ID); rmErr != nil {
			return nil, fmt.Errorf("move refused before publish: %w (and removing the orphaned manifest failed: %v)", err, rmErr)
		}
		return nil, fmt.Errorf("move refused before publish (the registry cannot grow any further): %w", err)
	}
	progress.emitPhase(PhasePublish, "publishing verified copy")
	if err := moveExclusive(staged, dst); err != nil {
		// Exclusive publish did not happen. Nothing needs recovery.
		if clearErr := retirePendingMove(entry.ID); clearErr != nil {
			return nil, fmt.Errorf("destination not installed: %w; pending record not retired: %v", err, clearErr)
		}
		if rmErr := removeStoredManifest(entry.ID); rmErr != nil {
			return nil, fmt.Errorf("destination not installed: %w (and removing the orphaned manifest failed: %v)", err, rmErr)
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
			// Rollback failed: the original is still parked in the
			// marker and the verified copy sits at dst — keep the
			// pending record and manifest as recovery handles.
			return nil, fmt.Errorf("create link: %w; rollback refused: %v; original at %q, verified copy at %q", err, undoErr, backup, dst)
		}
		// Rollback succeeded: the original is back at the source and the
		// marker is empty, so the pending record would point at destroyed
		// artifacts and wedge repair for this source forever. Retire it
		// and remove the orphaned manifest; the retained verified copy
		// is reported in the error either way.
		if clearErr := retirePendingMove(entry.ID); clearErr != nil {
			return nil, fmt.Errorf("create link: %w; original restored, verified copy retained at %q (and retiring the pending record failed: %v)", err, dst, clearErr)
		}
		if rmErr := removeStoredManifest(entry.ID); rmErr != nil {
			return nil, fmt.Errorf("create link: %w; original restored, verified copy retained at %q (and removing the orphaned manifest failed: %v)", err, dst, rmErr)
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
	progress.emitPhase(PhaseRegister, "registering move")
	_, err = moveRegister(func(r *registry.Registry) error {
		if !r.AddIfNew(entry) {
			return fmt.Errorf("source %q already registered; no existing entry was replaced", src)
		}
		return nil
	}, func() {
		progress.emitPhase(PhaseReclaim, "reclaiming original")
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
	progress.emit(ProgressEvent{
		Phase:      PhaseCompleted,
		BytesDone:  totalBytes,
		BytesTotal: totalBytes,
		FilesDone:  totalFiles,
		FilesTotal: totalFiles,
		Message:    "move completed",
	})
	return entry, nil
}

// lapseRecheck re-tests, immediately before the first write, the plan
// predicates another process can lapse between the shared preflight and
// the move: the source still exists, is still not a symlink, nothing has
// appeared at the destination, and no registry entry for the source has
// appeared. Each lapse is reported as the failed check of the same name
// the preflight uses, so the refusal renders — and unwraps to
// ErrAlreadySymlink — exactly like a preflight refusal.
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
	// A stale registry entry for the same source is just as lapse-able:
	// another process can register it between the preflight and this
	// recheck. The read is lock-free and writes nothing (LoadReadOnly), so
	// it can run before the first write — reaching the in-transaction
	// AddIfNew check in the register phase instead would mean the symlink,
	// the marker with the original, the verified copy, and a live pending
	// record already exist. That AddIfNew check stays as defense in depth
	// for the window between this recheck and the commit. An unreadable
	// registry fails closed: no move can commit against it anyway, and
	// proceeding would strand the residue above.
	reg, err := registry.LoadReadOnly()
	switch {
	case err != nil:
		checks = append(checks, PlanCheck{Name: "source_not_registered", OK: false,
			Detail: "registry unreadable, so the duplicate-source check cannot run: " + err.Error()})
	case reg.FindBySource(src) != nil:
		checks = append(checks, PlanCheck{Name: "source_not_registered", OK: false,
			Detail: "source is already registered: " + src})
	}
	// Operation markers at the source mean a move, restore, or undo is in
	// flight or was interrupted there: moving now would strand that
	// operation's staging and parked symlink. Refuse before any write.
	// (Move re-scans after reserving its own marker below, closing the
	// window between this recheck and the reservation.)
	for _, suffix := range []string{MoveBackupSuffix, RestoreTmpSuffix, UndoTmpSuffix} {
		marker := src + suffix
		if _, err := os.Lstat(marker); err == nil {
			checks = append(checks, PlanCheck{Name: "no_operation_marker", OK: false,
				Detail: "operation marker present at " + marker + " (move, restore, or undo in flight or interrupted); inspect and remove it manually before moving — repair --plan only sees registered entries, and a move source is unregistered by definition"})
		} else if !errors.Is(err, os.ErrNotExist) {
			checks = append(checks, PlanCheck{Name: "no_operation_marker", OK: false,
				Detail: "cannot inspect for operation markers at " + marker + ": " + err.Error()})
		}
	}
	return checks
}

// isMountPointPath is a package-level seam so tests can inject the
// mount-point classification.
var isMountPointPath = isMountPoint

// IsVolumeRootPath reports whether path is the root of a mounted volume.
// Exported so read models (internal/status) can gate destructive
// operations on the same classification the engine refuses on, instead of
// re-deriving it and drifting apart.
func IsVolumeRootPath(path string) bool { return isMountPointPath(path) }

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

// requireRecordedLinkTarget verifies the symlink at src still points at
// the recorded external path, the same strict predicate commitUndo
// re-validates under the registry lock (cleaned target text must equal the
// recorded external path). Restore calls it before any write and again
// after the minutes-long copy, immediately before the symlink is removed:
// a target that changed in between (or a real file swapped in for the
// link) refuses here, discarding only the staging copy. A link that merely
// *resolves* to the recorded copy (relative text, symlink chain) is
// refused too — fail closed; `repair` re-points it at the recorded path
// first, after which restore proceeds.
func requireRecordedLinkTarget(src, externalPath string) error {
	target, err := os.Readlink(src)
	if err != nil {
		return fmt.Errorf("%w: cannot read link at %s: %v", ErrLinkRetargeted, src, err)
	}
	if filepath.Clean(target) != filepath.Clean(externalPath) {
		return fmt.Errorf("%w: %s points at %s, expected %s", ErrLinkRetargeted, src, target, externalPath)
	}
	return nil
}

// Restore copies the recorded external copy back over the managed symlink,
// verified byte-for-byte before anything destructive happens, and — unless
// KeepCopy is set — removes the external copy only after the promoted copy
// is durable.
//
// Guard matrix:
//
//   - A volume-root external path refuses before any write (restoring a
//     mount point would copy the whole volume home and then delete it).
//   - The operation marker <source>.restore-tmp is reserved with an
//     exclusive Mkdir: a pre-existing marker (another restore in flight,
//     or a crashed one) refuses, and the residue is never cleaned up by
//     the refusal. A foreign-marker scan after the reservation closes the
//     reserve/scan race, so at most one restore/undo per entry proceeds.
//   - The source must still be the recorded symlink, re-validated after
//     the minutes-long copy immediately before the swap.
//   - The external copy is compared against the stored move-time manifest
//     before staging (drift gate), and re-verified unchanged immediately
//     before the swap: edits through the managed symlink while the copy
//     ran land in the external tree, and deleting that tree would destroy
//     them. A mismatch refuses cleanly — symlink, external copy and
//     registry untouched, only the staging copy discarded.
//   - The staging copy lives in a unique directory inside the reserved
//     marker, so concurrent operations never share a staging path.
//   - The promoted copy is synced (files and directories) and the swap's
//     directory entries are synced before the external copy is removed;
//     a sync failure keeps the external copy and reports exact locations.
//   - The swap parks the outgoing symlink inside the marker and promotes
//     the verified copy with atomic renames; a failed promotion puts the
//     parked link back, so the source is never left missing.
func Restore(opts RestoreOptions) error {
	ctx := ctxOrBackground(opts.Context)
	progress := &progressEmitter{structured: opts.ProgressCallback, raw: opts.ProgressFn}
	e := opts.Entry

	// Defence in depth for entries that are already registered: restoring a
	// mount point would copy the whole volume home and then RemoveAll the
	// volume itself. Nothing is written on refusal.
	if isMountPointPath(e.ExternalPath) {
		return fmt.Errorf("refusing to restore: external path %s is a volume root, not a tracked external copy", e.ExternalPath)
	}

	src := e.Source

	// Mutual exclusion: the marker is reserved with an exclusive Mkdir, so
	// two restores of the same entry — or a restore racing an undo — can
	// never both reach the destructive swap. A pre-existing marker means
	// another operation is in flight or crashed; the refusal never removes
	// it (a crashed operation's residue is evidence, not garbage).
	marker := src + RestoreTmpSuffix
	if err := os.Mkdir(marker, 0o700); err != nil {
		return fmt.Errorf("restore refused: operation marker at %q already exists — another restore may be in progress or crashed; inspect it before restoring: %w", marker, err)
	}
	markerInfo, err := os.Lstat(marker)
	if err != nil {
		return fmt.Errorf("stat restore marker: %w", err)
	}
	// keepMarker retains the marker (with the parked previous link) on the
	// post-swap error paths, whose messages point at it for manual recovery.
	// Every other exit removes only what this call created, guarded by
	// stillSame so a substituted path is never removed.
	keepMarker := false
	stage := ""
	var stageInfo fs.FileInfo
	cleanup := func() {
		if stage != "" && stillSame(stage, stageInfo) == nil {
			_ = os.RemoveAll(stage)
		}
		if stillSame(marker, markerInfo) == nil {
			_ = os.RemoveAll(marker)
		}
	}
	defer func() {
		if !keepMarker {
			cleanup()
		}
	}()

	// Scanning for foreign markers after reserving our own closes the
	// reserve/scan race: whichever operation scans last sees the other's
	// marker and refuses, so at most one operation per entry proceeds.
	for _, foreign := range operationMarkers(e) {
		if foreign == marker {
			continue
		}
		if _, err := os.Lstat(foreign); !errors.Is(err, os.ErrNotExist) {
			if foreign == src+MoveBackupSuffix {
				return fmt.Errorf("pending move recovery at %q; inspect its original before restoring", foreign)
			}
			return fmt.Errorf("restore refused: operation marker at %q — another move, restore, or undo may be in progress or crashed; inspect it before restoring", foreign)
		}
	}

	fi, err := os.Lstat(src)
	if err != nil {
		return fmt.Errorf("stat source symlink: %w", err)
	}
	if fi.Mode()&os.ModeSymlink == 0 {
		return fmt.Errorf("%s is not a symlink", src)
	}
	// The link must still be the one the move left behind, aimed at the
	// recorded external copy. A retargeted link is a conflict, not a
	// restore candidate: restoring would destroy the foreign link,
	// install data copied from the recorded external path, and delete
	// that external copy even though the managed link no longer points
	// there. Nothing is written on refusal.
	if err := requireRecordedLinkTarget(src, e.ExternalPath); err != nil {
		return err
	}

	if _, err := os.Stat(e.ExternalPath); err != nil {
		return ErrDiskOffline
	}

	extFi, err := os.Stat(e.ExternalPath)
	if err != nil {
		return fmt.Errorf("stat external: %w", err)
	}

	// Verify the restored copy against a manifest of the external original
	// before any destructive step: the symlink at src stays in place until
	// the copy is proven equivalent.
	progress.emitPhase(PhaseManifest, "building external manifest")
	extManifest, err := buildManifest(e.ExternalPath)
	if err != nil {
		return fmt.Errorf("manifest external: %w", err)
	}
	// Refuse special files up front: syncMoveTree cannot durably sync
	// devices/FIFOs/sockets, and discovering that only after the full
	// copy (fresh-review finding F18) wasted the copy and produced a
	// confusing late failure. Move refuses such trees at plan time;
	// legacy or imported entries can still carry them.
	if bad := firstSpecialNode(extManifest); bad != "" {
		return fmt.Errorf("restore refused: external copy %s contains special file %q (device/FIFO/socket), which the durability sync cannot handle — remove it from the copy and re-run", e.ExternalPath, bad)
	}
	totalBytes, totalFiles := manifestTotals(extManifest)

	// Refuse drift from the manifest persisted at move time before anything
	// is written: restoring would delete the external copy and promote
	// these bytes to the sole copy. Entries without a stored manifest keep
	// today's behaviour behind one warning.
	if err := storedManifestGate("restore", e, extManifest); err != nil {
		return err
	}

	// The verified copy is staged in a unique directory inside the reserved
	// marker, so concurrent operations can never share a staging path.
	stage, err = os.MkdirTemp(marker, "copy-")
	if err != nil {
		return fmt.Errorf("create restore staging: %w", err)
	}
	stageInfo, err = os.Lstat(stage)
	if err != nil {
		return fmt.Errorf("stat restore staging: %w", err)
	}
	staged := filepath.Join(stage, "copy")

	if err := ctx.Err(); err != nil {
		return fmt.Errorf("restore cancelled before copy: %w", err)
	}
	progress.emit(ProgressEvent{
		Phase:      PhaseCopy,
		BytesTotal: totalBytes,
		FilesTotal: totalFiles,
		Message:    "copying back from external volume",
	})
	if err := copyPath(ctx, e.ExternalPath, staged, extFi.IsDir(), opts.ProgressFn); err != nil {
		return fmt.Errorf("copy back: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("restore cancelled after copy: %w", err)
	}

	progress.emit(ProgressEvent{
		Phase:      PhaseVerify,
		BytesDone:  totalBytes,
		BytesTotal: totalBytes,
		FilesDone:  totalFiles,
		FilesTotal: totalFiles,
		Message:    "verifying restore copy",
	})
	tmpManifest, err := buildManifest(staged)
	if err != nil {
		return fmt.Errorf("manifest restore copy: %w", err)
	}
	if diffs := compareManifests(extManifest, tmpManifest); len(diffs) > 0 {
		return newFidelityError("restore", staged, diffs)
	}

	// Re-validate the link after the copy: a retarget (or a real file
	// swapped in for the link) while the copy ran must refuse here,
	// leaving the foreign state and the external copy untouched and
	// discarding only the staging copy.
	if err := requireRecordedLinkTarget(src, e.ExternalPath); err != nil {
		return err
	}

	// Durability before destruction: the promoted copy must be on stable
	// storage before the external original is removed — the same ordering
	// the forward move enforces before touching the source.
	if err := syncMoveTree(staged); err != nil {
		return fmt.Errorf("sync restored copy: %w", err)
	}

	// Re-verify the external copy is unchanged since the manifest the
	// staging copy was verified against, immediately before the first
	// rename so the window is as narrow as possible. Edits made through
	// the managed symlink while the copy or the sync ran land in the
	// external tree; deleting that tree would destroy edits the promoted
	// copy does not contain, so without KeepCopy a mismatch refuses
	// cleanly (symlink, external copy and registry untouched, only the
	// staging copy discarded). With KeepCopy nothing is deleted, so a
	// mismatch is not destructive — but the promoted copy and the
	// retained copy then diverge, and that used to pass silently
	// (fresh-review finding): warn instead, so the user knows the two
	// copies differ.
	if err := verifyExternalUnchanged("restore", e.ExternalPath, extManifest); err != nil {
		if !opts.KeepCopy {
			return err
		}
		if errors.Is(err, ErrExternalChangedMidOperation) {
			warnBoth(opts.WarningFn, "external copy %s changed during the restore; the restored copy at %s reflects the verified baseline while the retained copy holds the newer edits — inspect both before deleting anything: %v", e.ExternalPath, src, err)
		} else {
			warnBoth(opts.WarningFn, "could not re-verify external copy %s before the swap; continuing because --keep retains it: %v", e.ExternalPath, err)
		}
	}

	// Last clean refusal point: once the first swap rename runs, the
	// restore runs to completion (ctx is deliberately not consulted
	// between the atomic renames). A cancel here discards only the
	// staging copy — symlink, external copy, and registry untouched.
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("restore cancelled before swap: %w", err)
	}

	// Swap: park the outgoing symlink inside the marker, then promote the
	// verified copy. Each step is an atomic rename; a failed promotion puts
	// the parked link back, so the source is never left missing.
	previousLink := filepath.Join(marker, "previous-link")
	if err := os.Rename(src, previousLink); err != nil {
		return fmt.Errorf("remove symlink: %w", err)
	}
	// Promote the verified copy. moveExclusive (RENAME_EXCL) refuses if a
	// foreign node appeared at the source in the park→promote window —
	// a plain os.Rename would silently replace it.
	if err := moveExclusive(staged, src); err != nil {
		if rerr := restoreParkedLink(previousLink, src); rerr != nil {
			keepMarker = true
			return fmt.Errorf("rename restored copy: %w (and rolling back the symlink failed: %v; previous link retained at %q, restored copy at %q)", err, rerr, previousLink, staged)
		}
		return fmt.Errorf("rename restored copy: %w", err)
	}

	// The swap is done; from here on, failures report exact locations and
	// keep the external copy rather than destroying the only durable copy.
	if err := syncManifestDir(filepath.Dir(src)); err != nil {
		keepMarker = true
		return fmt.Errorf("restored copy installed at %q but syncing the original location failed: %w — external copy retained at %q; previous link at %q", src, err, e.ExternalPath, previousLink)
	}

	// Untrack inside a registry transaction, before the external copy is
	// deleted: a persist failure here rolls the swap back, so the refusal
	// leaves the symlink, the external copy, and the registry exactly as
	// they were instead of stranding a stale entry that points at a
	// deleted external path.
	if opts.Untrack {
		if _, err := seamCommit(func(r *registry.Registry) error {
			if r.FindByID(e.ID) == nil {
				return fmt.Errorf("entry %s is no longer in the registry", e.ID)
			}
			r.Remove(e.ID)
			return nil
		}); err != nil {
			if rbErr := rollbackUndoSwap(e, undoSwap{staged: staged, previousLink: previousLink}); rbErr != nil {
				keepMarker = true
				return fmt.Errorf("restored copy installed at %q but the registry untrack failed: %w (rollback incomplete: %v; previous link retained at %q, restored copy at %q)", src, err, rbErr, previousLink, staged)
			}
			return fmt.Errorf("restore refused at the registry untrack: %w — rolled back: the symlink is restored at %q and the external copy at %q is intact", err, src, e.ExternalPath)
		}
		// The entry is gone; its stored manifest is orphaned. Remove it
		// so dead baselines do not accumulate — a failure here is only
		// waste, never data loss, so warn rather than fail the restore.
		if rmErr := removeStoredManifest(e.ID); rmErr != nil {
			warnBoth(opts.WarningFn, "could not remove the orphaned manifest of entry %s: %v", e.ID, rmErr)
		}
	}

	// markRetained records that the external copy was kept, for the
	// caller's outcome report.
	markRetained := func() {
		if opts.Outcome != nil {
			opts.Outcome.ExternalRetained = true
		}
	}

	if !opts.KeepCopy {
		// The window between the pre-swap re-verify and this deletion
		// includes the swap, the directory sync, and the registry
		// untrack (which can block on another process's lock), so
		// re-verify the content once more before deleting — the same
		// post-commit guard Undo has. A mismatch keeps the external copy
		// (leftover waste, never data loss) and says where both copies
		// live.
		if now, err := buildManifest(e.ExternalPath); err != nil {
			warnBoth(opts.WarningFn, "could not re-verify external copy %s before removal; leaving it in place: %v", e.ExternalPath, err)
			markRetained()
		} else if diffs := compareManifests(extManifest, now); len(diffs) > 0 {
			warnBoth(opts.WarningFn, "external copy %s changed during the restore; leaving it in place (restored copy is at %s): %s", e.ExternalPath, src, strings.Join(diffs, "; "))
			markRetained()
		} else if err := os.RemoveAll(e.ExternalPath); err != nil {
			warnBoth(opts.WarningFn, "could not remove external copy %s: %v", e.ExternalPath, err)
			markRetained()
		}
	} else {
		markRetained()
		if opts.Untrack {
			// KeepCopy with Untrack: the entry is gone, so the retained
			// external copy is no longer managed by anything — say so
			// loudly instead of letting it look like tracked data.
			warnBoth(opts.WarningFn, "external copy retained at %s per --keep; the entry is now untracked, so this copy is no longer managed — inspect it before deleting anything", e.ExternalPath)
		}
	}

	cleanup()
	keepMarker = true
	if err := syncManifestDir(filepath.Dir(marker)); err != nil {
		warnBoth(opts.WarningFn, "restore completed but syncing the cleanup failed: %v", err)
	}
	progress.emit(ProgressEvent{
		Phase:      PhaseCompleted,
		BytesDone:  totalBytes,
		BytesTotal: totalBytes,
		FilesDone:  totalFiles,
		FilesTotal: totalFiles,
		Message:    "restore completed",
	})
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
//
// After a remount (the target recomputed under a new mount point), Repair
// additionally verifies the content at the new path against the stored
// manifest before relinking — refusing on mismatch rather than pointing the
// managed link at unverified bytes — and re-anchors the stored manifest to
// the new path afterwards, so later verify, restore, and undo keep working
// instead of refusing on a stale manifest identity. Entries without a
// stored manifest have no baseline to verify against; the relink proceeds
// with a loud stderr warning (mirroring storedManifestGate's warning for
// restore/undo) rather than silently. volumeRoot is a seam so tests can
// exercise the remount path with synthetic fixtures.
func Repair(e *registry.Entry, currentMountPoint string) error {
	// Refuse while any operation marker sits at the source: a leftover
	// marker means a move, restore, or undo is mid-flight or was
	// interrupted, and relinking now would race it or strand its staging.
	// (Repair's own .repair-tmp is deliberately not in operationMarkers:
	// the next repair removes it before relinking.)
	for _, marker := range operationMarkers(e) {
		if _, err := os.Lstat(marker); !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("operation marker at %q (move, restore, or undo in flight or interrupted); run repair --plan before changing the link", marker)
		}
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

	// Defence in depth, mirroring Restore's volume-root refusal: relinking
	// a mount point would make the managed symlink point at an entire
	// volume, and a later restore or undo of that entry would copy the
	// volume home and then delete the volume itself. Refuse before
	// anything is written.
	if isMountPointPath(desired) {
		return fmt.Errorf("refusing to repair: relink target %s is a volume root, not a tracked external copy", desired)
	}

	// Remount: the relink target moved to a new mount point. Verify the
	// content there against the stored manifest before relinking (read-
	// only), so the repair never points the managed link at bytes the
	// baseline does not know. The verified manifest is carried through to
	// the re-anchor below so the tree is hashed once, not twice, while
	// the registry lock is held.
	var remountStored *StoredManifest
	if desired != e.ExternalPath {
		var err error
		remountStored, err = checkRemountContent(e, desired)
		if err != nil {
			return err
		}
		if remountStored == nil {
			// No baseline to verify against: say so loudly instead of
			// silently relinking to unverified bytes (restore/undo warn
			// via storedManifestGate for the same condition).
			fmt.Fprintf(os.Stderr, "warning: entry %s has no stored manifest; relinking to the remounted path %s without content verification — inspect the copy, then run verify --baseline\n", e.ID, desired)
		}
	}

	if hadSymlink {
		if target, err := os.Readlink(e.Source); err == nil &&
			filepath.Clean(target) == filepath.Clean(desired) {
			// Already linked to the live target — the filesystem needs no
			// change, but a previous repair may have crashed between the
			// link swap and the registry persist, leaving the entry
			// recorded under the old mount point. Complete the repair
			// registry-side only; the caller persists e. The stored
			// manifest is re-anchored to the new path as well, so a
			// crash between the two persists stays recoverable by
			// re-running repair.
			if desired != e.ExternalPath {
				e.ExternalPath = desired
				if err := reanchorStoredManifest(e, remountStored); err != nil {
					return fmt.Errorf("link already points at the remounted path %s, but re-anchoring the stored manifest failed: %w", desired, err)
				}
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
		// Re-validate the source node immediately before the rename —
		// the remount content hash above can take minutes on a large
		// tree, and os.Rename atomically replaces whatever sits at the
		// source, including a foreign regular file swapped in meanwhile
		// (the symlink-replaced scenario the monitor exists to catch).
		// Every other destructive path re-validates before its rename;
		// Repair was the outlier. A changed node refuses, leaving the
		// foreign state untouched.
		if err := stillSame(e.Source, fi); err != nil {
			os.Remove(tmp)
			return fmt.Errorf("refusing to repair: source %s changed during the repair (%v); leaving it untouched — re-run repair to re-classify", e.Source, err)
		}
		if err := os.Rename(tmp, e.Source); err != nil {
			os.Remove(tmp)
			return fmt.Errorf("replace symlink: %w", err)
		}
	} else {
		// Missing source: drop a stale repair marker first, matching the
		// hadSymlink branch, so an interrupted previous repair does not
		// block this one (os.Remove only unlinks files/symlinks; a
		// foreign directory makes the Symlink below fail closed).
		_ = os.Remove(e.Source + RepairTmpSuffix)
		if err := os.Symlink(desired, e.Source); err != nil {
			return fmt.Errorf("create repaired symlink: %w", err)
		}
	}

	if desired != e.ExternalPath {
		e.ExternalPath = desired
		// Re-anchor the stored manifest to the new mount point so later
		// verify, restore, and undo keep working instead of refusing on
		// a stale manifest identity. The content was verified against
		// the baseline before the swap; the verified manifest is
		// re-persisted with the new path identity without hashing the
		// tree again (see reanchorStoredManifest).
		if err := reanchorStoredManifest(e, remountStored); err != nil {
			return fmt.Errorf("link repaired to %s, but re-anchoring the stored manifest failed: %w — re-run repair to complete the registry side", desired, err)
		}
	}
	return nil
}

// copyPath is a package-level variable so tests can substitute copy
// implementations that simulate corrupted or incomplete copies. The ctx
// parameter is honoured by the default implementation through
// exec.CommandContext: cancelling ctx kills the copy subprocess.
var copyPath = func(ctx context.Context, src, dst string, isDir bool, progressFn func(string)) error {
	if isDir {
		return rsyncDir(ctx, src, dst, progressFn)
	}
	return dittoFile(ctx, src, dst)
}

// --extended-attributes (Apple rsync 2.6.9 -E, openrsync) preserves extended
// attributes so copies pass the manifest's xattr comparison; -a already
// covers modes, timestamps, and symlinks, -H hard links.
func rsyncDir(ctx context.Context, src, dst string, progressFn func(string)) error {
	srcArg := strings.TrimRight(src, "/") + "/"
	cmd := exec.CommandContext(ctx, "rsync", "-aH", "--extended-attributes", "--progress", srcArg, dst+"/")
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
		return attributeCopyError(ctx, <-errCh)
	}
	return attributeCopyError(ctx, cmd.Run())
}

func dittoFile(ctx context.Context, src, dst string) error {
	return attributeCopyError(ctx, exec.CommandContext(ctx, "ditto", src, dst).Run())
}

// attributeCopyError attributes a failed copy subprocess to the
// cancellation ONLY when the subprocess was actually killed by it:
// exec.CommandContext kills the child on cancel, but Wait returns a bare
// "signal: killed" *ExitError that does NOT wrap ctx.Err() (verified
// empirically on go1.27), so without this the CLI would report a confusing
// generic error with exit 1 instead of an honest interruption with exit 130.
//
// A copy that fails on its own — ENOSPC, EIO, a disconnect mid-rsync —
// exits with a status code, and that real cause must survive even when the
// context happens to be cancelled at the same moment: masking it as
// "context canceled" hides disk-full conditions from the user and
// misattributes the failure in profile apply's cancel accounting.
// A nil error passes through untouched — a copy that completed despite
// the cancel is caught by the caller's post-copy ctx check.
func attributeCopyError(ctx context.Context, err error) error {
	if err == nil || ctx.Err() == nil {
		return err
	}
	if errors.Is(err, ctx.Err()) {
		return fmt.Errorf("copy interrupted: %w", ctx.Err())
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		if ws, ok := exitErr.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
			// Killed by exec.CommandContext's cancel watcher.
			return fmt.Errorf("copy interrupted: %w", ctx.Err())
		}
	}
	return err
}

// volumeRoot is a package-level seam so tests can inject volume-root
// classification for synthetic (non-/Volumes) fixtures; production uses
// realVolumeRoot.
var volumeRoot = realVolumeRoot

// realVolumeRoot returns the /Volumes/<name> prefix of a path, or "".
func realVolumeRoot(path string) string {
	if !strings.HasPrefix(path, "/Volumes/") {
		return ""
	}
	parts := strings.SplitN(path[len("/Volumes/"):], "/", 2)
	return "/Volumes/" + parts[0]
}
