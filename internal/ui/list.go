package ui

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/charmbracelet/bubbles/key"
	"github.com/charmbracelet/bubbles/table"
	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"extmover/internal/disks"
	"extmover/internal/registry"
	"extmover/internal/status"
)

type entryRow struct {
	entry    *registry.Entry
	status   string
	recovery *status.MoveRecovery
	// restoreSafe is the live classification's RestoreSafe flag, threaded
	// into the row so the restore key can be gated on exactly the entries
	// the CLI would refuse; restoreRefusal explains the refusal in one
	// footer line when the flag is false.
	restoreSafe    bool
	restoreRefusal string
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
	// Rows render truncated to the source column's width, so they must
	// re-render when the column moves; otherwise a resize leaves stale
	// truncation behind, or hides path the wider column now fits.
	m.applyFilter()
}

func (m *listModel) setEntries(reg *registry.Registry, vols []disks.Volume) {
	m.allRows = make([]entryRow, 0, len(reg.Entries))
	for _, e := range reg.Entries {
		live := status.Evaluate(e, vols)
		row := entryRow{
			entry:       e,
			status:      entryStatus(live),
			recovery:    live.MoveRecovery,
			restoreSafe: live.RestoreSafe,
		}
		if !live.RestoreSafe {
			row.restoreRefusal = restoreRefusalReason(live)
		}
		m.allRows = append(m.allRows, row)
	}
	m.applyFilter()
}

// restoreRefusalReason explains, in one footer line, why the live
// classification refuses restore for an entry — the same refusal
// mover.Restore would raise at runtime, surfaced when the key is pressed
// instead of after a confirm screen and a progress run. Reasons the read
// model itself computed (operation-marker residue, volume-root external
// path) are surfaced verbatim; the rest are derived here from the same
// fields the classification used.
func restoreRefusalReason(m status.Entry) string {
	if m.RestoreRefusal != "" {
		return m.RestoreRefusal
	}
	if m.MoveRecovery != nil {
		return "restore disabled: " + m.MoveRecovery.Label()
	}
	if m.SourceKind != "symlink" {
		if m.SourceKind == "missing" {
			return "restore disabled: the source path is missing"
		}
		return fmt.Sprintf("restore disabled: source holds a real %s, not the move's symlink", m.SourceKind)
	}
	if filepath.Clean(m.ReadTarget) != filepath.Clean(m.ExternalPath) {
		return "restore disabled: link points at " + m.ReadTarget +
			", not the recorded external path — press f to repair it first"
	}
	switch m.Status {
	case status.StatusOffline:
		return "restore disabled: the recorded disk is not mounted"
	case status.StatusBrokenExterna:
		return "restore disabled: the external copy is missing at " + m.ExternalPath
	case status.StatusBrokenBoth:
		return "restore disabled: link and external copy are both unusable — press f to inspect the repair plan"
	}
	return "restore disabled: the entry failed the live restore-safety check"
}

// entryStatus maps the shared classifier's verdict to the TUI's Status
// column. Every label fits the column's 8 cells and has a styleStatus
// entry (see tuiStatusLabel), so a state can never render unstyled.
func entryStatus(m status.Entry) string {
	if m.MoveRecovery != nil {
		return "RECOVERY"
	}
	if m.Status == status.StatusOK && m.Imported {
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
	keep := m.selectedEntryID()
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
	srcWidth := 0
	if cols := m.table.Columns(); len(cols) > 0 {
		srcWidth = cols[0].Width
	}
	tableRows := make([]table.Row, len(m.rows))
	for i, r := range m.rows {
		tableRows[i] = entryToRow(r, srcWidth)
	}
	m.table.SetRows(tableRows)
	m.restoreCursor(keep)
}

func entryToRow(r entryRow, srcWidth int) table.Row {
	src := shortenPath(r.entry.Source, srcWidth)
	size := humanSize(r.entry.SizeBytes)
	age := humanAge(r.entry.MovedAt)
	disk := r.entry.DiskName
	if disk == "" {
		disk = "-"
	}
	return table.Row{src, disk, size, age, r.status}
}

func (m listModel) selectedEntry() *registry.Entry {
	if row := m.selectedRow(); row != nil {
		return row.entry
	}
	return nil
}

// selectedRow returns the row under the table cursor, nil when the cursor
// is out of range or the list is empty.
func (m listModel) selectedRow() *entryRow {
	idx := m.table.Cursor()
	if idx < 0 || idx >= len(m.rows) {
		return nil
	}
	return &m.rows[idx]
}

// selectedEntryID is the identity of the row under the cursor, used to
// keep the selection anchored across refreshes and filter changes.
func (m listModel) selectedEntryID() string {
	if e := m.selectedEntry(); e != nil {
		return e.ID
	}
	return ""
}

// restoreCursor puts the cursor back on a real row after the rows change:
// bubbles' SetRows leaves the cursor index untouched, so without this a
// shrunk list highlights nothing and r/f silently do nothing. When the
// previously selected entry is still listed, the cursor follows it to its
// new position; otherwise it clamps to the last row, and an empty list
// leaves the cursor unset like bubbles' own out-of-range state.
func (m *listModel) restoreCursor(entryID string) {
	if entryID != "" {
		for i, r := range m.rows {
			if r.entry != nil && r.entry.ID == entryID {
				m.table.SetCursor(i)
				return
			}
		}
	}
	m.table.SetCursor(min(m.table.Cursor(), len(m.rows)-1))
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
			// Gate restore on the row's live RestoreSafe classification so
			// an entry the engine would refuse on any cheaply-knowable
			// precondition — link identity, reachability, operation-marker
			// residue, volume-root external path — never reaches a confirm
			// screen and a progress run. Content drift against the stored
			// manifest is only knowable by hashing the external tree, so
			// the engine re-validates it at runtime after the copy; that
			// refusal surfaces honestly in the progress run.
			if row := m.selectedRow(); row != nil && row.entry != nil {
				if !row.restoreSafe {
					why := row.restoreRefusal
					return m, func() tea.Msg { return noticeMsg{text: why, isErr: true} }
				}
				entry := row.entry
				return m, func() tea.Msg { return startRestoreMsg{entry: entry} }
			}
		case key.Matches(msg, keys.Repair):
			if e := m.selectedEntry(); e != nil {
				entry := e
				// f opens the read-only repair preview; only an explicit
				// confirm on that screen relinks (see repair.go).
				return m, repairPreviewCmd(entry)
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
	message := ""
	if i := m.table.Cursor(); !m.filtering && i >= 0 && i < len(m.rows) {
		if r := m.rows[i].recovery; r != nil {
			message = "  " + styleWarn.Render(r.Label()) + " · f for paths\n"
		}
	}
	return count + "\n" + message + m.table.View()
}

// ---- helpers ----

// shortenPath renders p for one table cell of the given display width: the
// home directory collapses to ~ only at a path boundary (so /Users/robertX
// is never abbreviated), and an over-wide path keeps its tail — the
// filename — behind an ellipsis, cut between runes.
func shortenPath(p string, width int) string {
	home, _ := os.UserHomeDir()
	if home != "" && (p == home || strings.HasPrefix(p, home+"/")) {
		p = "~" + p[len(home):]
	}
	return truncateTail(p, width)
}

// truncateTail keeps the last width display cells of s, prefixing an
// ellipsis when anything was dropped. Widths are display cells, not bytes:
// lipgloss.Width counts what a terminal spends on each rune, so the cut
// always lands between runes and multi-byte or wide runes never split.
func truncateTail(s string, width int) string {
	if width <= 0 {
		return ""
	}
	if lipgloss.Width(s) <= width {
		return s
	}
	const ellipsis = "…"
	budget := width - lipgloss.Width(ellipsis)
	cells, cut := 0, len(s)
	for cut > 0 {
		r, size := utf8.DecodeLastRuneInString(s[:cut])
		w := lipgloss.Width(string(r))
		if cells+w > budget {
			break
		}
		cells += w
		cut -= size
	}
	return ellipsis + s[cut:]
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

func shortenVolPath(p string) string {
	parts := strings.Split(p, string(filepath.Separator))
	if len(parts) > 4 {
		return "…/" + strings.Join(parts[len(parts)-2:], "/")
	}
	return p
}
