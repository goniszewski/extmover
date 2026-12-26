package ui

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/bubbles/key"
	"github.com/charmbracelet/bubbles/table"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"extmover/internal/disks"
	"extmover/internal/registry"
)

type disksPanelModel struct {
	table table.Model
	vols  []disks.Volume
	reg   *registry.Registry
	// rowUUIDs holds each table row's volume UUID, mounted rows first, then
	// registered-but-unmounted rows, so key actions can name the row under
	// the cursor. rowNames carries the matching display name for footer
	// feedback.
	rowUUIDs []string
	rowNames []string
	height   int
	width    int
}

func newDisksPanelModel(vols []disks.Volume, reg *registry.Registry) disksPanelModel {
	cols := []table.Column{
		{Title: "Name", Width: 18},
		{Title: "Mount", Width: 22},
		{Title: "Free", Width: 9},
		{Title: "Total", Width: 9},
		{Title: "Used%", Width: 6},
		{Title: "Entries", Width: 7},
		{Title: "Space", Width: 8},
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

	// height seeds the pre-resize default so callers that never send a
	// window-size message (tests, embedded views) still render full rows.
	m := disksPanelModel{table: t, vols: vols, reg: reg, height: 18}
	m.refresh()
	return m
}

func (m *disksPanelModel) resize(w, h int) {
	m.width = w
	m.height = h
	m.syncTableHeight()
}

// syncTableHeight keeps the whole frame inside the window: the table gives
// up one line per warning banner it sits next to. The altscreen renderer
// cannot scroll, so a frame grown past the terminal height wedges it.
func (m *disksPanelModel) syncTableHeight() {
	h := m.height - 4 - len(m.warningLines())
	if h < 1 {
		h = 1
	}
	m.table.SetHeight(h)
}

func (m *disksPanelModel) refresh() {
	seen := make(map[string]bool, len(m.vols))
	rows := make([]table.Row, 0, len(m.vols))
	m.rowUUIDs = make([]string, 0, len(m.vols))
	m.rowNames = make([]string, 0, len(m.vols))
	for _, v := range m.vols {
		entries := 0
		if m.reg != nil {
			for _, e := range m.reg.Entries {
				if e.DiskUUID == v.UUID {
					entries++
				}
			}
		}
		free, total, used := humanSize(v.FreeBytes), humanSize(v.TotalBytes), ""
		if v.TotalBytes > 0 {
			used = fmt.Sprintf("%d%%", int((v.TotalBytes-v.FreeBytes)*100/v.TotalBytes))
		} else {
			// no capacity reading (statfs failure): report unknown rather
			// than a bogus zero
			free, total, used = "unknown", "unknown", "—"
		}
		state := lowSpaceState(&v, m.reg)
		rows = append(rows, table.Row{
			v.Name,
			shortenVolPath(v.MountPoint),
			free,
			total,
			used,
			fmt.Sprintf("%d", entries),
			state.String(),
		})
		m.rowUUIDs = append(m.rowUUIDs, v.UUID)
		m.rowNames = append(m.rowNames, v.Name)
		seen[v.UUID] = true
	}
	// Registered destination volumes that are not mounted keep their place
	// in the panel with an unknown free-space reading — unknown, never zero.
	if m.reg != nil {
		for _, e := range m.reg.Entries {
			if e.DiskUUID == "" || seen[e.DiskUUID] {
				continue
			}
			seen[e.DiskUUID] = true
			entries := 0
			for _, other := range m.reg.Entries {
				if other.DiskUUID == e.DiskUUID {
					entries++
				}
			}
			name := e.DiskName
			if name == "" {
				name = shortenVolPath(e.DiskUUID)
			}
			rows = append(rows, table.Row{
				name,
				"not mounted",
				"unknown",
				"unknown",
				"—",
				fmt.Sprintf("%d", entries),
				disks.SpaceUnknown.String(),
			})
			m.rowUUIDs = append(m.rowUUIDs, e.DiskUUID)
			m.rowNames = append(m.rowNames, name)
		}
	}
	m.table.SetRows(rows)
	m.syncTableHeight()
}

// warningLines renders one compact line per mounted volume whose free space
// is below its low-space warning threshold. Disabled and unknown volumes
// never appear here.
func (m disksPanelModel) warningLines() []string {
	if m.reg == nil {
		return nil
	}
	var lines []string
	for _, v := range m.vols {
		t := m.reg.EffectiveLowSpace(v.UUID)
		if disks.ClassifySpace(&v, t.Bytes, t.Disabled) != disks.SpaceWarning {
			continue
		}
		lines = append(lines, fmt.Sprintf(
			"⚠ LOW SPACE  %s: %s free (threshold %s)",
			v.Name, humanSize(v.FreeBytes), humanSize(t.Bytes)))
	}
	return lines
}

func (m disksPanelModel) update(msg tea.Msg, app *App) (disksPanelModel, tea.Cmd) {
	var cmd tea.Cmd
	switch msg := msg.(type) {
	case tea.KeyMsg:
		switch {
		case key.Matches(msg, keys.Confirm):
			// Set the row under the cursor as the default disk. Rows
			// include registered-but-unmounted volumes after the mounted
			// ones, so the row is resolved through rowUUIDs (like the t
			// key) instead of indexed into m.vols: an unmounted row must
			// explain why nothing happened, not silently no-op.
			idx := m.table.Cursor()
			if idx < 0 || idx >= len(m.rowUUIDs) {
				return m, nil
			}
			name := m.rowNames[idx]
			if idx >= len(m.vols) {
				app.status = ""
				app.errMsg = fmt.Sprintf("%s is not mounted — mount the disk before setting it as the default", name)
				return m, nil
			}
			uuid := m.rowUUIDs[idx]
			reg, err := registry.Mutate(func(r *registry.Registry) error {
				r.DefaultDiskUUID = uuid
				return nil
			})
			if err != nil {
				app.status = ""
				app.errMsg = err.Error()
			} else {
				app.reg = reg
				m.reg = reg
				app.errMsg = ""
				app.status = fmt.Sprintf("Default disk set to %s", name)
			}
			return m, nil
		case key.Matches(msg, keys.ToggleWarn):
			// flip the low-space warning for the row under the cursor;
			// persisted atomically with the registry transaction
			if idx := m.table.Cursor(); idx < len(m.rowUUIDs) {
				uuid := m.rowUUIDs[idx]
				reg, err := registry.Mutate(func(r *registry.Registry) error {
					return r.ToggleLowSpace(uuid)
				})
				if err != nil {
					app.errMsg = err.Error()
				} else {
					app.reg = reg
					m.reg = reg
					m.refresh()
				}
			}
			return m, nil
		}
	case volsLoadedMsg:
		if msg.err == nil {
			m.vols = msg.vols
			m.refresh()
		}
	}
	m.table, cmd = m.table.Update(msg)
	return m, cmd
}

func (m disksPanelModel) view() string {
	var b strings.Builder
	b.WriteString("  External disks\n")
	if len(m.rowUUIDs) == 0 {
		b.WriteString("\n  No external disks mounted.\n")
		b.WriteString("\n  " + styleHelp.Render("esc to go back"))
		return b.String()
	}
	b.WriteString(m.table.View())
	for _, line := range m.warningLines() {
		b.WriteString("\n  " + styleWarn.Render(line))
	}
	b.WriteString("\n  " + styleHelp.Render("enter to set as default  •  t low-space warning  •  esc to go back"))
	return b.String()
}
