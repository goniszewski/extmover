// Package status is the single shared classifier for the live state of a
// registry entry. CLI (`status`), JSON consumers, and the TUI read model all
// derive from Evaluate/EvaluateAll so they cannot disagree about what an
// entry's state is.
//
// Every registry entry is classified into exactly one of five statuses:
//
//	ok             symlink present, points at the recorded external path,
//	               and the external copy is reachable
//	offline        symlink intact and correctly aimed, but the recorded
//	               disk is not mounted, so the external copy cannot be
//	               verified. Offline is never presented as broken.
//	broken_symlink the source path is missing, replaced by a real file or
//	               directory, or the symlink points somewhere other than
//	               the recorded external path
//	broken_external disk mounted and symlink correct, but the external
//	               copy is not reachable at the recorded path (includes a
//	               volume that remounted under a new name until repair)
//	broken_both    disk mounted, but neither the symlink nor the external
//	               copy is usable
//
// Precedence rule: when the recorded disk is offline the external copy
// cannot be live-verified, so no broken_external/broken_both is ever
// reported; a locally verifiable link defect still reports broken_symlink
// (with a warning that the external copy is unverified) because that is
// certain regardless of what the offline disk holds.
package status

import (
	"errors"
	"os"
	"path/filepath"
	"time"

	"extmover/internal/contract"
	"extmover/internal/disks"
	"extmover/internal/mover"
	"extmover/internal/registry"
)

// volumeRootPath classifies whether a path is a mounted volume's root.
// Seam so tests can inject the classification; production delegates to
// the mover's, so the read model and the engine never disagree.
var volumeRootPath = mover.IsVolumeRootPath

// Status is one of the five entry states (see package comment).
type Status string

const (
	StatusOK            Status = "ok"
	StatusOffline       Status = "offline"
	StatusBrokenSymlink Status = "broken_symlink"
	StatusBrokenExterna Status = "broken_external"
	StatusBrokenBoth    Status = "broken_both"
)

// MoveRecovery describes a retained move marker independently of link health.
type MoveRecovery struct {
	MarkerPath   string `json:"marker_path"`
	OriginalPath string `json:"original_path,omitempty"`
}

func (r MoveRecovery) Label() string {
	if r.OriginalPath != "" {
		return "Recovery needed: original retained"
	}
	return "Recovery needed: inspect move backup"
}

// Entry is one registry entry's read model: the recorded registry fields
// (source, external_path, disk identity, recorded size) are reported as
// recorded; everything else is the result of live verification performed at
// CheckedAt. The two classes are never conflated — a field name without a
// live counterpart is a recorded value, not a verified one.
type Entry struct {
	ID         string `json:"id"`
	Status     Status `json:"status"`
	Source     string `json:"source"`
	SourceKind string `json:"source_kind"` // missing|symlink|file|directory|other

	// ExternalPath is the recorded expected link target; ReadTarget is what
	// the source symlink actually points at ("" when the source is not a
	// symlink).
	ExternalPath string `json:"external_path"`
	ReadTarget   string `json:"read_target"`

	DiskUUID       string `json:"disk_uuid"`
	DiskName       string `json:"disk_name"`
	DiskMounted    bool   `json:"disk_mounted"`
	DiskMountPoint string `json:"disk_mount_point,omitempty"` // set only while mounted

	RecordedSizeBytes int64     `json:"recorded_size_bytes"`
	MovedAt           time.Time `json:"moved_at"`
	Imported          bool      `json:"imported"`

	CheckedAt time.Time `json:"checked_at"`

	// Safe-action flags: true only when the corresponding operation's own
	// preconditions are satisfied by this live check, so a GUI can gate its
	// buttons on them without re-deriving state.
	RepairSafe  bool `json:"repair_safe"`
	RestoreSafe bool `json:"restore_safe"`

	// RestoreRefusal is the one-line reason the live check refuses
	// restore, set for refusal causes not derivable from the other fields
	// (operation-marker residue, a volume-root external path). GUIs surface
	// it verbatim instead of re-deriving state and drifting from the
	// engine.
	RestoreRefusal string `json:"restore_refusal,omitempty"`

	MoveRecovery *MoveRecovery `json:"move_recovery,omitempty"`
	Warnings     []string      `json:"warnings,omitempty"`
}

// Summary counts entries per status for a whole registry.
type Summary struct {
	Total          int `json:"total"`
	OK             int `json:"ok"`
	Offline        int `json:"offline"`
	BrokenSymlink  int `json:"broken_symlink"`
	BrokenExternal int `json:"broken_external"`
	BrokenBoth     int `json:"broken_both"`
}

// EvaluateAll classifies every entry in reg against the live external volume
// list and returns the read model with per-status counts.
func EvaluateAll(reg *registry.Registry, vols []disks.Volume) ([]Entry, Summary) {
	entries := make([]Entry, 0, len(reg.Entries))
	var s Summary
	for _, e := range reg.Entries {
		m := Evaluate(e, vols)
		entries = append(entries, m)
		s.Total++
		switch m.Status {
		case StatusOK:
			s.OK++
		case StatusOffline:
			s.Offline++
		case StatusBrokenSymlink:
			s.BrokenSymlink++
		case StatusBrokenExterna:
			s.BrokenExternal++
		case StatusBrokenBoth:
			s.BrokenBoth++
		}
	}
	return entries, s
}

// Evaluate classifies one entry against the live external volume list.
func Evaluate(e *registry.Entry, vols []disks.Volume) Entry {
	m := Entry{
		ID:                e.ID,
		Status:            StatusOK,
		Source:            e.Source,
		ExternalPath:      e.ExternalPath,
		DiskUUID:          e.DiskUUID,
		DiskName:          e.DiskName,
		RecordedSizeBytes: e.SizeBytes,
		MovedAt:           e.MovedAt,
		Imported:          e.Imported,
		CheckedAt:         contract.Now().UTC(),
	}

	for _, v := range vols {
		if v.UUID == e.DiskUUID {
			m.DiskMounted = true
			m.DiskMountPoint = v.MountPoint
			break
		}
	}

	switch fi, err := os.Lstat(e.Source); {
	case err != nil:
		m.SourceKind = "missing"
	case fi.Mode()&os.ModeSymlink != 0:
		m.SourceKind = "symlink"
		if target, err := os.Readlink(e.Source); err == nil {
			m.ReadTarget = target
		}
	case fi.IsDir():
		m.SourceKind = "directory"
	case fi.Mode().IsRegular():
		m.SourceKind = "file"
	default:
		m.SourceKind = "other"
	}

	extReachable := func() bool { _, err := os.Stat(e.ExternalPath); return err == nil }()
	targetMatches := m.SourceKind == "symlink" && linkResolvesTo(e.Source, m.ReadTarget, e.ExternalPath)

	switch {
	case targetMatches && extReachable:
		m.Status = StatusOK
		if !m.DiskMounted {
			m.warn("recorded disk " + displayUUID(e.DiskUUID) + " is not among mounted external volumes; external path verified directly")
		}
	case targetMatches && !extReachable:
		if m.DiskMounted {
			m.Status = StatusBrokenExterna
		} else {
			m.Status = StatusOffline
			m.warn("recorded disk " + displayUUID(e.DiskUUID) + " is offline; external copy not verified")
		}
	case extReachable:
		m.Status = StatusBrokenSymlink
		if m.SourceKind == "symlink" {
			m.warn("symlink points to " + m.ReadTarget + ", expected " + e.ExternalPath)
		} else {
			m.warn("source path holds a real " + m.SourceKind + ", not a symlink")
		}
	default:
		if m.DiskMounted {
			m.Status = StatusBrokenBoth
		} else {
			// The link defect is locally certain; the external copy is
			// unverifiable while the disk is offline, so this is never
			// reported as broken_external/broken_both.
			m.Status = StatusBrokenSymlink
			m.warn("recorded disk " + displayUUID(e.DiskUUID) + " is offline; external copy not verified")
		}
	}

	// Restore replaces the link and (without --keep) deletes the external
	// copy, so it is only safe when the link is still exactly the one the
	// move left behind: cleaned target text equal to the recorded external
	// path — the same strict predicate the engine's Restore enforces (and
	// commitUndo re-validates). A link that merely resolves to the recorded
	// copy, or points anywhere else, is a conflict: repair re-points it
	// first, then restore becomes safe.
	//
	// The gate refuses everything knowable without hashing the external
	// tree: link identity, reachability, operation-marker residue, and a
	// volume-root external path (all checked below). Content drift against
	// the stored move-time manifest is only knowable by hashing, so the
	// engine re-validates it at runtime after the copy and before the
	// swap; that refusal surfaces in the operation's progress output, not
	// in this read model.
	m.RestoreSafe = m.SourceKind == "symlink" && extReachable &&
		filepath.Clean(m.ReadTarget) == filepath.Clean(e.ExternalPath)
	m.RepairSafe = (m.SourceKind == "missing" || m.SourceKind == "symlink") && (extReachable || m.DiskMounted)
	marker := e.Source + mover.MoveBackupSuffix
	if info, err := os.Lstat(marker); !os.IsNotExist(err) {
		m.RestoreSafe = false
		m.RepairSafe = false
		m.MoveRecovery = &MoveRecovery{MarkerPath: marker}
		// An empty or unreadable marker does not establish that the
		// original is still there. Do not follow a symlink marker.
		if err == nil && info.IsDir() {
			original := filepath.Join(marker, "original")
			if fi, err := os.Lstat(original); err == nil && (fi.IsDir() || fi.Mode().IsRegular()) {
				m.MoveRecovery.OriginalPath = original
			}
		}
		m.warn("pending move recovery: inspect " + marker)
	}

	// Operation-marker residue the engine's Restore refuses on: a crashed
	// or in-flight restore/undo leaves <source>.restore-tmp or
	// <source>.undo-tmp, and Restore's foreign-marker scan refuses while
	// any is present. The read model must refuse too — otherwise the TUI
	// gate sends the user through a confirm screen and a progress run into
	// a runtime refusal (fresh-review finding). MoveBackupSuffix is
	// handled above; .repair-tmp is deliberately not in the engine's scan
	// set, so it is not checked here either.
	for _, suffix := range []string{mover.RestoreTmpSuffix, mover.UndoTmpSuffix} {
		residue := e.Source + suffix
		if _, err := os.Lstat(residue); err == nil {
			m.RestoreSafe = false
			if m.RestoreRefusal == "" {
				m.RestoreRefusal = "restore disabled: operation marker residue at " + residue + " — inspect it before restoring"
			}
			m.warn("operation marker residue: inspect " + residue)
		} else if !errors.Is(err, os.ErrNotExist) {
			m.RestoreSafe = false
			if m.RestoreRefusal == "" {
				m.RestoreRefusal = "restore disabled: cannot inspect for operation marker residue at " + residue + ": " + err.Error()
			}
			m.warn("cannot inspect operation marker at " + residue + ": " + err.Error())
		}
	}
	// A volume-root external path is refused by the engine before any
	// write (restoring a mount point would copy the whole volume home and
	// then delete it); the gate must refuse it too.
	if volumeRootPath(e.ExternalPath) {
		m.RestoreSafe = false
		if m.RestoreRefusal == "" {
			m.RestoreRefusal = "restore disabled: the recorded external path " + e.ExternalPath + " is a volume root, not a tracked copy"
		}
		m.warn("recorded external path is a volume root: " + e.ExternalPath)
	}
	return m
}

func (m *Entry) warn(s string) {
	m.Warnings = append(m.Warnings, s)
}

// linkResolvesTo reports whether a symlink at source with recorded target
// text points at expected. Exact cleaned match is the common case; a
// relative or otherwise equivalent link is accepted when both sides resolve
// to the same real path (which requires the external copy to exist). A
// relative link is additionally accepted when its text, resolved against the
// source directory alone, equals expected: that resolution needs no target
// on disk, so an intact relative link stays offline — never broken_symlink —
// while the recorded disk is unmounted.
func linkResolvesTo(source, readTarget, expected string) bool {
	if filepath.Clean(readTarget) == filepath.Clean(expected) {
		return true
	}
	if readTarget != "" && !filepath.IsAbs(readTarget) &&
		filepath.Clean(filepath.Join(filepath.Dir(source), readTarget)) == filepath.Clean(expected) {
		return true
	}
	rs, err1 := filepath.EvalSymlinks(source)
	re, err2 := filepath.EvalSymlinks(expected)
	return err1 == nil && err2 == nil && rs == re
}

func displayUUID(uuid string) string {
	if uuid == "" {
		return "(unknown)"
	}
	return uuid
}
