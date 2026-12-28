package ui

// The TUI repair flow gives the terminal the same safety the CLI's repair
// center has: f opens a read-only preview of the selected entry's repair
// plan — the exact read model `repair --plan <source>` reports — and an
// explicit confirm runs the relink inside the registry transaction behind
// a fresh classified refusal (status.RepairRefusal, the same gate the CLI
// preflight applies). The preview writes nothing; a healthy, offline or
// ambiguous entry is never relinked, never reported Repaired, and never
// journaled; and only a relink that survived the in-transaction guard is
// journaled exactly once, after the registry persisted.

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/bubbles/key"
	tea "github.com/charmbracelet/bubbletea"

	"extmover/internal/disks"
	"extmover/internal/journal"
	"extmover/internal/mover"
	"extmover/internal/registry"
	"extmover/internal/status"
)

// listExternalVolumes is the volume world both the preview and the
// in-transaction fresh guard consult — one seam, so a remount or unmount
// between preview and confirm is classified at confirm time from the same
// live list the preview used, never from the preview's snapshot. A package
// var so tests can inject a synthetic volume list without touching
// /Volumes; production always sees disks.ListExternal.
var listExternalVolumes = disks.ListExternal

type repairStep int

const (
	repairStepPreview repairStep = iota
	repairStepProgress
)

// defaultRepairWidth is the preview's path budget when no WindowSizeMsg
// has arrived (and in tests that render without resizing).
const defaultRepairWidth = 76

type startRepairMsg struct {
	entry *registry.Entry
	plan  status.RepairPlanEntry
	err   error
}

type repairModel struct {
	entry *registry.Entry
	plan  status.RepairPlanEntry
	step  repairStep
	width int
}

func newRepairModel(entry *registry.Entry, plan status.RepairPlanEntry) repairModel {
	return repairModel{entry: entry, plan: plan, step: repairStepPreview}
}

func (m *repairModel) resize(w, _ int) {
	m.width = w - 4
}

// repairPreviewCmd builds the read-only preview for the selected entry: a
// fresh registry load and a fresh classification of the entry as it is on
// disk right now. Nothing is written.
func repairPreviewCmd(entry *registry.Entry) tea.Cmd {
	return func() tea.Msg {
		reg, err := registry.Load()
		if err != nil {
			return startRepairMsg{entry: entry, err: err}
		}
		cur := reg.FindByID(entry.ID)
		if cur == nil {
			return startRepairMsg{entry: entry, err: fmt.Errorf("entry no longer in registry: %s", entry.Source)}
		}
		vols, _ := listExternalVolumes()
		recs, _ := journal.Load()
		return startRepairMsg{entry: cur, plan: status.BuildRepairPlanEntry(cur, vols, recs)}
	}
}

// recreateLinkAction returns the plan's recreate-link action, the one the
// confirm key runs.
func recreateLinkAction(p status.RepairPlanEntry) (status.RepairAction, bool) {
	for _, a := range p.Actions {
		if a.Action == status.ActionRecreateLink {
			return a, true
		}
	}
	return status.RepairAction{}, false
}

func (m repairModel) update(msg tea.Msg) (repairModel, tea.Cmd) {
	if msg, ok := msg.(tea.KeyMsg); ok && m.step == repairStepPreview {
		if key.Matches(msg, keys.Confirm) {
			// Only a plan whose recreate-link is offered and available is
			// confirmable; anything else stays on the preview until esc.
			if a, ok := recreateLinkAction(m.plan); ok && a.Available {
				m.step = repairStepProgress
				return m, confirmRepairCmd(m.entry)
			}
			return m, nil
		}
	}
	// In repairStepProgress every key is ignored here; the App's busy
	// guard refuses them all until the completion message arrives.
	return m, nil
}

func (m repairModel) view() string {
	if m.entry == nil {
		return "  No entry selected.\n"
	}
	// Paths share the line with a label up to 12 cells wide, so the budget
	// keeps every line inside the window; the default covers tests that
	// render without a WindowSizeMsg.
	budget := m.width - 14
	if m.width <= 0 {
		budget = defaultRepairWidth
	}
	if budget < 20 {
		budget = 20
	}

	if m.step == repairStepProgress {
		// The relink is running: show a busy indication, not the read-only
		// preview — the preview's "nothing written yet" title and its
		// "enter to relink" hint are false while the relink is in flight.
		var b strings.Builder
		b.WriteString(styleTitle.Render("Repair — relinking") + "\n\n")
		b.WriteString("  ⏳ Relinking " + truncateTail(m.entry.Source, budget) + "…\n")
		b.WriteString("\n  " + styleHelp.Render("wait for the relink to finish — keys are refused until it completes"))
		return b.String()
	}

	p := m.plan

	var b strings.Builder
	b.WriteString(styleTitle.Render("Repair — read-only preview (nothing written yet)") + "\n\n")
	if p.MoveRecovery != nil {
		b.WriteString("  " + styleWarn.Render(p.MoveRecovery.Label()) + "\n")
		if p.MoveRecovery.OriginalPath != "" {
			b.WriteString("  " + styleKey.Render("Original: ") + truncateTail(p.MoveRecovery.OriginalPath, budget) + "\n")
		}
	}
	b.WriteString("  " + styleKey.Render("State:    ") + string(p.State) + "\n")
	b.WriteString("  " + styleKey.Render("Source:   ") + truncateTail(p.Source, budget) + "\n")
	b.WriteString("  " + styleKey.Render("External: ") + truncateTail(p.ExternalPath, budget) + "\n")
	if p.LinkTarget != "" {
		b.WriteString("  " + styleKey.Render("Link:     ") + truncateTail(p.LinkTarget, budget) + "\n")
	} else {
		b.WriteString("  " + styleKey.Render("Link:     ") + "not a symlink" + "\n")
	}
	disk := p.DiskName
	if disk == "" {
		disk = p.DiskUUID
	}
	state := "offline"
	if p.DiskMounted {
		state = "mounted"
	}
	b.WriteString("  " + styleKey.Render("Disk:     ") + disk + " — " + state + "\n")

	a, ok := recreateLinkAction(p)
	b.WriteString("\n")
	switch {
	case ok && a.Available:
		b.WriteString("  Would relink " + truncateTail(a.Paths[0], budget) + "\n")
		b.WriteString("             -> " + truncateTail(a.Paths[1], budget) + "\n")
		if a.Note != "" {
			b.WriteString("  " + styleHelp.Render(a.Note) + "\n")
		}
		b.WriteString("\n  " + styleHelp.Render("enter to relink • esc to cancel"))
	default:
		reason := "nothing to relink for this state"
		if ok && a.Reason != "" {
			reason = a.Reason
		}
		b.WriteString("  Recreate-link is not offered: " + reason + "\n")
		b.WriteString("\n  " + styleHelp.Render("nothing can be confirmed here • esc to go back"))
	}
	for _, w := range p.Warnings {
		// Warnings quote recorded and live paths, so they truncate like the
		// path lines instead of overflowing a narrow window.
		b.WriteString("\n  " + styleWarn.Render(truncateTail("! "+w, budget)))
	}
	return b.String()
}

// confirmRepairCmd runs the confirmed relink and reports its completion;
// the journal record is appended by the completion handler, only after
// this transaction has persisted.
func confirmRepairCmd(entry *registry.Entry) tea.Cmd {
	return func() tea.Msg {
		repaired, err := applyRepair(entry)
		msg := repairDoneMsg{err: err}
		if repaired != nil {
			msg.entryID = repaired.ID
			msg.source = repaired.Source
			msg.externalPath = repaired.ExternalPath
		}
		return msg
	}
}

// applyRepair relinks a tracked entry whose source symlink is broken or
// stale. The whole repair is one transaction — mover.Repair rewrites the
// entry's external path in place and the mutated registry is persisted
// under the same lock — and the classified refusal is evaluated fresh
// inside that transaction, so a preview that has gone stale (the entry
// healed, the disk went offline, a real file appeared at the source)
// cannot be acted on: healthy, offline and ambiguous entries are refused
// before anything is touched. mover.Repair itself leaves the prior link
// and all user bytes in place on failure.
func applyRepair(e *registry.Entry) (*registry.Entry, error) {
	var repaired *registry.Entry
	_, err := registry.Mutate(func(r *registry.Registry) error {
		cur := r.FindByID(e.ID)
		if cur == nil {
			return fmt.Errorf("entry no longer in registry: %s", e.Source)
		}
		vols, _ := listExternalVolumes()
		m := status.Evaluate(cur, vols)
		state := status.RepairStateOf(cur, m)
		if reason := status.RepairRefusal(state, m); reason != "" {
			return fmt.Errorf("repair refused: %s is %s (%s)", cur.Source, state, reason)
		}
		// Fresh volume identity: the mount point is resolved from the live
		// volume list inside the transaction, so a remounted disk relinks
		// under its current name.
		var mountPoint string
		for _, v := range vols {
			if v.UUID == cur.DiskUUID {
				mountPoint = v.MountPoint
				break
			}
		}
		if err := mover.Repair(cur, mountPoint); err != nil {
			return err
		}
		// Repair may re-point the entry at a remounted volume's path; capture
		// the entry as it stands after the transaction persisted so the
		// journal records the link's live destination.
		repaired = cur
		return nil
	})
	return repaired, err
}
