package ui

import (
	"fmt"
	"os"
	"strings"

	"github.com/charmbracelet/bubbles/key"
	"github.com/charmbracelet/bubbles/spinner"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"extmover/internal/disks"
	"extmover/internal/mover"
	"extmover/internal/registry"
	"extmover/internal/scanner"
)

type importStep int

const (
	importStepScan importStep = iota
	importStepSelect
	importStepDone
)

type scannedMsg struct {
	candidates []scanner.Candidate
	err        error
}

type importModel struct {
	step       importStep
	spinner    spinner.Model
	candidates []scanner.Candidate
	checked    []bool
	cursor     int
	vols       []disks.Volume
	height     int
	width      int
	err        string
}

func newImportModel(vols []disks.Volume, reg *registry.Registry) importModel {
	sp := spinner.New()
	sp.Spinner = spinner.Dot
	m := importModel{
		step:    importStepScan,
		spinner: sp,
		vols:    vols,
	}
	return m
}

func (m *importModel) resize(w, h int) {
	m.width = w
	m.height = h
}

// sourceWidth is the display width the checklist can spend on a path: the
// terminal width minus the "  [✓] " prefix and the " → disk" trailer,
// floored so a narrow terminal still shows a usable path.
func (m importModel) sourceWidth(disk string) int {
	budget := m.width - lipgloss.Width("  [✓] ") - lipgloss.Width(" → ") - lipgloss.Width(disk)
	if budget < 20 {
		budget = 20
	}
	return budget
}

func (m importModel) doScan() tea.Cmd {
	vols := m.vols
	return func() tea.Msg {
		home, _ := os.UserHomeDir()
		roots := []string{home, "/Applications"}
		// Load registry fresh for scan filtering
		reg, err := registry.Load()
		if err != nil {
			return scannedMsg{err: err}
		}
		candidates, err := scanner.Scan(roots, vols, reg)
		return scannedMsg{candidates: candidates, err: err}
	}
}

func (m importModel) update(msg tea.Msg) (importModel, tea.Cmd) {
	var cmd tea.Cmd

	switch m.step {
	case importStepScan:
		switch msg := msg.(type) {
		case spinner.TickMsg:
			m.spinner, cmd = m.spinner.Update(msg)
			return m, cmd
		case scannedMsg:
			if msg.err != nil {
				m.err = msg.err.Error()
				m.step = importStepSelect
				return m, nil
			}
			m.candidates = msg.candidates
			m.checked = make([]bool, len(m.candidates))
			m.step = importStepSelect
			return m, nil
		}
		m.spinner, cmd = m.spinner.Update(msg)
		return m, cmd

	case importStepSelect:
		if msg, ok := msg.(tea.KeyMsg); ok {
			switch {
			case key.Matches(msg, keys.Up):
				if m.cursor > 0 {
					m.cursor--
				}
			case key.Matches(msg, keys.Down):
				if m.cursor < len(m.candidates)-1 {
					m.cursor++
				}
			case key.Matches(msg, keys.Toggle):
				if m.cursor < len(m.checked) {
					m.checked[m.cursor] = !m.checked[m.cursor]
				}
			case key.Matches(msg, keys.Confirm):
				// Collect the checked candidates now; the size measurement
				// runs in the returned command, off the UI thread, so a
				// large external tree cannot stall the key handling.
				var selected []scanner.Candidate
				for i, c := range m.candidates {
					if m.checked[i] {
						selected = append(selected, c)
					}
				}
				return m, func() tea.Msg {
					entries := make([]*registry.Entry, 0, len(selected))
					for _, c := range selected {
						entries = append(entries, &registry.Entry{
							Source:       c.Source,
							ExternalPath: c.ExternalPath,
							DiskUUID:     c.DiskUUID,
							DiskName:     c.DiskName,
							Imported:     true,
							// The CLI import measures the external path's
							// logical size; the TUI must record the same
							// read model or imported entries show 0B.
							SizeBytes: mover.LogicalSize(c.ExternalPath),
						})
					}
					return importCompleteMsg{entries: entries}
				}
			}
		}
	}
	return m, nil
}

func (m importModel) view() string {
	var b strings.Builder
	b.WriteString(styleTitle.Render("Import existing symlinks") + "\n\n")

	switch m.step {
	case importStepScan:
		b.WriteString("  " + m.spinner.View() + " Scanning for symlinks pointing to external volumes…\n")

	case importStepSelect:
		if m.err != "" {
			b.WriteString("  " + styleError.Render(m.err) + "\n")
			return b.String()
		}
		if len(m.candidates) == 0 {
			b.WriteString("  No unregistered external symlinks found.\n")
			b.WriteString("\n  " + styleHelp.Render("esc to go back"))
			return b.String()
		}

		b.WriteString(fmt.Sprintf("  Found %d candidate(s). Select with space, confirm with enter.\n\n", len(m.candidates)))

		start := m.cursor - m.height/2 + 4
		if start < 0 {
			start = 0
		}
		end := start + m.height - 6
		if end > len(m.candidates) {
			end = len(m.candidates)
		}

		for i := start; i < end; i++ {
			c := m.candidates[i]
			prefix := "  [ ] "
			if m.checked[i] {
				prefix = "  [✓] "
			}
			line := prefix + shortenPath(c.Source, m.sourceWidth(c.DiskName)) + " → " + c.DiskName
			if i == m.cursor {
				b.WriteString(styleSelected.Render(line) + "\n")
			} else {
				b.WriteString(line + "\n")
			}
		}
		b.WriteString("\n  " + styleHelp.Render("↑/↓ navigate • space toggle • enter import selected • esc cancel"))
	}
	return b.String()
}
