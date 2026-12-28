package status

// The repair-center read model: what `repair --plan` reports and what the
// `repair <source>` fresh preflight gates on. Both derive from the same
// Evaluate/EvaluateAll classifier as everything else in this package, so
// the plan, the preflight, `status` and the TUI cannot disagree about an
// entry's live state.
//
// Every entry maps to exactly one repair-center state:
//
//	healthy            status ok
//	offline            status offline — read-only by definition: nothing can
//	                   be verified, so nothing but reveal is offered
//	link-broken        broken_symlink with the source missing or a symlink
//	                   aimed elsewhere; includes the interrupted-repair
//	                   crash window (staleRegistryLink), where the link
//	                   already sits on the live copy and only the recorded
//	                   path is stale
//	destination-missing broken_external — the recorded external copy is
//	                   gone (including a remount under a new name until
//	                   repair)
//	ambiguous          broken_both, or a real file or directory at the
//	                   source path — two candidate copies, so no automatic
//	                   action
//
// The offered actions are the existing operations, listed with the exact
// paths (and byte counts) they would touch: recreate-link (repair) only
// where a relink has something to do and its preconditions hold,
// restore-source (restore) only when restore_safe, reveal always.
// forget-entry is listed for every entry and always unavailable: this
// build has no forget verb.

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"extmover/internal/disks"
	"extmover/internal/journal"
	"extmover/internal/mover"
	"extmover/internal/registry"
)

// RepairState is the repair-center state of one entry (see package
// comment). It is derived from, and more actionable than, the five live
// statuses: it folds "what is wrong" into "what may be done about it".
type RepairState string

const (
	RepairHealthy     RepairState = "healthy"
	RepairOffline     RepairState = "offline"
	RepairLinkBroken  RepairState = "link-broken"
	RepairDestMissing RepairState = "destination-missing"
	RepairAmbiguous   RepairState = "ambiguous"
)

// Action names as they appear in the plan (JSON values are stable).
const (
	ActionRecreateLink  = "recreate-link"
	ActionRestoreSource = "restore-source"
	ActionReveal        = "reveal"
	ActionForgetEntry   = "forget-entry"
)

// Residue kinds reported for evidence of an interrupted operation.
const (
	ResidueMoveBackup        = "move-backup"         // interrupted move or deferred reclaim
	ResidueRepairTmp         = "repair-tmp"          // leftover <source>.repair-tmp
	ResidueRestoreTmp        = "restore-tmp"         // leftover <source>.restore-tmp
	ResidueUndoTmp           = "undo-tmp"            // leftover <source>.undo-tmp
	ResidueStaleRegistryLink = "registry-stale-link" // interrupted-repair crash window
)

// RepairAction is one action the repair center lists for an entry, with
// the exact paths it would touch. Only offered actions are listed, except
// forget-entry, which is always listed as unavailable. Bytes is the payload
// size the action reads or rewrites (restore-source's copy-back).
type RepairAction struct {
	Action    string   `json:"action"`
	Available bool     `json:"available"`
	Reason    string   `json:"reason,omitempty"` // why the action is unavailable
	Note      string   `json:"note,omitempty"`   // how an available action behaves
	Paths     []string `json:"paths,omitempty"`
	Bytes     int64    `json:"bytes,omitempty"`
}

// RepairResidue is one piece of on-disk (or registry) evidence that an
// operation was interrupted, reported read-only.
type RepairResidue struct {
	Kind  string `json:"kind"`
	Path  string `json:"path"`
	Bytes int64  `json:"bytes"`
	Note  string `json:"note,omitempty"`
}

// LastEvent cites the most recent journal record for an entry, so the
// operator sees the last completed operation.
type LastEvent struct {
	Event        string    `json:"event"`
	At           time.Time `json:"at"`
	ExternalPath string    `json:"external_path,omitempty"`
}

// RepairPlanEntry is one registry entry's repair-center read model. The
// recorded fields (source, external path, disk identity) are reported as
// recorded; state, actions, residue and the link target reflect the live
// check performed at plan time.
type RepairPlanEntry struct {
	ID           string      `json:"id"`
	State        RepairState `json:"state"`
	Status       Status      `json:"status"`
	Source       string      `json:"source"`
	ExternalPath string      `json:"external_path"`
	LinkTarget   string      `json:"link_target,omitempty"` // what the source symlink points at; "" when it is not a symlink
	DiskUUID     string      `json:"disk_uuid"`
	DiskName     string      `json:"disk_name"`
	DiskMounted  bool        `json:"disk_mounted"`

	Actions      []RepairAction  `json:"actions"`
	Residue      []RepairResidue `json:"residue,omitempty"`
	LastEvent    *LastEvent      `json:"last_event,omitempty"`
	MoveRecovery *MoveRecovery   `json:"move_recovery,omitempty"`
	Warnings     []string        `json:"warnings,omitempty"`
}

// RepairStateOf maps a live status read model to the repair-center state.
// e is the registry entry: the crash window is a property of the recorded
// path versus the live link, which the read model alone cannot express.
func RepairStateOf(e *registry.Entry, m Entry) RepairState {
	if staleRegistryLink(e, m) {
		// The interrupted-repair crash window: the link already sits on the
		// live copy under the current mount point and only the recorded
		// path is stale — exactly the shape a relink completes.
		return RepairLinkBroken
	}
	switch m.Status {
	case StatusOK:
		return RepairHealthy
	case StatusOffline:
		return RepairOffline
	case StatusBrokenExterna:
		return RepairDestMissing
	case StatusBrokenSymlink:
		switch m.SourceKind {
		case "missing", "symlink":
			return RepairLinkBroken
		default: // a real file/directory/other node at the source path
			return RepairAmbiguous
		}
	default: // StatusBrokenBoth
		return RepairAmbiguous
	}
}

// BuildRepairPlan maps every registry entry to its repair-center read
// model. It is read-only: nothing is written, and the journal records are
// only read to cite each entry's most recent event.
func BuildRepairPlan(reg *registry.Registry, vols []disks.Volume, recs []journal.Record) []RepairPlanEntry {
	entries := make([]RepairPlanEntry, 0, len(reg.Entries))
	for _, e := range reg.Entries {
		entries = append(entries, buildRepairPlanEntry(e, vols, recs))
	}
	return entries
}

// BuildRepairPlanEntry maps one registry entry to the same read model
// BuildRepairPlan reports per entry, for callers that preview a single
// selected entry. Read-only like BuildRepairPlan.
func BuildRepairPlanEntry(e *registry.Entry, vols []disks.Volume, recs []journal.Record) RepairPlanEntry {
	return buildRepairPlanEntry(e, vols, recs)
}

// RepairRefusal names why recreate-link must not run against this live
// state; "" means the relink may proceed. It is the decision the CLI's
// fresh repair preflight applies inside its registry transaction (see
// cmd/extmover repairPreflightRefusal — the strings and the decision table
// are pinned identical by plan_test.go), and the TUI's confirmable repair
// applies the same refusal inside its own transaction, so neither
// interface can act on a state the other would refuse.
func RepairRefusal(state RepairState, m Entry) string {
	switch state {
	case RepairHealthy:
		return "nothing to relink"
	case RepairOffline:
		return "the recorded disk is not mounted, so the relink target cannot be verified"
	case RepairAmbiguous:
		return "two candidate copies; resolve manually"
	}
	if !m.RepairSafe {
		return "the relink target cannot be verified from this state"
	}
	return ""
}

func buildRepairPlanEntry(e *registry.Entry, vols []disks.Volume, recs []journal.Record) RepairPlanEntry {
	m := Evaluate(e, vols)
	state := RepairStateOf(e, m)

	p := RepairPlanEntry{
		ID:           e.ID,
		State:        state,
		Status:       m.Status,
		Source:       e.Source,
		ExternalPath: e.ExternalPath,
		LinkTarget:   m.ReadTarget,
		DiskUUID:     e.DiskUUID,
		DiskName:     e.DiskName,
		DiskMounted:  m.DiskMounted,
		Residue:      residue(e, m),
		LastEvent:    lastEvent(e, recs),
		MoveRecovery: m.MoveRecovery,
		Warnings:     m.Warnings,
	}

	// Actions are listed in a fixed order — recreate-link, restore-source,
	// reveal, forget-entry — and only when offered.
	var actions []RepairAction
	if a, ok := recreateLinkAction(e, m, state); ok {
		actions = append(actions, a)
	}
	if m.RestoreSafe {
		actions = append(actions, RepairAction{
			Action:    ActionRestoreSource,
			Available: true,
			Paths:     []string{e.ExternalPath, e.Source},
			Bytes:     liveBytes(e.ExternalPath),
		})
	}
	actions = append(actions, revealAction(e, m), forgetAction(e))
	p.Actions = actions
	return p
}

// recreateLinkAction describes the existing `repair` for one entry. It is
// offered only where a relink has something to do (link-broken or
// destination-missing) and mover.Repair's own preconditions hold: the
// relink target must be verifiable, exactly as the repair preflight and
// mover.Repair itself require.
func recreateLinkAction(e *registry.Entry, m Entry, state RepairState) (RepairAction, bool) {
	a := RepairAction{Action: ActionRecreateLink}
	if m.MoveRecovery != nil {
		return a, false // Inspect the retained original before any relink.
	}
	switch state {
	case RepairLinkBroken, RepairDestMissing:
	default:
		return a, false // healthy, offline, ambiguous: nothing to relink
	}
	target, reason, ok := liveLinkTarget(e, m)
	if !ok {
		a.Reason = reason
		return a, false
	}
	a.Available = true
	a.Paths = []string{e.Source, target}
	if staleRegistryLink(e, m) {
		a.Note = "registry-only completion: the source link already points at the live copy; repair updates only the recorded external path"
	}
	return a, true
}

// liveLinkTarget computes the path a recreate-link would point the source
// at, mirroring mover.Repair: the recorded external path when it is live,
// otherwise the same relative path under the disk's current mount point,
// verified to exist. ok is false with the reason recreate-link cannot be
// offered — the same conditions under which repair itself would fail.
func liveLinkTarget(e *registry.Entry, m Entry) (target, reason string, ok bool) {
	if _, err := os.Stat(e.ExternalPath); err == nil {
		return e.ExternalPath, "", true
	}
	if !m.DiskMounted || m.DiskMountPoint == "" {
		return "", "the recorded external copy is unreachable and the recorded disk is offline", false
	}
	recomputed := remountedPath(e.ExternalPath, m.DiskMountPoint)
	if recomputed == "" {
		return "", "the recorded external path is not under /Volumes, so the remounted path cannot be recomputed", false
	}
	if _, err := os.Stat(recomputed); err != nil {
		return "", "the external copy is not reachable under the current mount point " + m.DiskMountPoint, false
	}
	return recomputed, "", true
}

// revealAction exposes the exact recorded and live paths: the source, the
// link target when the source is a symlink, and the recorded external path.
func revealAction(e *registry.Entry, m Entry) RepairAction {
	paths := []string{e.Source}
	if m.ReadTarget != "" {
		paths = append(paths, m.ReadTarget)
	}
	paths = append(paths, e.ExternalPath)
	return RepairAction{Action: ActionReveal, Available: true, Paths: paths}
}

// forgetAction is listed for every entry, always unavailable: this build
// has no forget verb, and registry removal stays out of scope by design.
func forgetAction(e *registry.Entry) RepairAction {
	return RepairAction{
		Action:    ActionForgetEntry,
		Available: false,
		Reason:    "unavailable in this build: extmover has no forget verb",
		Paths:     []string{e.Source},
	}
}

// residue inspects the source path's neighborhood for evidence of an
// interrupted operation and reports it read-only with exact paths and
// sizes: a leftover repair or restore temp, and the interrupted-repair
// crash window (link updated, registry record stale).
func residue(e *registry.Entry, m Entry) []RepairResidue {
	var out []RepairResidue
	for _, tmp := range []struct{ kind, suffix, note string }{
		{ResidueMoveBackup, mover.MoveBackupSuffix,
			"possible original retained by an interrupted move or deferred cleanup; inspect both copies before removing anything"},
		{ResidueRepairTmp, mover.RepairTmpSuffix,
			"left by an interrupted repair; the next repair removes it before relinking"},
		{ResidueRestoreTmp, mover.RestoreTmpSuffix,
			"staging directory left by an interrupted restore; the partial copy and possibly the parked previous symlink are inside — inspect before removing anything"},
		{ResidueUndoTmp, mover.UndoTmpSuffix,
			"staging directory left by an interrupted undo; the partial copy and possibly the parked previous symlink are inside — inspect before removing anything"},
	} {
		path := e.Source + tmp.suffix
		if _, err := os.Lstat(path); err != nil {
			if !errors.Is(err, os.ErrNotExist) {
				// Unreadable residue must not become invisible: report
				// it with the error instead of silently skipping it.
				out = append(out, RepairResidue{
					Kind: tmp.kind,
					Path: path,
					Note: "present but unreadable: " + err.Error(),
				})
			}
			continue
		}
		out = append(out, RepairResidue{
			Kind:  tmp.kind,
			Path:  path,
			Bytes: liveBytes(path),
			Note:  tmp.note,
		})
	}
	if staleRegistryLink(e, m) {
		out = append(out, RepairResidue{
			Kind:  ResidueStaleRegistryLink,
			Path:  m.ReadTarget,
			Bytes: liveBytes(m.ReadTarget),
			Note:  "the source link already points here, but the registry still records " + e.ExternalPath,
		})
	}
	return out
}

// staleRegistryLink reports the interrupted-repair crash window: the source
// link already points at the recomputed external path under the disk's
// current mount point while the registry still records the old path — the
// gap between mover.Repair's link swap and the registry persist.
func staleRegistryLink(e *registry.Entry, m Entry) bool {
	if m.SourceKind != "symlink" || !m.DiskMounted || m.DiskMountPoint == "" || m.ReadTarget == "" {
		return false
	}
	if _, err := os.Stat(e.ExternalPath); err == nil {
		return false // the recorded path is live; the record is not stale
	}
	recomputed := remountedPath(e.ExternalPath, m.DiskMountPoint)
	if recomputed == "" || filepath.Clean(recomputed) == filepath.Clean(e.ExternalPath) {
		return false
	}
	if filepath.Clean(m.ReadTarget) != filepath.Clean(recomputed) {
		return false
	}
	_, err := os.Stat(m.ReadTarget)
	return err == nil
}

// remountedPath recomputes a recorded external path under a new mount
// point, the same way mover.Repair does for a renamed volume: the portion
// of the recorded path after its /Volumes/<old-name> root is re-joined
// under the current mount point.
func remountedPath(recorded, mountPoint string) string {
	if !strings.HasPrefix(recorded, "/Volumes/") {
		return ""
	}
	rest := recorded[len("/Volumes/"):]
	if i := strings.IndexByte(rest, '/'); i >= 0 {
		return filepath.Join(mountPoint, rest[i:])
	}
	return ""
}

// lastEvent cites the most recent journal record for the entry — records
// are only ever appended, so file order is chronological. Matching follows
// the journal's own source filter and the record's entry ID, so a restored
// and re-moved path keeps showing its history.
func lastEvent(e *registry.Entry, recs []journal.Record) *LastEvent {
	for i := len(recs) - 1; i >= 0; i-- {
		rec := recs[i]
		if rec.EntryID == e.ID || rec.Source == e.Source {
			return &LastEvent{Event: rec.Event, At: rec.At, ExternalPath: rec.ExternalPath}
		}
	}
	return nil
}

// liveBytes reports the payload size a copy-back would read: the file's
// size, or for a directory the sum of its regular files' sizes (the same
// logical measure the move plan reports). Unreadable parts contribute what
// could be measured.
func liveBytes(path string) int64 {
	fi, err := os.Lstat(path)
	if err != nil {
		return 0
	}
	if !fi.IsDir() {
		return fi.Size()
	}
	var total int64
	_ = filepath.WalkDir(path, func(_ string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.Type().IsRegular() {
			if info, err := d.Info(); err == nil {
				total += info.Size()
			}
		}
		return nil
	})
	return total
}
