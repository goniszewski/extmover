package ui

import (
	"strings"

	"github.com/charmbracelet/bubbles/key"
	"github.com/charmbracelet/bubbles/spinner"
	tea "github.com/charmbracelet/bubbletea"

	"extmover/internal/mover"
	"extmover/internal/registry"
)

type restoreStep int

const (
	restoreStepConfirm restoreStep = iota
	restoreStepProgress
)

// restoreOp performs the TUI's restore; a seam so tests can run a fake
// operation with nothing on disk.
var restoreOp = mover.Restore

type restoreModel struct {
	entry    *registry.Entry
	keepCopy bool
	step     restoreStep
	spinner  spinner.Model
	logs     []string
	// listen re-arms the running restore's progress stream, as in
	// moveModel.
	listen tea.Cmd
	err    string
}

func newRestoreModel(entry *registry.Entry) restoreModel {
	sp := spinner.New()
	sp.Spinner = spinner.Dot
	return restoreModel{entry: entry, spinner: sp}
}

func (m restoreModel) update(msg tea.Msg) (restoreModel, tea.Cmd) {
	var cmd tea.Cmd

	switch m.step {
	case restoreStepConfirm:
		if msg, ok := msg.(tea.KeyMsg); ok {
			switch {
			case key.Matches(msg, keys.Toggle):
				m.keepCopy = !m.keepCopy
			case key.Matches(msg, keys.Confirm):
				m.step = restoreStepProgress
				start := m.startRestore()
				return m, tea.Batch(m.spinner.Tick, start)
			}
		}

	case restoreStepProgress:
		switch msg := msg.(type) {
		case spinner.TickMsg:
			m.spinner, cmd = m.spinner.Update(msg)
			return m, cmd
		case progressMsg:
			m.logs = append(m.logs, msg.line)
			if len(m.logs) > 5 {
				m.logs = m.logs[len(m.logs)-5:]
			}
			return m, m.listen
		}
	}
	return m, nil
}

// startRestore launches the restore on a goroutine and returns the command
// that streams its progress lines to the UI, one per message, ending with
// the restoreCompleteMsg.
func (m *restoreModel) startRestore() tea.Cmd {
	entry, keep := m.entry, m.keepCopy
	var outcome mover.OperationOutcome
	m.listen = streamProgress(func(send func(string)) tea.Msg {
		err := restoreOp(mover.RestoreOptions{
			Entry:      entry,
			KeepCopy:   keep,
			ProgressFn: send,
			// Engine warnings (a retained external copy, a divergence
			// detected with --keep, a skipped cleanup) used to go only
			// to stderr — invisible under the alt screen. Render them
			// as progress lines instead.
			WarningFn: send,
			Outcome:   &outcome,
			// Untrack inside the engine's own registry transaction, before
			// the external copy is deleted, with swap rollback on failure —
			// the same atomicity the CLI gets. The completion message then
			// means the entry is already gone; the app only reloads its view.
			Untrack: true,
		})
		return restoreCompleteMsg{
			entryID:      entry.ID,
			source:       entry.Source,
			externalPath: entry.ExternalPath,
			// The outcome, not the request: drift or a failed removal
			// retains the copy even when keep was off.
			keptCopy: outcome.ExternalRetained,
			err:      err,
		}
	})
	return m.listen
}

func (m restoreModel) view() string {
	if m.entry == nil {
		return "  No entry selected.\n"
	}
	var b strings.Builder
	b.WriteString(styleTitle.Render("Restore from external disk") + "\n\n")

	switch m.step {
	case restoreStepConfirm:
		b.WriteString("  " + styleKey.Render("Source:   ") + m.entry.Source + "\n")
		b.WriteString("  " + styleKey.Render("External: ") + m.entry.ExternalPath + "\n")
		b.WriteString("  " + styleKey.Render("Disk:     ") + m.entry.DiskName + "\n\n")

		keepLabel := "no  (delete external copy)"
		if m.keepCopy {
			keepLabel = "yes (keep external copy)"
		}
		b.WriteString("  Keep external copy: " + styleAccent(keepLabel) + "\n")
		b.WriteString("  " + styleHelp.Render("space to toggle • enter to restore • esc to cancel"))

	case restoreStepProgress:
		b.WriteString("  " + m.spinner.View() + " Restoring…\n\n")
		for _, l := range m.logs {
			b.WriteString("  " + styleHelp.Render(l) + "\n")
		}
		if m.err != "" {
			b.WriteString("\n  " + styleError.Render(m.err))
		}
	}
	return b.String()
}

func styleAccent(s string) string {
	return lipglossAccent.Render(s)
}
