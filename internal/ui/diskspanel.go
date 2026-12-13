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
	table  table.Model
	vols   []disks.Volume
	reg    *registry.Registry
	height int
	width  int
}

func newDisksPanelModel(vols []disks.Volume, reg *registry.Registry) disksPanelModel {
	cols := []table.Column{
		{Title: "Name", Width: 18},
		{Title: "Mount", Width: 22},
		{Title: "Free", Width: 9},
		{Title: "Total", Width: 9},
		{Title: "Used%", Width: 6},
		{Title: "Entries", Width: 7},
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

	m := disksPanelModel{table: t, vols: vols, reg: reg}
	m.refresh()
	return m
}

func (m *disksPanelModel) resize(w, h int) {
	m.width = w
	m.height = h
	m.table.SetHeight(h - 4)
}

func (m *disksPanelModel) refresh() {
	rows := make([]table.Row, len(m.vols))
	for i, v := range m.vols {
		entries := 0
		if m.reg != nil {
			for _, e := range m.reg.Entries {
				if e.DiskUUID == v.UUID {
					entries++
				}
			}
		}
		usedPct := 0
		if v.TotalBytes > 0 {
			usedPct = int((v.TotalBytes - v.FreeBytes) * 100 / v.TotalBytes)
		}
		rows[i] = table.Row{
			v.Name,
			shortenVolPath(v.MountPoint),
			humanSize(v.FreeBytes),
			humanSize(v.TotalBytes),
			fmt.Sprintf("%d%%", usedPct),
			fmt.Sprintf("%d", entries),
		}
	}
	m.table.SetRows(rows)
}

func (m disksPanelModel) update(msg tea.Msg, app *App) (disksPanelModel, tea.Cmd) {
	var cmd tea.Cmd
	switch msg := msg.(type) {
	case tea.KeyMsg:
		switch {
		case key.Matches(msg, keys.Confirm):
			// set selected disk as default
			idx := m.table.Cursor()
			if idx < len(m.vols) && app.reg != nil {
				_, err := registry.Update(func(latest *registry.Registry) error {
					latest.DefaultDiskUUID = m.vols[idx].UUID
					return nil
				})
				if err != nil {
					app.errMsg = err.Error()
				} else {
					app.reloadRegistry()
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
	if len(m.vols) == 0 {
		b.WriteString("\n  No external disks mounted.\n")
		b.WriteString("\n  " + styleHelp.Render("esc to go back"))
		return b.String()
	}
	b.WriteString(m.table.View())
	b.WriteString("\n  " + styleHelp.Render("enter to set as default  •  esc to go back"))
	return b.String()
}
