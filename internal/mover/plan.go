package mover

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"

	"extmover/internal/backup"
	"extmover/internal/disks"
)

// PlanCheck is one named preflight outcome. Names are part of the move
// --dry-run --json contract; new checks may be added, existing names must
// not change meaning.
type PlanCheck struct {
	Name   string `json:"name"`
	OK     bool   `json:"ok"`
	Detail string `json:"detail,omitempty"`
}

// Plan is the result of checking a prospective move without performing it.
// PlanMove never writes: no directories, files, symlinks, registry entries,
// or copy processes are created.
type Plan struct {
	Source       string      `json:"source"`
	SourceKind   string      `json:"source_kind"` // missing|file|directory|symlink|other
	Destination  string      `json:"destination"`
	LogicalBytes int64       `json:"logical_bytes"` // sum of regular-file sizes under the source
	FileCount    int64       `json:"file_count"`
	DirCount     int64       `json:"dir_count"`
	SymlinkCount int64       `json:"symlink_count"`
	OtherCount   int64       `json:"other_count"` // devices, FIFOs, sockets
	Admissible   bool        `json:"admissible"`
	Checks       []PlanCheck `json:"checks"`
	Warnings     []string    `json:"warnings,omitempty"`
}

// PlanOptions describes the move to plan. Source and Destination must be
// absolute paths; Volume is the selected destination volume as reported by
// the live external-disk list.
type PlanOptions struct {
	Source      string
	Destination string
	Volume      disks.Volume
}

// PlanMove resolves and checks a prospective move and returns the plan.
// Every detectable problem is a failed check or a warning on the returned
// Plan; callers turn an inadmissible plan into a PlanError.
//
// Checks, in reporting order:
//
//	source_exists      the source path exists
//	source_not_symlink the source is not already a symlink (the engine
//	                   refuses to re-link a symlink, see ErrAlreadySymlink)
//	source_readable    every node under the source can be traversed and
//	                   every regular file opened for reading (a copy would
//	                   fail mid-move otherwise)
//	source_no_special_files
//	                   the source contains no device/FIFO/socket entries,
//	                   which the post-copy durability sync cannot handle
//	                   (refused up front rather than after the full copy)
//	destination_free   nothing exists at the destination path yet
//	volume_identity    the destination lies under the declared volume mount
//	                   point and the volume has a UUID
//	volume_external    a /Volumes-shaped declared mount point must not host
//	                   the internal volume; non-/Volumes declared mount
//	                   points cannot be verified and pass with a warning
//	volume_capacity    free space on the volume covers the logical source
//	                   size plus a 5% margin (matching the engine's rule)
//
// Warnings are non-blocking observations: symlinked ancestors of the source
// (macOS system paths such as /tmp qualify, so this must not refuse a
// move), a destination parent that will only be created during the actual
// move, an unverifiable external identity, or an unverifiable capacity.
func PlanMove(opts PlanOptions) Plan {
	src := filepath.Clean(opts.Source)
	dst := filepath.Clean(opts.Destination)
	plan := Plan{Source: src, Destination: dst}

	// -- source ----------------------------------------------------------
	var (
		walkErrs   []string
		sourceErr  error
		haveSource = true
	)
	fi, err := os.Lstat(src)
	switch {
	case err != nil:
		plan.SourceKind = "missing"
		haveSource = false
		sourceErr = err
	case fi.Mode()&os.ModeSymlink != 0:
		plan.SourceKind = "symlink"
	case fi.IsDir():
		plan.SourceKind = "directory"
	case fi.Mode().IsRegular():
		plan.SourceKind = "file"
	default:
		plan.SourceKind = "other"
	}

	// Symlinked ancestors are a non-blocking hazard: the recorded absolute
	// source path keeps following whatever the ancestor points at. macOS
	// system paths (/tmp, /var) are symlinks, so this is reported rather
	// than refused.
	for _, ancestor := range ancestors(src) {
		if afi, err := os.Lstat(ancestor); err == nil && afi.Mode()&os.ModeSymlink != 0 {
			plan.Warnings = append(plan.Warnings, "ancestor "+ancestor+" is a symlink; the recorded source path follows it")
		}
	}

	if haveSource {
		var files, dirs, symlinks, others int64
		plan.LogicalBytes, files, dirs, symlinks, others, walkErrs = surveyTree(src)
		plan.FileCount, plan.DirCount, plan.SymlinkCount, plan.OtherCount = files, dirs, symlinks, others
	}

	// -- volume context ---------------------------------------------------
	// The declared mount point, falling back to what the destination path
	// itself declares, then to its parent (the engine's historic capacity
	// reference for destinations outside /Volumes).
	mp := filepath.Clean(opts.Volume.MountPoint)
	if mp == "." || mp == "" {
		if mp = volumeRoot(dst); mp == "" {
			mp = filepath.Dir(dst)
		}
	}
	underVolume := dst == mp || strings.HasPrefix(dst, mp+string(filepath.Separator))

	// Surface filesystem limits: detect macOS metadata in the source
	// that the destination filesystem may not preserve, and warn
	// instead of silently dropping it. Non-blocking: the copy proceeds
	// and the manifest verification catches any actual loss.
	if haveSource && mp != "" {
		dstFSType := seamFilesystemType(mp)
		if dstFSType != "" {
			meta := surveySourceMetadata(src)
			limits := filesystemLimitsFor(dstFSType)
			plan.Warnings = append(plan.Warnings, filesystemLimitWarnings(meta, limits)...)
		}
	}

	// Backup safety: warn that a symlink is not a backup and that the
	// external drive must be backed up independently. Non-blocking.
	// seamBackupWarnings allows tests to inject backup warnings without
	// invoking tmutil.
	if seamBackupWarnings != nil {
		plan.Warnings = append(plan.Warnings, seamBackupWarnings(src, dst)...)
	}

	if _, err := os.Lstat(filepath.Dir(dst)); err != nil {
		plan.Warnings = append(plan.Warnings,
			"destination parent "+filepath.Dir(dst)+" does not exist yet; it is created during the actual move")
	}

	// -- checks ------------------------------------------------------------
	checks := make([]PlanCheck, 0, 7)

	exists := PlanCheck{Name: "source_exists", OK: haveSource}
	if !haveSource {
		exists.Detail = "source not found: " + src + " (" + sourceErr.Error() + ")"
	}
	checks = append(checks, exists)

	notSymlink := PlanCheck{Name: "source_not_symlink", OK: plan.SourceKind != "symlink"}
	if !notSymlink.OK {
		notSymlink.Detail = "source is already a symlink: " + src
	}
	checks = append(checks, notSymlink)

	readable := PlanCheck{Name: "source_readable", OK: true}
	switch {
	case !haveSource:
		readable.Detail = "not checked: source missing"
	case len(walkErrs) > 0:
		readable.OK = false
		readable.Detail = "source is not fully readable: " + strings.Join(walkErrs, "; ")
	}
	checks = append(checks, readable)

	// Special files (devices, FIFOs, sockets) used to be a non-blocking
	// warning, but the move then failed unconditionally at the post-copy
	// durability sync — syncMoveTree cannot sync them — after the full
	// copy had already run (fresh-review finding F18). Refuse at plan
	// time instead, before any copy starts.
	noSpecial := PlanCheck{Name: "source_no_special_files", OK: plan.OtherCount == 0}
	if !noSpecial.OK {
		noSpecial.Detail = fmt.Sprintf("source contains %d special (device/FIFO/socket) entries; the durability sync cannot handle them and the move would fail only after the full copy — remove them from the source and re-run", plan.OtherCount)
	}
	checks = append(checks, noSpecial)

	dstFree := PlanCheck{Name: "destination_free", OK: true}
	if _, err := os.Lstat(dst); err == nil {
		dstFree.OK = false
		dstFree.Detail = "destination already exists: " + dst
	}
	checks = append(checks, dstFree)

	identity := PlanCheck{Name: "volume_identity", OK: underVolume}
	switch {
	case opts.Volume.UUID == "":
		// Engine calls without a recorded UUID keep their historic
		// compatibility: identity is still bound to the mount point, and
		// the missing UUID is reported rather than refused.
		identity.Detail = "destination volume has no UUID; identity not fully verified"
		plan.Warnings = append(plan.Warnings, identity.Detail)
	case !underVolume:
		identity.OK = false
		identity.Detail = "destination " + dst + " is not under declared mount point " + mp
	}
	checks = append(checks, identity)

	external := PlanCheck{Name: "volume_external", OK: true}
	if volRoot := volumeRoot(mp); volRoot == mp && mp != "/" {
		if pathDev, rootDev, err := seamVolumeDevices(mp); err == nil && pathDev == rootDev {
			external.OK = false
			external.Detail = "declared mount point " + mp + " hosts the internal volume"
		} else if err != nil {
			external.Detail = "declared mount point " + mp + " is not accessible; external identity not verified"
			plan.Warnings = append(plan.Warnings, external.Detail)
		}
	} else {
		external.Detail = "declared mount point " + mp + " is not a /Volumes path; external identity not verified"
		plan.Warnings = append(plan.Warnings, external.Detail)
	}
	checks = append(checks, external)

	capacity := PlanCheck{Name: "volume_capacity", OK: true}
	need := plan.LogicalBytes * 105 / 100
	free, err := seamVolumeFree(mp)
	switch {
	case err != nil:
		capacity.Detail = "free space on " + mp + " could not be determined; capacity not verified"
		plan.Warnings = append(plan.Warnings, capacity.Detail)
	case need > free:
		capacity.OK = false
		capacity.Detail = "insufficient free space on destination: need ~" +
			strconv.FormatInt(need, 10) + " bytes, have " + strconv.FormatInt(free, 10)
	}
	checks = append(checks, capacity)

	plan.Checks = checks
	plan.Admissible = true
	for _, c := range checks {
		if !c.OK {
			plan.Admissible = false
		}
	}
	return plan
}

// PlanError is returned by Move when the shared preflight refuses the
// operation. It carries the full plan so callers (CLI, TUI) can report or
// display exactly which checks failed.
type PlanError struct {
	Plan Plan
}

func (e *PlanError) Error() string {
	var failed []string
	for _, c := range e.Plan.Checks {
		if !c.OK {
			failed = append(failed, c.Name+": "+c.Detail)
		}
	}
	if len(failed) == 0 {
		return "move refused by preflight"
	}
	return "move refused by preflight: " + strings.Join(failed, "; ")
}

// Unwrap makes the engine's historic sentinel errors match through a plan
// refusal, so existing callers checking errors.Is(err, ErrAlreadySymlink)
// keep working.
func (e *PlanError) Unwrap() []error {
	for _, c := range e.Plan.Checks {
		if c.Name == "source_not_symlink" && !c.OK {
			return []error{ErrAlreadySymlink}
		}
	}
	return nil
}

// ancestors returns the proper ancestors of an absolute path, nearest
// first, excluding the path itself and "/".
func ancestors(path string) []string {
	if !filepath.IsAbs(path) {
		return nil
	}
	var out []string
	for p := filepath.Dir(path); p != "/"; p = filepath.Dir(p) {
		out = append(out, p)
	}
	return out
}

// surveyTree walks root without following symlinks, summing logical sizes
// and counting node kinds (files, dirs, symlinks, other). Readability is
// verified by opening every regular file; the first few failures are
// returned as bounded details.
func surveyTree(root string) (logical int64, files, dirs, symlinks, others int64, errs []string) {
	const maxReported = 5
	bound := func(path string, err error) {
		if len(errs) < maxReported {
			errs = append(errs, path+": "+err.Error())
		}
	}
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			bound(path, err)
			if d != nil && d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		info, err := d.Info()
		if err != nil {
			bound(path, err)
			return nil
		}
		switch {
		case info.Mode().IsRegular():
			files++
			logical += info.Size()
			f, err := os.Open(path)
			if err != nil {
				bound(path, err)
			} else {
				f.Close()
			}
		case info.IsDir():
			dirs++
		case info.Mode()&fs.ModeSymlink != 0:
			symlinks++
		default:
			others++
		}
		return nil
	})
	if err != nil {
		bound(root, err)
	}
	return logical, files, dirs, symlinks, others, errs
}

// seamVolumeDevices reports the device ids of path and of "/" so the
// internal-volume guard can refuse a /Volumes-shaped mount point that
// actually hosts the root filesystem. Tests replace it to exercise the
// refusal without touching /Volumes.
var seamVolumeDevices = func(path string) (pathDev, rootDev int64, err error) {
	var st, rt syscall.Stat_t
	if err := syscall.Stat(path, &st); err != nil {
		return 0, 0, err
	}
	if err := syscall.Stat("/", &rt); err != nil {
		return 0, 0, err
	}
	return int64(st.Dev), int64(rt.Dev), nil
}

// seamVolumeFree reports bytes available to the current user at dir. Tests
// replace it to force capacity failures without a constrained filesystem.
var seamVolumeFree = func(dir string) (int64, error) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(dir, &st); err != nil {
		return 0, err
	}
	return int64(st.Bavail) * int64(st.Bsize), nil
}

// seamBackupWarnings generates backup-safety warnings for a prospective
// move. Tests replace it to avoid invoking tmutil. The default
// implementation detects Time Machine configuration and checks whether
// the destination is excluded from backups.
var seamBackupWarnings = func(src, dst string) []string {
	tmStatus := backup.DetectTimeMachine()
	warnings := backup.CheckEntryWarnings(src, dst, tmStatus)
	out := make([]string, 0, len(warnings))
	for _, w := range warnings {
		out = append(out, "backup: "+w.Reason)
	}
	return out
}
