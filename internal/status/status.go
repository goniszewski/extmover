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
	"os"
	"path/filepath"
	"time"

	"extmover/internal/contract"
	"extmover/internal/disks"
	"extmover/internal/mover"
	"extmover/internal/registry"
)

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
	State        string `json:"recovery_state,omitempty"`
	MarkerPath   string `json:"marker_path"`
	OriginalPath string `json:"original_path,omitempty"`
}

func (r MoveRecovery) Label() string {
	if r.OriginalPath != "" {
		return RecoveryLabel(RecoveryOriginalRetained)
	}
	return RecoveryLabel(r.State)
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
	return EvaluateAllWithRecovery(reg, vols, InspectRecovery(reg, vols))
}

func EvaluateAllWithRecovery(reg *registry.Registry, vols []disks.Volume, recovery RecoveryReport) ([]Entry, Summary) {
	entries := make([]Entry, 0, len(reg.Entries))
	var s Summary
	for _, e := range reg.Entries {
		m := Evaluate(e, vols)
		if r := recovery.ForSource(e.Source, m.MoveRecovery); r != nil {
			m.MoveRecovery, m.RepairSafe, m.RestoreSafe = r, false, false
		}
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

	m.RestoreSafe = m.SourceKind == "symlink" && extReachable
	m.RepairSafe = (m.SourceKind == "missing" || m.SourceKind == "symlink") && (extReachable || m.DiskMounted)
	if _, err := os.Lstat(e.Source + mover.RestoreTmpSuffix); !os.IsNotExist(err) {
		m.RestoreSafe, m.RepairSafe = false, false
		m.warn("pending restore recovery: inspect " + e.Source + mover.RestoreTmpSuffix)
	}
	m.MoveRecovery = InspectMoveMarker(e.Source)
	if m.MoveRecovery != nil {
		m.RestoreSafe, m.RepairSafe = false, false
		m.warn("pending move recovery: inspect " + m.MoveRecovery.MarkerPath)
	}
	return m
}

// InspectMoveMarker is independent of volume and link checks, so inventory
// commands need not walk or resolve the registered destination.
func InspectMoveMarker(source string) *MoveRecovery {
	marker := source + mover.MoveBackupSuffix
	info, err := os.Lstat(marker)
	if os.IsNotExist(err) {
		return nil
	}
	r := &MoveRecovery{MarkerPath: marker, State: RecoveryInspect}
	if err == nil && info.IsDir() {
		original := filepath.Join(marker, "original")
		if realSource(original) {
			r.OriginalPath, r.State = original, RecoveryOriginalRetained
		}
	}
	return r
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
