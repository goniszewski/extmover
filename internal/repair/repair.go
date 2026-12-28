// Package repair implements the single guarded relink path shared by the
// manual `extmover repair <source>` command and the monitor's opt-in
// automatic resolution of simple conflicts. Every relink — manual or
// automatic — goes through Apply so the same fresh preflight, the same
// refusals, and the same pending-move suppression apply everywhere.
package repair

import (
	"fmt"
	"path/filepath"
	"strings"

	"extmover/internal/disks"
	"extmover/internal/mover"
	"extmover/internal/registry"
	"extmover/internal/status"
)

// PreflightRefusal names why a relink must not run against the given
// freshly evaluated state, or returns "" when it may proceed. The state
// and the entry read model are both classified from disk by the caller
// inside the registry transaction, so only a state recreate-link can
// actually complete reaches mover.Repair.
func PreflightRefusal(state status.RepairState, m status.Entry) string {
	switch state {
	case status.RepairHealthy:
		return "nothing to relink"
	case status.RepairOffline:
		return "the recorded disk is not mounted, so the relink target cannot be verified"
	case status.RepairAmbiguous:
		return "two candidate copies; resolve manually"
	}
	if !m.RepairSafe {
		return "the relink target cannot be verified from this state"
	}
	return ""
}

// Apply relinks one registered entry after a fresh preflight evaluated
// inside the registry transaction. It refuses — without changing
// anything — when there is no entry, when the pending-move records cannot
// be inspected (unreadable directory or corrupt record: the record, not
// the marker, is the authority on an interrupted move, and an authority
// that cannot be read must not be assumed empty), when a pending-move
// record exists for the source (an interrupted move must never offer an
// automatic relink), when the preflight classifies the state as not
// relinkable, or
// when mover.Repair's own guards (pending-move marker, real file at the
// source, offline disk, missing external copy) fire. On success it
// returns the entry as it stands after the transaction persisted; repair
// may have re-pointed it at a remounted volume's path.
func Apply(source string, vols []disks.Volume) (*registry.Entry, error) {
	abs, err := filepath.Abs(source)
	if err != nil {
		return nil, fmt.Errorf("resolve source: %w", err)
	}
	// A pending-move record for this source suppresses relinking even when
	// the local marker directory is gone: the record, not the marker, is
	// the authority on an interrupted move. Inspection warnings fail closed
	// GLOBALLY, deliberately: a corrupt record's source is unknowable, so
	// scoping the refusal to one source would mean trusting that the
	// unreadable record does not belong to the source being repaired —
	// exactly what cannot be verified. An unreadable pending-moves
	// directory or a corrupt record means the authority cannot be
	// consulted, so every relink refuses until a human resolves it.
	pending, warnings := mover.InspectPendingMoves(vols)
	if len(warnings) > 0 {
		return nil, fmt.Errorf("repair refused: cannot inspect pending-move records (%s); resolve them with repair --plan before changing any link", strings.Join(warnings, "; "))
	}
	for _, p := range pending {
		if p.Source == abs {
			return nil, fmt.Errorf("repair refused: %s has a pending move record (%s); inspect it with repair --plan before changing the link", abs, p.ID)
		}
	}
	var repaired *registry.Entry
	_, err = registry.Mutate(func(r *registry.Registry) error {
		e := r.FindBySource(abs)
		if e == nil {
			return fmt.Errorf("no registry entry for %s", abs)
		}
		m := status.Evaluate(e, vols)
		state := status.RepairStateOf(e, m)
		if reason := PreflightRefusal(state, m); reason != "" {
			return fmt.Errorf("repair refused: %s is %s (%s)", abs, state, reason)
		}
		var mountPoint string
		for _, v := range vols {
			if v.UUID == e.DiskUUID {
				mountPoint = v.MountPoint
				break
			}
		}
		if err := mover.Repair(e, mountPoint); err != nil {
			return err
		}
		repaired = e
		return nil
	})
	if err != nil {
		return nil, err
	}
	return repaired, nil
}
