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

type restoreModel struct {
	entry    *registry.Entry
	keepCopy bool
	step     restoreStep
	spinner  spinner.Model
	logs     []string
	err      string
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
				return m, tea.Batch(m.spinner.Tick, m.doRestore())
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
		}
	}
	return m, nil
}

func (m restoreModel) doRestore() tea.Cmd {
	entryID := m.entry.ID
	source := m.entry.Source
	externalPath := m.entry.ExternalPath
	return func() tea.Msg {
		err := mover.Restore(mover.RestoreOptions{
			Entry:    m.entry,
			KeepCopy: m.keepCopy,
			ProgressFn: func(line string) {
				// fire-and-forget; main loop picks up via progressMsg if needed
			},
		})
		return restoreCompleteMsg{entryID: entryID, source: source, externalPath: externalPath, err: err}
	}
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
