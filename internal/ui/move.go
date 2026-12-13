package ui

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/charmbracelet/bubbles/key"
	"github.com/charmbracelet/bubbles/list"
	"github.com/charmbracelet/bubbles/progress"
	"github.com/charmbracelet/bubbles/spinner"
	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"

	"extmover/internal/disks"
	"extmover/internal/mover"
	"extmover/internal/registry"
)

type moveStep int

const (
	moveStepSource moveStep = iota
	moveStepDisk
	moveStepConfirm
	moveStepProgress
)

type diskItem struct{ vol disks.Volume }

func (d diskItem) Title() string {
	return fmt.Sprintf("%s  (%s free)", d.vol.Name, humanSize(d.vol.FreeBytes))
}
func (d diskItem) Description() string {
	return fmt.Sprintf("%s of %s total  —  %s", humanSize(d.vol.FreeBytes), humanSize(d.vol.TotalBytes), d.vol.MountPoint)
}
func (d diskItem) FilterValue() string { return d.vol.Name }

type moveModel struct {
	parent         context.Context
	ctx            context.Context
	cancel         context.CancelFunc
	reportProgress func(string)
	step           moveStep
	srcInput       textinput.Model
	diskList       list.Model
	vols           []disks.Volume
	selVol         *disks.Volume
	srcPath        string
	dstPath        string
	progress       progress.Model
	spinner        spinner.Model
	logs           []string
	err            string
	width          int
	height         int
}

func newMoveModel(vols []disks.Volume, reg *registry.Registry) moveModel {
	ti := textinput.New()
	ti.Placeholder = "/path/to/source  (drag a folder here)"
	ti.Focus()
	ti.Width = 60

	items := make([]list.Item, len(vols))
	for i, v := range vols {
		items[i] = diskItem{vol: v}
	}
	l := list.New(items, list.NewDefaultDelegate(), 60, 10)
	l.Title = "Select destination disk"
	l.SetShowHelp(false)

	sp := spinner.New()
	sp.Spinner = spinner.Dot

	pr := progress.New(progress.WithDefaultGradient())

	return moveModel{
		step:     moveStepSource,
		srcInput: ti,
		diskList: l,
		vols:     vols,
		spinner:  sp,
		progress: pr,
	}
}

func (m *moveModel) resize(w, h int) {
	m.width = w
	m.height = h
	m.srcInput.Width = w - 4
	m.diskList.SetSize(w-4, h-4)
}

func (m moveModel) update(msg tea.Msg) (moveModel, tea.Cmd) {
	var cmd tea.Cmd

	switch m.step {
	case moveStepSource:
		switch msg := msg.(type) {
		case tea.KeyMsg:
			if key.Matches(msg, keys.Confirm) {
				src := strings.TrimSpace(m.srcInput.Value())
				if src == "" {
					m.err = "path required"
					return m, nil
				}
				src = expandHome(src)
				abs, err := filepath.Abs(src)
				if err != nil {
					m.err = err.Error()
					return m, nil
				}
				fi, err := os.Lstat(abs)
				if err != nil {
					m.err = fmt.Sprintf("not found: %s", abs)
					return m, nil
				}
				if fi.Mode()&os.ModeSymlink != 0 {
					m.err = "already a symlink"
					return m, nil
				}
				m.srcPath = abs
				m.err = ""
				if len(m.vols) == 0 {
					m.err = "no external disks found"
					return m, nil
				}
				if len(m.vols) == 1 {
					v := m.vols[0]
					m.selVol = &v
					m.dstPath = defaultDest(m.srcPath, m.selVol.MountPoint)
					m.step = moveStepConfirm
					return m, nil
				}
				m.step = moveStepDisk
				return m, nil
			}
		}
		m.srcInput, cmd = m.srcInput.Update(msg)
		return m, cmd

	case moveStepDisk:
		switch msg := msg.(type) {
		case tea.KeyMsg:
			if key.Matches(msg, keys.Confirm) {
				if item, ok := m.diskList.SelectedItem().(diskItem); ok {
					v := item.vol
					m.selVol = &v
					m.dstPath = defaultDest(m.srcPath, m.selVol.MountPoint)
					m.step = moveStepConfirm
					return m, nil
				}
			}
		}
		m.diskList, cmd = m.diskList.Update(msg)
		return m, cmd

	case moveStepConfirm:
		if msg, ok := msg.(tea.KeyMsg); ok && key.Matches(msg, keys.Confirm) {
			m.step = moveStepProgress
			if m.parent == nil {
				m.parent = context.Background()
			}
			m.ctx, m.cancel = context.WithCancel(m.parent)
			m.logs = nil
			return m, tea.Batch(m.spinner.Tick, m.doMove())
		}

	case moveStepProgress:
		switch msg := msg.(type) {
		case spinner.TickMsg:
			m.spinner, cmd = m.spinner.Update(msg)
			return m, cmd
		case progressMsg:
			m.logs = append(m.logs, msg.line)
			if len(m.logs) > 5 {
				m.logs = m.logs[len(m.logs)-5:]
			}
			return m, nil
		}
	}
	return m, nil
}

func (m moveModel) doMove() tea.Cmd {
	return func() tea.Msg {
		entry, err := mover.MoveManaged(mover.MoveOptions{
			Context:     m.ctx,
			ProgressFn:  m.reportProgress,
			Source:      m.srcPath,
			Destination: m.dstPath,
			DiskUUID:    m.selVol.UUID,
			DiskName:    m.selVol.Name,
		})
		return moveCompleteMsg{entry: entry, err: err}
	}
}

func (m moveModel) view() string {
	var b strings.Builder
	b.WriteString(styleTitle.Render("Move to external disk") + "\n\n")

	switch m.step {
	case moveStepSource:
		b.WriteString("  Source path:\n")
		b.WriteString("  " + m.srcInput.View() + "\n")
		if m.err != "" {
			b.WriteString("\n  " + styleError.Render(m.err) + "\n")
		}
		b.WriteString("\n  " + styleHelp.Render("enter to confirm • esc to cancel"))

	case moveStepDisk:
		b.WriteString(m.diskList.View())

	case moveStepConfirm:
		b.WriteString("  " + styleKey.Render("Source:      ") + m.srcPath + "\n")
		b.WriteString("  " + styleKey.Render("Destination: ") + m.dstPath + "\n")
		b.WriteString("  " + styleKey.Render("Disk:        ") + m.selVol.Name + "\n")
		b.WriteString("\n  Original retained for recovery; this does not reclaim internal space.\n")
		b.WriteString("\n  " + styleHelp.Render("enter to move • esc to cancel"))

	case moveStepProgress:
		b.WriteString("  " + m.spinner.View() + " Moving… (esc to cancel)\n\n")
		for _, l := range m.logs {
			b.WriteString("  " + styleHelp.Render(l) + "\n")
		}
	}
	return b.String()
}

func defaultDest(src, mountPoint string) string {
	base := filepath.Base(src)
	return filepath.Join(mountPoint, "extmover", base)
}

func expandHome(p string) string {
	if strings.HasPrefix(p, "~/") {
		home, _ := os.UserHomeDir()
		return filepath.Join(home, p[2:])
	}
	return p
}
