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
	// listen re-arms the running move's progress stream; update returns it
	// after every progressMsg until the stream yields the completion
	// message.
	listen tea.Cmd
	err    string
	width  int
	height int
}

// movePlanMsg delivers the confirm-step preflight result. It is consumed by
// the move screen only; it never triggers a move.
type movePlanMsg struct{ plan mover.Plan }

// progressQueue bounds how many progress messages may wait for the UI while
// it renders; a producer outrunning the UI merely blocks briefly instead of
// dropping lines.
const progressQueue = 64

// moveOp performs the TUI's move; a seam so tests can run a fake operation
// with nothing on disk.
var moveOp = mover.Move

// streamProgress runs op on its own goroutine. op receives send and uses it
// to emit the operation's progress lines; op's return value is the
// completion message. Lines and the completion message travel one FIFO
// channel that the returned command reads one message at a time; update
// re-arms the command after every progressMsg (the models keep it in their
// listen field), so every line is delivered before the completion message,
// and the completion message is delivered exactly once.
func streamProgress(op func(send func(string)) tea.Msg) tea.Cmd {
	msgs := make(chan tea.Msg, progressQueue)
	go func() {
		defer close(msgs)
		msgs <- op(func(line string) { msgs <- progressMsg{line: line} })
	}()
	return func() tea.Msg {
		msg, ok := <-msgs
		if !ok {
			return nil
		}
		return msg
	}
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

	// Pre-select the registry's default disk when it is mounted and present
	// in the list, matching the CLI's selectMoveVolume: the default wins
	// over the first mounted volume. A default that is not mounted (or no
	// default at all) leaves the cursor at the first volume.
	if reg != nil && reg.DefaultDiskUUID != "" {
		for i, v := range vols {
			if v.UUID == reg.DefaultDiskUUID {
				l.Select(i)
				break
			}
		}
	}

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
			// The confirm step is a gate, not a formality: an inadmissible
			// preflight refuses the move here, naming the failed checks,
			// instead of failing later inside mover.Move.
			if m.plan == nil {
				m.err = "preflight check still running — try again in a moment"
				return m, nil
			}
			if !m.plan.Admissible {
				text := "move refused by preflight: " + failedChecksSummary(m.plan)
				m.err = text
				return m, func() tea.Msg { return noticeMsg{text: text, isErr: true} }
			}
			m.err = ""
			m.step = moveStepProgress
			m.logs = nil
			start := m.startMove()
			return m, tea.Batch(m.spinner.Tick, start)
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
			return m, m.listen
		}
	}
	return m, nil
}

// startMove launches the move on a goroutine and returns the command that
// streams its progress lines to the UI, one per message, ending with the
// moveCompleteMsg.
func (m *moveModel) startMove() tea.Cmd {
	src, dst := m.srcPath, m.dstPath
	vol := *m.selVol
	m.listen = streamProgress(func(send func(string)) tea.Msg {
		entry, err := moveOp(mover.MoveOptions{
			Source:      src,
			Destination: dst,
			DiskUUID:    vol.UUID,
			DiskName:    vol.Name,
			ProgressFn:  send,
		})
		return moveCompleteMsg{entry: entry, err: err}
	})
	return m.listen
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
		disk := "?"
		if m.selVol != nil {
			disk = m.selVol.Name
		}
		b.WriteString("  " + styleKey.Render("Disk:        ") + disk + "\n")
		if m.plan != nil && !m.plan.Admissible {
			// Name every failed check: the confirm step must show why the
			// move cannot start, not hide the refusal behind a low-space
			// warning and fail later inside mover.Move.
			b.WriteString("\n  " + styleError.Render("Preflight refused this move:") + "\n")
			failed := 0
			for _, c := range m.plan.Checks {
				if c.OK {
					continue
				}
				failed++
				line := "✗ " + c.Name
				if c.Detail != "" {
					line += " — " + c.Detail
				}
				b.WriteString("  " + styleError.Render(line) + "\n")
			}
			if failed == 0 {
				b.WriteString("  " + styleError.Render("✗ the plan is not admissible") + "\n")
			}
			b.WriteString("\n  " + styleHelp.Render("the move cannot start until these checks pass • esc to go back"))
		} else {
			if m.err != "" {
				b.WriteString("\n  " + styleError.Render(m.err) + "\n")
			}
			if line, warn := moveLowSpaceWarning(m.plan, m.selVol, m.reg); warn {
				b.WriteString("\n  " + styleWarn.Render(line) + "\n")
				b.WriteString("\n  " + styleHelp.Render("enter to move anyway • esc to cancel"))
			} else {
				b.WriteString("\n  " + styleHelp.Render("enter to move • esc to cancel"))
			}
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

// failedChecksSummary names the failed preflight checks in one footer
// line, for the refusal notice an inadmissible plan produces.
func failedChecksSummary(p *mover.Plan) string {
	var failed []string
	for _, c := range p.Checks {
		if !c.OK {
			failed = append(failed, c.Name)
		}
	}
	if len(failed) == 0 {
		return "the plan is not admissible"
	}
	return strings.Join(failed, ", ")
}

func expandHome(p string) string {
	if strings.HasPrefix(p, "~/") {
		home, _ := os.UserHomeDir()
		return filepath.Join(home, p[2:])
	}
	return p
}
