package ui

import (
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
	step     moveStep
	srcInput textinput.Model
	diskList list.Model
	vols     []disks.Volume
	reg      *registry.Registry
	selVol   *disks.Volume
	srcPath  string
	dstPath  string
	// plan carries the side-effect-free preflight computed while the user
	// sits on the confirm step, so a low-space warning can be shown before
	// the move starts; planPending marks a check still running.
	plan        *mover.Plan
	planPending bool
	progress    progress.Model
	spinner     spinner.Model
	logs        []string
	err         string
	width       int
	height      int
}

// movePlanMsg delivers the confirm-step preflight result. It is consumed by
// the move screen only; it never triggers a move.
type movePlanMsg struct{ plan mover.Plan }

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
		reg:      reg,
		spinner:  sp,
		progress: pr,
	}
}

// confirmMove switches to the confirm step and kicks off the side-effect-
// free preflight so the low-space warning is ready before the user commits.
func (m *moveModel) confirmMove() tea.Cmd {
	m.step = moveStepConfirm
	m.plan = nil
	m.planPending = true
	return m.doPlanCheck()
}

// doPlanCheck runs mover.PlanMove off the UI thread. PlanMove never writes
// anything; only its projected free space is displayed.
func (m moveModel) doPlanCheck() tea.Cmd {
	vol, src, dst := m.selVol, m.srcPath, m.dstPath
	return func() tea.Msg {
		if vol == nil {
			return movePlanMsg{plan: mover.Plan{}}
		}
		return movePlanMsg{plan: mover.PlanMove(mover.PlanOptions{
			Source:      src,
			Destination: dst,
			Volume:      *vol,
		})}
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

	if planMsg, ok := msg.(movePlanMsg); ok {
		p := planMsg.plan
		m.plan = &p
		m.planPending = false
		return m, nil
	}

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
					return m, m.confirmMove()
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
					return m, m.confirmMove()
				}
			}
		}
		m.diskList, cmd = m.diskList.Update(msg)
		return m, cmd

	case moveStepConfirm:
		if msg, ok := msg.(tea.KeyMsg); ok && key.Matches(msg, keys.Confirm) {
			m.step = moveStepProgress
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
		var lines []string
		entry, err := mover.Move(mover.MoveOptions{
			Source:      m.srcPath,
			Destination: m.dstPath,
			DiskUUID:    m.selVol.UUID,
			DiskName:    m.selVol.Name,
			ProgressFn: func(line string) {
				lines = append(lines, line)
			},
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
		if line, warn := moveLowSpaceWarning(m.plan, m.selVol, m.reg); warn {
			b.WriteString("\n  " + styleWarn.Render(line) + "\n")
			b.WriteString("\n  " + styleHelp.Render("enter to move anyway • esc to cancel"))
		} else {
			b.WriteString("\n  " + styleHelp.Render("enter to move • esc to cancel"))
		}

	case moveStepProgress:
		b.WriteString("  " + m.spinner.View() + " Moving…\n\n")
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
