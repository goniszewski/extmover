package mover

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"extmover/internal/registry"
)

// UndoTmpSuffix marks the operation marker an undo reserves beside the
// original location (an exclusive Mkdir directory holding the unique
// staging copy and, during the swap, the parked previous symlink). Its
// presence is treated as an operation-in-progress marker the same way
// .restore-tmp and .pre-symlink-backup are.
const UndoTmpSuffix = ".undo-tmp"

// UndoPlan is the result of checking a prospective undo without performing
// it. Source and Destination are the move's own roles reversed: the undo
// copies from Destination (the external copy) back to Source (the original
// location). PlanUndo never writes.
type UndoPlan struct {
	Source       string      `json:"source"`      // original location the content returns to
	Destination  string      `json:"destination"` // external copy the content comes from
	LogicalBytes int64       `json:"logical_bytes"`
	FileCount    int64       `json:"file_count"`
	DirCount     int64       `json:"dir_count"`
	SymlinkCount int64       `json:"symlink_count"`
	OtherCount   int64       `json:"other_count"`
	Admissible   bool        `json:"admissible"`
	Checks       []PlanCheck `json:"checks"`
	Warnings     []string    `json:"warnings,omitempty"`
}

// UndoOptions describes the undo to perform. Entry is the registry entry to
// reverse; callers pass the single latest entry (registry.Registry.Latest).
type UndoOptions struct {
	Context          context.Context
	Entry            *registry.Entry
	ProgressFn       func(line string)
	ProgressCallback func(ProgressEvent)
	// WarningFn, when non-nil, receives every non-fatal warning (which
	// also goes to stderr) — a retained external copy, a skipped cleanup.
	// See RestoreOptions.WarningFn for why this channel exists.
	WarningFn func(string)
	// Outcome, when non-nil, is filled in before Undo returns nil with
	// how the operation actually ended. See RestoreOptions.Outcome.
	Outcome *OperationOutcome
}

// seamCommit is the registry transaction undo commits through. Production
// uses registry.Mutate (the user's registry); tests point it at MutatePath
// on a temporary file to prove the transactional guarantees.
var seamCommit = registry.Mutate

// operationMarkers are the operation markers a forward move, restore, or
// undo leaves behind only while it is running (or after a crash). Any of
// them at the entry's paths means another operation may be mid-flight, so
// undo refuses rather than race it. Restore and Undo reserve their own
// marker exclusively and then scan for the others, which makes the check
// race-free.
func operationMarkers(e *registry.Entry) []string {
	return []string{
		e.Source + MoveBackupSuffix,
		e.Source + RestoreTmpSuffix,
		e.Source + UndoTmpSuffix,
	}
}

// PlanUndo resolves and checks a prospective undo of the latest move and
// returns the plan. It never writes. reg may be nil, which skips the
// registry-derived checks (Undo re-validates them inside the commit
// transaction anyway); the CLI's dry run passes the loaded registry so the
// plan is complete.
//
// Checks, in reporting order:
//
//	entry_present             the entry is still in the registry
//	entry_is_latest           no newer move has been registered since
//	destination_present       the external copy exists at the recorded path
//	destination_not_volume_root the external path is not a volume's mount
//	                          point (undoing such an entry would copy the
//	                          whole volume home and then delete the volume)
//	destination_readable      every node under the external copy can be
//	                          traversed and every regular file opened
//	source_is_recorded_symlink the original location is still the symlink
//	                          the move left behind, aimed at the recorded
//	                          external path (any other state means the
//	                          target changed since the move and undo
//	                          refuses rather than clobber it)
//	no_operation_in_progress  no move/restore/undo staging file exists at
//	                          the entry's paths
//
// Content edited through the symlink after the move is not "changed" for
// this plan: the external copy is the single live copy of the data, so undo
// carries the current content home (verified byte-for-byte during apply)
// instead of refusing, which would trap the data behind the symlink. The
// stored-manifest drift gate in Undo is the check that asks first: edits
// through the symlink are drift, and undo proceeds only once they are
// re-baselined with `verify --baseline`.
func PlanUndo(reg *registry.Registry, e *registry.Entry) UndoPlan {
	plan := UndoPlan{Source: filepath.Clean(e.Source), Destination: filepath.Clean(e.ExternalPath)}

	checks := make([]PlanCheck, 0, 6)

	if reg != nil {
		present := PlanCheck{Name: "entry_present", OK: reg.FindByID(e.ID) != nil}
		if !present.OK {
			present.Detail = "entry " + e.ID + " is no longer in the registry"
		}
		checks = append(checks, present)

		latest := PlanCheck{Name: "entry_is_latest", OK: false}
		if l := reg.Latest(); l != nil && l.ID == e.ID {
			latest.OK = true
		} else if l != nil {
			latest.Detail = fmt.Sprintf("a newer move (%s) was registered at %s; only the latest move can be undone",
				l.Source, l.MovedAt.Format("2006-01-02 15:04:05"))
		} else {
			latest.Detail = "the registry has no moves"
		}
		checks = append(checks, latest)
	}

	dstPresent := PlanCheck{Name: "destination_present", OK: true}
	if _, err := os.Stat(e.ExternalPath); err != nil {
		dstPresent.OK = false
		dstPresent.Detail = "external copy not found: " + e.ExternalPath
	}
	checks = append(checks, dstPresent)

	// Defence in depth mirroring Restore's volume-root refusal: an entry
	// whose external path classifies as a mount point (hand-edited
	// registry, or any future import path) must never be undone — the undo
	// would copy the whole volume home and then RemoveAll the volume.
	volumeRoot := PlanCheck{Name: "destination_not_volume_root", OK: !isMountPointPath(e.ExternalPath)}
	if !volumeRoot.OK {
		volumeRoot.Detail = "external path " + e.ExternalPath + " is a volume root; undoing would copy the whole volume home and then delete the volume itself"
	}
	checks = append(checks, volumeRoot)

	readable := PlanCheck{Name: "destination_readable", OK: true}
	if dstPresent.OK {
		var walkErrs []string
		plan.LogicalBytes, plan.FileCount, plan.DirCount, plan.SymlinkCount, plan.OtherCount, walkErrs = surveyTree(e.ExternalPath)
		if len(walkErrs) > 0 {
			readable.OK = false
			readable.Detail = "external copy is not fully readable: " + walkErrs[0]
		}
		if plan.OtherCount > 0 {
			plan.Warnings = append(plan.Warnings,
				"external copy contains special (device/FIFO/socket) entries; the copy must reproduce them or the undo fails verification")
		}
	}
	checks = append(checks, readable)

	srcCheck := PlanCheck{Name: "source_is_recorded_symlink", OK: true}
	fi, err := os.Lstat(e.Source)
	switch {
	case err != nil:
		srcCheck.OK = false
		srcCheck.Detail = "original location " + e.Source + " is gone; it changed since the move"
	case fi.Mode()&os.ModeSymlink == 0:
		srcCheck.OK = false
		srcCheck.Detail = "original location " + e.Source + " now holds a real " + kindWord(fi) +
			"; it changed since the move, so undo refuses to replace it"
	default:
		target, linkErr := os.Readlink(e.Source)
		if linkErr != nil || filepath.Clean(target) != filepath.Clean(e.ExternalPath) {
			srcCheck.OK = false
			srcCheck.Detail = "original location " + e.Source + " no longer points at " + e.ExternalPath
		}
	}
	checks = append(checks, srcCheck)

	inProgress := PlanCheck{Name: "no_operation_in_progress", OK: true}
	for _, marker := range operationMarkers(e) {
		if _, err := os.Lstat(marker); err == nil {
			inProgress.OK = false
			inProgress.Detail = marker + " exists; another operation is in progress or crashed — resolve it first"
			break
		}
	}
	checks = append(checks, inProgress)

	plan.Checks = checks
	plan.Admissible = true
	for _, c := range checks {
		if !c.OK {
			plan.Admissible = false
		}
	}
	return plan
}

func kindWord(fi os.FileInfo) string {
	switch {
	case fi.IsDir():
		return "directory"
	case fi.Mode().IsRegular():
		return "file"
	default:
		return "entry"
	}
}

// UndoPlanError is returned by Undo when the reverse preflight refuses the
// operation. It carries the full plan so callers can report exactly which
// checks failed.
type UndoPlanError struct {
	Plan UndoPlan
}

func (e *UndoPlanError) Error() string {
	var failed []string
	for _, c := range e.Plan.Checks {
		if !c.OK {
			failed = append(failed, c.Name+": "+c.Detail)
		}
	}
	if len(failed) == 0 {
		return "undo refused by preflight"
	}
	return "undo refused by preflight: " + strings.Join(failed, "; ")
}

// Unwrap makes the sentinel errors match through a plan refusal, mirroring
// PlanError: a replaced original location is ErrUnsafeSource, a missing
// external copy is ErrExternalMissing.
func (e *UndoPlanError) Unwrap() []error {
	for _, c := range e.Plan.Checks {
		if c.OK {
			continue
		}
		switch c.Name {
		case "source_is_recorded_symlink":
			if strings.Contains(c.Detail, "holds a real") {
				return []error{ErrUnsafeSource}
			}
		case "destination_present":
			return []error{ErrExternalMissing}
		}
	}
	return nil
}

// Undo reverses the recorded move: it copies the external copy back to the
// original location through the same fidelity pipeline as forward moves
// (copy to a staging path, verify against a manifest of the external
// original, then swap), removes the external copy, and removes the entry —
// all guarded so that a refused or failed undo leaves the filesystem and
// the registry exactly as they were.
//
// Guard matrix:
//
//   - Reverse preflight (PlanUndo) refuses before any write: missing or
//     replaced original location, missing external copy, newer move
//     registered, or an operation-in-progress marker.
//   - The external copy is compared against the manifest persisted at move
//     time (or the last accepted `verify --baseline`) before anything is
//     staged: drift refuses the undo, because proceeding would delete the
//     external copy and promote drifted bytes to the sole copy. Entries
//     without a stored manifest keep the pre-manifest behaviour behind one
//     warning.
//   - The staging copy is verified against a manifest of the external
//     original (SHA-256 per file, sizes, modes, kinds, symlink targets,
//     xattrs) before the swap; any mismatch discards the staging copy and
//     touches nothing else.
//   - The commit runs inside the registry transaction's exclusive lock:
//     entry presence, latest-move, and source-symlink state are re-validated
//     there, so a move that completed while the copy ran re-routes the undo
//     into a clean refusal. On any commit failure the registry file is left
//     byte-for-byte untouched and the filesystem swap is rolled back, so a
//     failed undo leaves the filesystem and the registry exactly as they
//     were.
//   - The external copy is re-verified unchanged immediately before the
//     commit and once more after it (the window between includes the
//     registry transaction, which can block on another process's lock):
//     edits through the managed symlink while the copy ran land in the
//     external tree, and deleting that tree would destroy them. A
//     pre-commit mismatch refuses cleanly; a post-commit mismatch keeps
//     the external copy (leftover waste, never data loss) and reports
//     where both copies live.
//   - The promoted copy is synced before the commit and the swap's
//     directory entries are synced after it, before the external copy is
//     removed; a sync failure keeps the external copy.
//   - The external copy is removed only after the commit succeeds; a failure
//     there is reported as a warning (leftover waste), never data loss.
func Undo(opts UndoOptions) error {
	ctx := ctxOrBackground(opts.Context)
	progress := &progressEmitter{structured: opts.ProgressCallback, raw: opts.ProgressFn}
	e := opts.Entry
	if e == nil || e.Source == "" || e.ExternalPath == "" {
		return fmt.Errorf("undo: no registry entry to reverse")
	}

	// Filesystem guards first: nothing has been written when they refuse.
	// Registry-derived guards are re-checked inside the commit transaction.
	// The plan also refuses a volume-root external path.
	plan := PlanUndo(nil, e)
	if !plan.Admissible {
		return &UndoPlanError{Plan: plan}
	}

	extFi, err := os.Lstat(e.ExternalPath)
	if err != nil {
		return fmt.Errorf("stat external copy: %w", err)
	}

	// Mutual exclusion, the same scheme as Restore: the marker is reserved
	// with an exclusive Mkdir (a pre-existing marker — another operation in
	// flight or crashed — refuses and is never cleaned up by the refusal),
	// then scanned for foreign markers, which closes the reserve/scan race.
	marker := e.Source + UndoTmpSuffix
	if err := os.Mkdir(marker, 0o700); err != nil {
		return fmt.Errorf("undo refused: operation marker at %q already exists — another operation may be in progress or crashed; inspect it before undoing: %w", marker, err)
	}
	markerInfo, err := os.Lstat(marker)
	if err != nil {
		return fmt.Errorf("stat undo marker: %w", err)
	}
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

	for _, foreign := range operationMarkers(e) {
		if foreign == marker {
			continue
		}
		if _, err := os.Lstat(foreign); !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("undo refused: operation marker at %q — another move, restore, or undo may be in progress or crashed; resolve it first", foreign)
		}
	}

	// Long phase, no registry lock held (the copy can take minutes): stage
	// the external copy in a unique directory inside the reserved marker
	// and prove it faithful before anything destructive happens.
	progress.emitPhase(PhaseManifest, "building external manifest")
	extManifest, err := buildManifest(e.ExternalPath)
	if err != nil {
		return fmt.Errorf("manifest external: %w", err)
	}
	// Refuse special files up front, before the copy: syncMoveTree cannot
	// durably sync devices/FIFOs/sockets, and discovering that only after
	// the full copy (fresh-review finding F18) wasted the copy. See
	// Restore for the same guard.
	if bad := firstSpecialNode(extManifest); bad != "" {
		return fmt.Errorf("undo refused: external copy %s contains special file %q (device/FIFO/socket), which the durability sync cannot handle — remove it from the copy and re-run", e.ExternalPath, bad)
	}
	totalBytes, totalFiles := manifestTotals(extManifest)

	// Refuse drift from the manifest persisted at move time before staging
	// anything: undo would delete the external copy and promote these bytes
	// to the sole copy. Entries without a stored manifest keep today's
	// behaviour behind one warning.
	if err := storedManifestGate("undo", e, extManifest); err != nil {
		return err
	}

	stage, err = os.MkdirTemp(marker, "copy-")
	if err != nil {
		return fmt.Errorf("create undo staging: %w", err)
	}
	stageInfo, err = os.Lstat(stage)
	if err != nil {
		return fmt.Errorf("stat undo staging: %w", err)
	}
	staged := filepath.Join(stage, "copy")

	if err := ctx.Err(); err != nil {
		return fmt.Errorf("undo cancelled before copy: %w", err)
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
		return fmt.Errorf("undo cancelled after copy: %w", err)
	}

	progress.emit(ProgressEvent{
		Phase:      PhaseVerify,
		BytesDone:  totalBytes,
		BytesTotal: totalBytes,
		FilesDone:  totalFiles,
		FilesTotal: totalFiles,
		Message:    "verifying undo copy",
	})
	tmpManifest, err := buildManifest(staged)
	if err != nil {
		return fmt.Errorf("manifest undo copy: %w", err)
	}
	if diffs := compareManifests(extManifest, tmpManifest); len(diffs) > 0 {
		return newFidelityError("undo", staged, diffs)
	}

	// Re-verify the external copy is unchanged since the manifest the
	// staging copy was verified against, before the commit: edits through
	// the managed symlink while the copy ran land in the external tree,
	// and the commit is followed by deleting that tree. A mismatch refuses
	// cleanly — symlink, external copy and registry untouched.
	if err := verifyExternalUnchanged("undo", e.ExternalPath, extManifest); err != nil {
		return err
	}

	// Durability before destruction: the promoted copy must be on stable
	// storage before the external original is removed.
	if err := syncMoveTree(staged); err != nil {
		return fmt.Errorf("sync undo copy: %w", err)
	}

	// Last clean refusal point: the swap runs inside the commit
	// transaction, and ctx is deliberately not consulted once it starts
	// (a cancel cannot strand a half-swapped state). A cancel here
	// discards only the staging copy — symlink, external copy, and
	// registry untouched.
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("undo cancelled before commit: %w", err)
	}

	// Commit: re-validate every mutable guard and perform the swap while
	// holding the registry lock, so concurrent extmover writers cannot
	// interleave. A fn error leaves the registry file untouched.
	swap := undoSwap{staged: staged, previousLink: filepath.Join(marker, "previous-link")}
	if _, err := seamCommit(func(r *registry.Registry) error {
		return commitUndo(r, e, swap)
	}); err != nil {
		// The transaction failed. If the swap happened before the failure
		// (a registry persist error after a successful commit body), put
		// the filesystem back exactly as it was: the documented invariant
		// is that a failed undo leaves filesystem and registry untouched.
		if rbErr := rollbackUndoSwap(e, swap); rbErr != nil {
			keepMarker = true
			return fmt.Errorf("%w — rollback incomplete: %v; staged copy retained at %q, previous link at %q", err, rbErr, swap.staged, swap.previousLink)
		}
		return err
	}

	// The commit persisted. The entry is gone, so its stored manifest is
	// orphaned — remove it (a failure is only waste, never data loss).
	if rmErr := removeStoredManifest(e.ID); rmErr != nil {
		warnBoth(opts.WarningFn, "could not remove the orphaned manifest of entry %s: %v", e.ID, rmErr)
	}

	// Sync the swap's directory entries before
	// destroying the external copy; on failure keep the external copy and
	// report exact locations.
	if err := syncManifestDir(filepath.Dir(e.Source)); err != nil {
		keepMarker = true
		return fmt.Errorf("undo committed (entry removed, restored copy at %q) but syncing the original location failed: %w — external copy retained at %q; previous link at %q", e.Source, err, e.ExternalPath, swap.previousLink)
	}

	// The window between the pre-commit re-verify and this deletion
	// includes the registry transaction, which can block on another
	// process's lock, so re-verify once more before deleting. A mismatch
	// keeps the external copy (leftover waste, never data loss) and says
	// where both copies live.
	markRetained := func() {
		if opts.Outcome != nil {
			opts.Outcome.ExternalRetained = true
		}
	}
	if now, err := buildManifest(e.ExternalPath); err != nil {
		warnBoth(opts.WarningFn, "could not re-verify external copy %s before removal; leaving it in place: %v", e.ExternalPath, err)
		markRetained()
	} else if diffs := compareManifests(extManifest, now); len(diffs) > 0 {
		warnBoth(opts.WarningFn, "external copy %s changed during the undo; leaving it in place (restored copy is at %s): %s", e.ExternalPath, e.Source, strings.Join(diffs, "; "))
		markRetained()
	} else if err := os.RemoveAll(e.ExternalPath); err != nil {
		warnBoth(opts.WarningFn, "could not remove external copy %s: %v", e.ExternalPath, err)
		markRetained()
	}

	cleanup()
	keepMarker = true
	if err := syncManifestDir(filepath.Dir(marker)); err != nil {
		warnBoth(opts.WarningFn, "undo completed but syncing the cleanup failed: %v", err)
	}
	progress.emit(ProgressEvent{
		Phase:      PhaseCompleted,
		BytesDone:  totalBytes,
		BytesTotal: totalBytes,
		FilesDone:  totalFiles,
		FilesTotal: totalFiles,
		Message:    "undo completed",
	})
	return nil
}

// undoSwap describes the two paths of the undo swap: the verified staging
// copy to promote, and the marker-internal path the outgoing symlink is
// parked at while the swap runs (and retained for rollback).
type undoSwap struct {
	staged       string
	previousLink string
}

// commitUndo is the transaction body of Undo: it re-validates the guards
// that can change while the copy ran, swaps the symlink for the staged
// copy, and removes the entry. Any error aborts the transaction, leaving
// the registry exactly as before; the staging copy is cleaned up by the
// caller. The swap parks the outgoing symlink at swap.previousLink and
// promotes the verified copy with atomic renames; a failed promotion puts
// the parked link back, so the source is never left missing.
func commitUndo(r *registry.Registry, e *registry.Entry, swap undoSwap) error {
	cur := r.FindByID(e.ID)
	if cur == nil {
		return fmt.Errorf("undo refused: the entry for %s is no longer in the registry", e.Source)
	}
	if latest := r.Latest(); latest == nil || latest.ID != cur.ID {
		return fmt.Errorf("undo refused: a newer move was registered; only the latest move can be undone")
	}

	// The original location must still be the symlink the move left behind:
	// this is the last chance to catch a target that changed while the copy
	// ran.
	fi, err := os.Lstat(e.Source)
	switch {
	case err == nil && fi.Mode()&os.ModeSymlink == 0:
		return fmt.Errorf("%w: %s changed since the move", ErrUnsafeSource, e.Source)
	case err == nil:
		target, linkErr := os.Readlink(e.Source)
		if linkErr != nil || filepath.Clean(target) != filepath.Clean(e.ExternalPath) {
			return fmt.Errorf("undo refused: %s no longer points at %s", e.Source, e.ExternalPath)
		}
	default:
		return fmt.Errorf("undo refused: %s changed since the move: %v", e.Source, err)
	}

	if err := os.Rename(e.Source, swap.previousLink); err != nil {
		return fmt.Errorf("remove symlink: %w", err)
	}
	// Promote exclusively: a foreign node appearing at the source in the
	// park→promote window is refused, never silently replaced.
	if err := moveExclusive(swap.staged, e.Source); err != nil {
		// Put the parked link back so nothing is left broken; the
		// external copy is still intact at this point either way. The
		// rollback never overwrites a foreign node either.
		if rerr := restoreParkedLink(swap.previousLink, e.Source); rerr != nil {
			return fmt.Errorf("rename restored copy: %w (and rolling back the symlink failed: %v; previous link at %q, restored copy at %q)", err, rerr, swap.previousLink, swap.staged)
		}
		return fmt.Errorf("rename restored copy: %w", err)
	}

	r.Remove(cur.ID)
	return nil
}

// rollbackUndoSwap puts the filesystem back to its pre-operation state
// after a failed commit whose body may already have performed the swap (a
// registry persist error after commitUndo returned nil, or a failed
// registry untrack at the end of Restore). It is a no-op when the
// source is still the symlink (the swap never happened or was already
// rolled back inside the commit body). Otherwise it moves the installed
// copy back to the staging path and restores the parked symlink — or
// recreates it — so a failed operation leaves the filesystem exactly as
// it found it. The external copy is guaranteed intact here: Restore and
// Undo only remove it after the registry step succeeds.
func rollbackUndoSwap(e *registry.Entry, swap undoSwap) error {
	fi, err := os.Lstat(e.Source)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		// The symlink was parked but the copy was not installed (or the
		// in-commit rollback also failed). Put the parked link back if it
		// is still there; otherwise recreate it.
		if _, lerr := os.Lstat(swap.previousLink); lerr == nil {
			if rerr := os.Rename(swap.previousLink, e.Source); rerr != nil {
				return fmt.Errorf("source %s is missing and moving the parked link back failed: %v", e.Source, rerr)
			}
			return nil
		}
		if serr := os.Symlink(e.ExternalPath, e.Source); serr != nil {
			return fmt.Errorf("source %s is missing and the symlink could not be recreated: %v", e.Source, serr)
		}
		return nil
	case err != nil:
		return fmt.Errorf("stat source during rollback: %w", err)
	case fi.Mode()&os.ModeSymlink != 0:
		return nil // the swap never happened; nothing to roll back
	default:
		// The verified copy was installed at the source; move it back to
		// the staging path and restore the parked link (or recreate it).
		if rerr := os.Rename(e.Source, swap.staged); rerr != nil {
			return fmt.Errorf("cannot move the installed copy at %s back to staging %s: %v", e.Source, swap.staged, rerr)
		}
		if _, lerr := os.Lstat(swap.previousLink); lerr == nil {
			if rerr := os.Rename(swap.previousLink, e.Source); rerr != nil {
				return fmt.Errorf("copy returned to staging but restoring the parked link failed: %v", rerr)
			}
			return nil
		}
		if serr := os.Symlink(e.ExternalPath, e.Source); serr != nil {
			return fmt.Errorf("copy returned to staging but recreating the symlink failed: %v", serr)
		}
		return nil
	}
}
