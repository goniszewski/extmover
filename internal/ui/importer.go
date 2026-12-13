package ui

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/charmbracelet/bubbles/key"
	"github.com/charmbracelet/bubbles/spinner"
	tea "github.com/charmbracelet/bubbletea"

	"extmover/internal/disks"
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

func (m importModel) update(msg tea.Msg, reg *registry.Registry) (importModel, tea.Cmd) {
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
				selected := make([]scanner.Candidate, 0)
				for i, c := range m.candidates {
					if m.checked[i] {
						selected = append(selected, c)
					}
				}
				return m, func() tea.Msg {
					count := 0
					_, err := registry.Update(func(latest *registry.Registry) error {
						for _, c := range selected {
							if latest.FindBySource(c.Source) != nil {
								continue
							}
							target, err := os.Readlink(c.Source)
							if err != nil {
								return fmt.Errorf("candidate %q changed since scanning; retry import", c.Source)
							}
							if !filepath.IsAbs(target) {
								target = filepath.Join(filepath.Dir(c.Source), target)
							}
							if filepath.Clean(target) != c.ExternalPath {
								return fmt.Errorf("candidate %q changed target since scanning; retry import", c.Source)
							}
							latest.Add(&registry.Entry{Source: c.Source, ExternalPath: c.ExternalPath,
								DiskUUID: c.DiskUUID, DiskName: c.DiskName, Imported: true})
							count++
						}
						return nil
					})
					return importCompleteMsg{count: count, err: err}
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
			line := prefix + shortenPath(c.Source) + " → " + c.DiskName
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
