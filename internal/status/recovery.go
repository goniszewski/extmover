package status

import (
	"os"
	"path/filepath"

	"extmover/internal/disks"
	"extmover/internal/mover"
	"extmover/internal/registry"
)

const (
	RecoveryOriginalRetained = "original_retained"
	RecoveryPossibleRollback = "possible_rollback"
	RecoveryJournalResidue   = "possible_journal_residue"
	RecoveryInspect          = "inspect"
)

// PendingRecovery is a read-only observation, not a reconstruction of past
// events or a re-verification of either copy. No state authorizes deletion.
type PendingRecovery struct {
	mover.PendingMoveInspection
	State string `json:"recovery_state"`
}

// RecoveryReport keeps journal observations separate from registry inventory
// and link health. A pending record can exist without any registry row.
type RecoveryReport struct {
	Pending  []PendingRecovery `json:"pending_moves,omitempty"`
	Warnings []string          `json:"pending_move_warnings,omitempty"`
}

func InspectRecovery(reg *registry.Registry, vols []disks.Volume) RecoveryReport {
	moves, warnings := mover.InspectPendingMoves(vols)
	report := RecoveryReport{Warnings: warnings}
	matching := map[string]*registry.Entry{}
	if reg != nil {
		for _, e := range reg.Entries {
			if e != nil {
				matching[e.Source] = e
			}
		}
	}
	for _, m := range moves {
		state := assessRecovery(m, matching[m.Source], reg != nil)
		report.Pending = append(report.Pending, PendingRecovery{PendingMoveInspection: m, State: state})
	}
	return report
}

func assessRecovery(m mover.PendingMoveInspection, e *registry.Entry, registryReadable bool) string {
	switch {
	case m.OriginalState == "present_unverified":
		return RecoveryOriginalRetained
	case m.OriginalState != "missing" || m.VolumeState != "mounted_at_expected_path" ||
		m.DestinationState != "present_unverified":
		return RecoveryInspect
	case e != nil && e.ID == m.ID && e.ExternalPath == m.ExternalPath && e.DiskUUID == m.DiskUUID:
		if target, err := os.Readlink(m.Source); err == nil && target == m.ExternalPath {
			return RecoveryJournalResidue
		}
	case e == nil && registryReadable && realSource(m.Source):
		return RecoveryPossibleRollback
	}
	return RecoveryInspect
}

func realSource(path string) bool {
	fi, err := os.Lstat(path)
	return err == nil && (fi.IsDir() || fi.Mode().IsRegular())
}

func RecoveryLabel(state string) string {
	switch state {
	case RecoveryOriginalRetained:
		return "Recovery needed: original retained"
	case RecoveryPossibleRollback:
		return "Recovery needed: source and external copy present (possible rollback)"
	case RecoveryJournalResidue:
		return "Recovery needed: pending record remains, original not found"
	default:
		return "Recovery needed: inspect move backup"
	}
}

// ForSource prefers observed retained data over any interpretation of an
// intent. Multiple intents for the same path are only reported as inspect.
func (r RecoveryReport) ForSource(source string, marker *MoveRecovery) *MoveRecovery {
	if marker != nil && marker.OriginalPath != "" {
		return marker
	}
	var found *MoveRecovery
	for _, p := range r.Pending {
		if p.Source != source {
			continue
		}
		if found != nil {
			return &MoveRecovery{MarkerPath: filepath.Dir(p.Original), State: RecoveryInspect}
		}
		found = &MoveRecovery{MarkerPath: filepath.Dir(p.Original), State: p.State}
		if p.State == RecoveryOriginalRetained {
			found.OriginalPath = p.Original
		}
	}
	if found != nil {
		return found
	}
	return marker
}
