package mover

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"extmover/internal/registry"
)

// undoTempSuffix marks the staging copy an undo builds beside the original
// location. Its presence is treated as an operation-in-progress marker the
// same way .restore-tmp and .pre-symlink-backup are.
const undoTempSuffix = ".undo-tmp"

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
}

// seamCommit is the registry transaction undo commits through. Production
// uses registry.Mutate (the user's registry); tests point it at MutatePath
// on a temporary file to prove the transactional guarantees.
var seamCommit = registry.Mutate

// operationMarkers are the staging paths a forward move, restore, or undo
// leaves behind only while it is running (or after a crash). Any of them at
// the undo's own paths means another operation may be mid-flight, so undo
// refuses rather than race it.
func operationMarkers(e *registry.Entry) []string {
	return []string{
		e.Source + MoveBackupSuffix,
		e.Source + ".restore-tmp",
		e.Source + undoTempSuffix,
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
//     byte-for-byte untouched and the staging copy is removed.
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
	plan := PlanUndo(nil, e)
	if !plan.Admissible {
		return &UndoPlanError{Plan: plan}
	}

	extFi, err := os.Lstat(e.ExternalPath)
	if err != nil {
		return fmt.Errorf("stat external copy: %w", err)
	}

	// Long phase, no registry lock held (the copy can take minutes): stage
	// the external copy beside the original location and prove it faithful
	// before anything destructive happens.
	progress.emitPhase(PhaseManifest, "building external manifest")
	extManifest, err := buildManifest(e.ExternalPath)
	if err != nil {
		return fmt.Errorf("manifest external: %w", err)
	}
	totalBytes, totalFiles := manifestTotals(extManifest)

	// Refuse drift from the manifest persisted at move time before staging
	// anything: undo would delete the external copy and promote these bytes
	// to the sole copy. Entries without a stored manifest keep today's
	// behaviour behind one warning.
	if err := storedManifestGate("undo", e, extManifest); err != nil {
		return err
	}

	tmp := e.Source + undoTempSuffix
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("undo cancelled before copy: %w", err)
	}
	progress.emit(ProgressEvent{
		Phase:      PhaseCopy,
		BytesTotal: totalBytes,
		FilesTotal: totalFiles,
		Message:    "copying back from external volume",
	})
	if err := copyPath(ctx, e.ExternalPath, tmp, extFi.IsDir(), opts.ProgressFn); err != nil {
		os.RemoveAll(tmp)
		return fmt.Errorf("copy back: %w", err)
	}
	if err := ctx.Err(); err != nil {
		os.RemoveAll(tmp)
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
	tmpManifest, err := buildManifest(tmp)
	if err != nil {
		os.RemoveAll(tmp)
		return fmt.Errorf("manifest undo copy: %w", err)
	}
	if diffs := compareManifests(extManifest, tmpManifest); len(diffs) > 0 {
		os.RemoveAll(tmp)
		return newFidelityError("undo", tmp, diffs)
	}

	// Commit: re-validate every mutable guard and perform the swap while
	// holding the registry lock, so concurrent extmover writers cannot
	// interleave. A fn error leaves the registry file untouched.
	if _, err := seamCommit(func(r *registry.Registry) error {
		return commitUndo(r, e, tmp)
	}); err != nil {
		os.RemoveAll(tmp)
		return err
	}

	// Inverse of move's final cleanup. After the commit the data lives at
	// the original location, so a failed removal is leftover waste.
	if err := os.RemoveAll(e.ExternalPath); err != nil {
		fmt.Fprintf(os.Stderr, "warning: could not remove external copy %s: %v\n", e.ExternalPath, err)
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

// commitUndo is the transaction body of Undo: it re-validates the guards
// that can change while the copy ran, swaps the symlink for the staged
// copy, and removes the entry. Any error aborts the transaction, leaving
// the registry exactly as before; the staging copy is cleaned up by the
// caller.
func commitUndo(r *registry.Registry, e *registry.Entry, tmp string) error {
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

	if err := os.Remove(e.Source); err != nil {
		return fmt.Errorf("remove symlink: %w", err)
	}
	if err := os.Rename(tmp, e.Source); err != nil {
		// Try to re-create the symlink so nothing is left broken; the
		// external copy is still intact at this point either way.
		if symErr := os.Symlink(e.ExternalPath, e.Source); symErr != nil {
			return fmt.Errorf("rename restored copy: %w (and restoring symlink failed: %v)", err, symErr)
		}
		return fmt.Errorf("rename restored copy: %w", err)
	}

	r.Remove(cur.ID)
	return nil
}
