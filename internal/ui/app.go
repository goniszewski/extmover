package ui

import (
	"context"
	"fmt"
	"time"

	"github.com/charmbracelet/bubbles/key"
	tea "github.com/charmbracelet/bubbletea"

	"extmover/internal/disks"
	"extmover/internal/registry"
)

type screen int

const (
	screenList screen = iota
	screenMove
	screenRestore
	screenImport
	screenDisks
	screenHelp
)

// ---- messages ----

type regLoadedMsg struct {
	reg *registry.Registry
	err error
}
type volsLoadedMsg struct {
	vols []disks.Volume
	err  error
}
type moveCompleteMsg struct {
	entry *registry.Entry
	err   error
}
type restoreCompleteMsg struct {
	entryID string
	err     error
}
type importCompleteMsg struct {
	count int
	err   error
}
type switchScreenMsg struct{ s screen }
type startRestoreMsg struct{ entry *registry.Entry }
type repairDoneMsg struct{ err error }
type progressMsg struct{ line string }
type refreshVolsMsg struct{}

func switchTo(s screen) tea.Cmd {
	return func() tea.Msg { return switchScreenMsg{s: s} }
}

// ---- App (root model) ----

type App struct {
	screen  screen
	reg     *registry.Registry
	vols    []disks.Volume
	width   int
	height  int
	status  string
	errMsg  string
	loading bool
	ctx     context.Context
	send    func(tea.Msg)

	list    listModel
	moveW   moveModel
	restore restoreModel
	importW importModel
	disksP  disksPanelModel
}

func NewApp() *App {
	return &App{
		screen:  screenList,
		loading: true,
		list:    newListModel(),
	}
}

// Connect gives in-flight commands a cancellable lifetime and a progress sink.
func (a *App) Connect(ctx context.Context, send func(tea.Msg)) {
	a.ctx, a.send = ctx, send
}

func (a *App) progressSink() func(string) {
	send := a.send
	if send == nil {
		return nil
	}
	var last time.Time
	return func(line string) {
		if time.Since(last) >= 80*time.Millisecond {
			last = time.Now()
			send(progressMsg{line: line})
		}
	}
}

func (a *App) Init() tea.Cmd {
	return tea.Batch(
		func() tea.Msg {
			r, err := registry.Load()
			return regLoadedMsg{reg: r, err: err}
		},
		func() tea.Msg {
			vols, err := disks.ListExternal()
			return volsLoadedMsg{vols: vols, err: err}
		},
	)
}

func (a *App) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	var cmd tea.Cmd

	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		a.width = msg.Width
		a.height = msg.Height
		inner := msg.Height - 4
		a.list.resize(msg.Width, inner)
		switch a.screen {
		case screenMove:
			a.moveW.resize(msg.Width, inner)
		case screenImport:
			a.importW.resize(msg.Width, inner)
		case screenDisks:
			a.disksP.resize(msg.Width, inner)
		}
		return a, nil

	case regLoadedMsg:
		if msg.err != nil {
			a.errMsg = msg.err.Error()
		} else {
			a.reg = msg.reg
			a.list.setEntries(a.reg, a.vols)
		}
		a.loading = a.vols == nil
		return a, nil

	case volsLoadedMsg:
		if msg.err == nil {
			a.vols = msg.vols
			if a.reg != nil {
				a.list.setEntries(a.reg, a.vols)
			}
		}
		a.loading = a.reg == nil
		return a, nil

	case refreshVolsMsg:
		return a, func() tea.Msg {
			vols, err := disks.ListExternal()
			return volsLoadedMsg{vols: vols, err: err}
		}

	case moveCompleteMsg:
		if a.moveW.cancel != nil {
			a.moveW.cancel()
		}
		a.screen = screenList
		if msg.err != nil {
			a.errMsg = msg.err.Error()
		} else if msg.entry != nil {
			a.reloadRegistry()
			a.status = fmt.Sprintf("Moved; original retained at %s", msg.entry.RecoveryPath)
		}
		return a, nil

	case restoreCompleteMsg:
		if a.restore.cancel != nil {
			a.restore.cancel()
		}
		a.screen = screenList
		if msg.err != nil {
			a.errMsg = msg.err.Error()
		} else {
			a.reloadRegistry()
			a.status = "Restored; external copy retained"
		}
		return a, nil

	case importCompleteMsg:
		a.screen = screenList
		if msg.err != nil {
			a.errMsg = msg.err.Error()
		} else {
			a.reloadRegistry()
			a.list.setEntries(a.reg, a.vols)
			a.status = fmt.Sprintf("Imported %d entries", msg.count)
		}
		return a, nil

	case startRestoreMsg:
		a.restore = newRestoreModel(msg.entry)
		a.restore.parent, a.restore.progress = a.ctx, a.progressSink()
		a.screen = screenRestore
		a.errMsg = ""
		a.status = ""
		return a, nil

	case repairDoneMsg:
		if msg.err != nil {
			a.errMsg = msg.err.Error()
		} else {
			a.reloadRegistry()
			a.status = "Repaired"
		}
		return a, nil

	case switchScreenMsg:
		a.errMsg = ""
		a.status = ""
		a.screen = msg.s
		var extraCmd tea.Cmd
		if msg.s == screenMove {
			a.moveW = newMoveModel(a.vols, a.reg)
			a.moveW.parent, a.moveW.reportProgress = a.ctx, a.progressSink()
			a.moveW.resize(a.width, a.height-4)
		}
		if msg.s == screenImport {
			a.importW = newImportModel(a.vols, a.reg)
			a.importW.resize(a.width, a.height-4)
			extraCmd = tea.Batch(a.importW.spinner.Tick, a.importW.doScan())
		}
		if msg.s == screenDisks {
			a.disksP = newDisksPanelModel(a.vols, a.reg)
			a.disksP.resize(a.width, a.height-4)
		}
		return a, extraCmd

	case tea.KeyMsg:
		if key.Matches(msg, keys.Quit) && a.screen == screenList {
			return a, tea.Quit
		}
		if key.Matches(msg, keys.Back) && a.screen != screenList {
			if a.screen == screenMove && a.moveW.step == moveStepProgress && a.moveW.cancel != nil {
				a.moveW.cancel()
				return a, nil
			}
			if a.screen == screenRestore && a.restore.step == restoreStepProgress && a.restore.cancel != nil {
				a.restore.cancel()
				return a, nil
			}
			a.screen = screenList
			a.errMsg = ""
			return a, nil
		}
	}

	// Route to active screen
	switch a.screen {
	case screenList:
		a.list, cmd = a.list.update(msg)
	case screenMove:
		a.moveW, cmd = a.moveW.update(msg)
	case screenRestore:
		a.restore, cmd = a.restore.update(msg)
	case screenImport:
		a.importW, cmd = a.importW.update(msg, a.reg)
	case screenDisks:
		a.disksP, cmd = a.disksP.update(msg, a)
	}
	return a, cmd
}

func (a *App) View() string {
	header := styleTitle.Render("⬡ extmover")

	var body string
	if a.loading {
		body = "\n  Loading…\n"
	} else {
		switch a.screen {
		case screenList:
			body = a.list.view()
		case screenMove:
			body = a.moveW.view()
		case screenRestore:
			body = a.restore.view()
		case screenImport:
			body = a.importW.view()
		case screenDisks:
			body = a.disksP.view()
		case screenHelp:
			body = helpView()
		}
	}

	footer := shortHelp()
	if a.errMsg != "" {
		footer = styleError.Render("✗ " + a.errMsg)
	} else if a.status != "" {
		footer = styleOK.Render("✓ " + a.status)
	}

	return header + "\n" + body + "\n" + footer
}

func helpView() string {
	return `
  Key bindings:

  m        Move a file/directory to external disk
  r        Restore selected entry to original location
  f        Repair a broken symlink
  i        Import existing symlinks from disk scan
  d        Show external disks panel
  /        Filter entries
  esc      Go back / cancel
  enter    Confirm action
  space    Toggle selection (import checklist)
  ?        This help screen
  q        Quit
`
}

func (a *App) reloadRegistry() {
	r, err := registry.Load()
	if err != nil {
		a.errMsg = err.Error()
		return
	}
	a.reg = r
	a.list.setEntries(r, a.vols)
}
