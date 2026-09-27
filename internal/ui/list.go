package ui

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/key"
	"github.com/charmbracelet/bubbles/table"
	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"extmover/internal/disks"
	"extmover/internal/mover"
	"extmover/internal/registry"
	"extmover/internal/status"
)

type entryRow struct {
	entry  *registry.Entry
	status string
}

type listModel struct {
	table     table.Model
	filter    textinput.Model
	filtering bool
	rows      []entryRow
	allRows   []entryRow
}

func newListModel() listModel {
	cols := []table.Column{
		{Title: "Source", Width: 38},
		{Title: "Disk", Width: 14},
		{Title: "Size", Width: 8},
		{Title: "Age", Width: 10},
		{Title: "Status", Width: 8},
	}
	t := table.New(
		table.WithColumns(cols),
		table.WithFocused(true),
		table.WithHeight(10),
	)
	s := table.DefaultStyles()
	s.Header = s.Header.
		BorderStyle(lipgloss.NormalBorder()).
		BorderForeground(colorSurface).
		BorderBottom(true).
		Bold(true).
		Foreground(colorAccent)
	s.Selected = s.Selected.
		Foreground(colorText).
		Background(colorSurface).
		Bold(false)
	t.SetStyles(s)

	fi := textinput.New()
	fi.Placeholder = "filter…"

	return listModel{table: t, filter: fi}
}

func (m *listModel) resize(w, h int) {
	m.table.SetHeight(h)
	// fixed widths take 40; the bubbles table pads each cell one space per
	// side, adding 2 per column (5 columns = 10), so the table only fits
	// when the source column gets w-50. The floor keeps the path column
	// alive below the 70-cell minimum (width <= 0 hides a column).
	srcWidth := w - 50
	if srcWidth < 20 {
		srcWidth = 20
	}
	cols := m.table.Columns()
	if len(cols) > 0 {
		cols[0].Width = srcWidth
		m.table.SetColumns(cols)
	}
}

func (m *listModel) setEntries(reg *registry.Registry, vols []disks.Volume) {
	m.allRows = make([]entryRow, 0, len(reg.Entries))
	for _, e := range reg.Entries {
		status := entryStatus(e, vols)
		m.allRows = append(m.allRows, entryRow{entry: e, status: status})
	}
	m.applyFilter()
}

// entryStatus maps the shared classifier's verdict to the TUI's Status
// column. Every label fits the column's 8 cells and has a styleStatus
// entry (see tuiStatusLabel), so a state can never render unstyled.
func entryStatus(e *registry.Entry, vols []disks.Volume) string {
	m := status.Evaluate(e, vols)
	if m.Status == status.StatusOK && e.Imported {
		return "IMPORT"
	}
	return tuiStatusLabel(m.Status)
}

// tuiStatusLabel is the TUI's one mapping from the shared classifier's
// states to column labels: OK (fits, 2 cells), OFFLINE (7), BAD LINK (8),
// NO COPY (7), BROKEN (6).
func tuiStatusLabel(s status.Status) string {
	switch s {
	case status.StatusOK:
		return "OK"
	case status.StatusOffline:
		return "OFFLINE"
	case status.StatusBrokenSymlink:
		return "BAD LINK"
	case status.StatusBrokenExterna:
		return "NO COPY"
	case status.StatusBrokenBoth:
		return "BROKEN"
	default:
		return "BROKEN"
	}
}

func (m *listModel) applyFilter() {
	q := strings.ToLower(m.filter.Value())
	m.rows = m.allRows[:0:len(m.allRows)]
	if q == "" {
		m.rows = m.allRows
	} else {
		m.rows = make([]entryRow, 0)
		for _, r := range m.allRows {
			if strings.Contains(strings.ToLower(r.entry.Source), q) ||
				strings.Contains(strings.ToLower(r.entry.DiskName), q) {
				m.rows = append(m.rows, r)
			}
		}
	}
	tableRows := make([]table.Row, len(m.rows))
	for i, r := range m.rows {
		tableRows[i] = entryToRow(r)
	}
	m.table.SetRows(tableRows)
}

func entryToRow(r entryRow) table.Row {
	src := shortenPath(r.entry.Source)
	size := humanSize(r.entry.SizeBytes)
	age := humanAge(r.entry.MovedAt)
	disk := r.entry.DiskName
	if disk == "" {
		disk = "-"
	}
	return table.Row{src, disk, size, age, r.status}
}

func (m listModel) selectedEntry() *registry.Entry {
	sel := m.table.SelectedRow()
	if sel == nil {
		return nil
	}
	idx := m.table.Cursor()
	if idx >= len(m.rows) {
		return nil
	}
	return m.rows[idx].entry
}

func (m listModel) update(msg tea.Msg) (listModel, tea.Cmd) {
	var cmd tea.Cmd

	if m.filtering {
		switch msg := msg.(type) {
		case tea.KeyMsg:
			switch msg.String() {
			case "esc", "enter":
				m.filtering = false
				m.filter.Blur()
				m.applyFilter()
				return m, nil
			}
		}
		m.filter, cmd = m.filter.Update(msg)
		m.applyFilter()
		return m, cmd
	}

	switch msg := msg.(type) {
	case tea.KeyMsg:
		switch {
		case key.Matches(msg, keys.Filter):
			m.filtering = true
			m.filter.Focus()
			return m, textinput.Blink
		case key.Matches(msg, keys.Move):
			return m, switchTo(screenMove)
		case key.Matches(msg, keys.Disks):
			return m, switchTo(screenDisks)
		case key.Matches(msg, keys.Import):
			return m, switchTo(screenImport)
		case key.Matches(msg, keys.Help):
			return m, switchTo(screenHelp)
		case key.Matches(msg, keys.Restore):
			if e := m.selectedEntry(); e != nil {
				entry := e
				return m, func() tea.Msg { return startRestoreMsg{entry: entry} }
			}
		case key.Matches(msg, keys.Repair):
			if e := m.selectedEntry(); e != nil {
				entry := e
				return m, func() tea.Msg {
					repaired, err := doRepair(entry)
					msg := repairDoneMsg{err: err}
					if repaired != nil {
						msg.entryID = repaired.ID
						msg.source = repaired.Source
						msg.externalPath = repaired.ExternalPath
					}
					return msg
				}
			}
		case key.Matches(msg, keys.RevealSource):
			return m, runActionCmd(actRevealSource, m.selectedEntry())
		case key.Matches(msg, keys.RevealDest):
			return m, runActionCmd(actRevealDest, m.selectedEntry())
		case key.Matches(msg, keys.OpenDest):
			return m, runActionCmd(actOpenDest, m.selectedEntry())
		case key.Matches(msg, keys.CopySource):
			return m, runActionCmd(actCopySource, m.selectedEntry())
		case key.Matches(msg, keys.CopyDest):
			return m, runActionCmd(actCopyDest, m.selectedEntry())
		case key.Matches(msg, keys.OpenVolume):
			return m, runActionCmd(actOpenVolume, m.selectedEntry())
		}
	}

	m.table, cmd = m.table.Update(msg)
	return m, cmd
}

func (m listModel) view() string {
	count := fmt.Sprintf("  %d entries", len(m.rows))
	if m.filtering {
		count = "  filter: " + m.filter.View()
	}
	if len(m.allRows) == 0 {
		return count + "\n\n  No entries yet. Press m to move a file to external disk.\n"
	}
	return count + "\n" + m.table.View()
}

// ---- helpers ----

func shortenPath(p string) string {
	home, _ := os.UserHomeDir()
	if strings.HasPrefix(p, home) {
		p = "~" + p[len(home):]
	}
	if len(p) > 38 {
		p = "…" + p[len(p)-37:]
	}
	return p
}

func humanSize(b int64) string {
	const unit = 1024
	if b < unit {
		return fmt.Sprintf("%dB", b)
	}
	div, exp := int64(unit), 0
	for n := b / unit; n >= unit; n /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f%cB", float64(b)/float64(div), "KMGTPE"[exp])
}

func humanAge(t time.Time) string {
	if t.IsZero() {
		return "-"
	}
	d := time.Since(t)
	switch {
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		return fmt.Sprintf("%dm ago", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("%dh ago", int(d.Hours()))
	case d < 30*24*time.Hour:
		return fmt.Sprintf("%dd ago", int(d.Hours()/24))
	default:
		return t.Format("2006-01-02")
	}
}

func doRepair(e *registry.Entry) (*registry.Entry, error) {
	// The whole repair is one transaction: mover.Repair rewrites the entry's
	// external path in place and the mutated registry is persisted under the
	// same lock, so a concurrent writer cannot undo the repair.
	var repaired *registry.Entry
	_, err := registry.Mutate(func(r *registry.Registry) error {
		cur := r.FindByID(e.ID)
		if cur == nil {
			return fmt.Errorf("entry no longer in registry: %s", e.Source)
		}
		vols, _ := disks.ListExternal()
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

func shortenVolPath(p string) string {
	parts := strings.Split(p, string(filepath.Separator))
	if len(parts) > 4 {
		return "…/" + strings.Join(parts[len(parts)-2:], "/")
	}
	return p
}
