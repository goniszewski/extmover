package ui

import (
	"fmt"

	"extmover/internal/disks"
	"extmover/internal/mover"
	"extmover/internal/registry"
)

// lowSpaceState resolves a volume's effective warning threshold from the
// registry and classifies its reported capacity. Unknown readings (offline
// volume, unmeasurable capacity) classify as unknown, never as full.
func lowSpaceState(v *disks.Volume, reg *registry.Registry) disks.SpaceLevel {
	t := reg.EffectiveLowSpace(v.UUID)
	return disks.ClassifySpace(v, t.Bytes, t.Disabled)
}

// lowSpaceThreshold returns the effective threshold text for a volume, used
// in warning lines.
func lowSpaceThreshold(v *disks.Volume, reg *registry.Registry) (int64, bool) {
	t := reg.EffectiveLowSpace(v.UUID)
	return t.Bytes, !t.Disabled
}

// moveLowSpaceWarning renders the compact pre-move line shown on the move
// confirm step when the projected free space after the move drops below the
// volume's warning threshold. Disabled volumes and healthy projections
// produce no line. The warning is informational: it never refuses the move.
func moveLowSpaceWarning(plan *mover.Plan, vol *disks.Volume, reg *registry.Registry) (string, bool) {
	if plan == nil || vol == nil {
		return "", false
	}
	t := reg.EffectiveLowSpace(vol.UUID)
	if t.Disabled {
		return "", false
	}
	projected := disks.ProjectedFree(vol, plan.LogicalBytes)
	if projected >= t.Bytes {
		return "", false
	}
	return fmt.Sprintf("⚠ low space: ~%s free on %s after this move (warning threshold %s)",
		humanSize(projected), vol.Name, humanSize(t.Bytes)), true
}
