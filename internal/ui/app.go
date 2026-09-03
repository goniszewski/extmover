package ui

import (
	"fmt"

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
		a.screen = screenList
		if msg.err != nil {
			a.errMsg = msg.err.Error()
		} else if a.reg == nil {
			a.errMsg = "registry not loaded — move done on disk but not recorded"
		} else if msg.entry != nil {
			a.reg.Add(msg.entry)
			if err := registry.Save(a.reg); err != nil {
				a.errMsg = err.Error()
			}
			a.list.setEntries(a.reg, a.vols)
			a.status = fmt.Sprintf("Moved: %s", msg.entry.Source)
		}
		return a, nil

	case restoreCompleteMsg:
		a.screen = screenList
		if msg.err != nil {
			a.errMsg = msg.err.Error()
		} else if a.reg == nil {
			a.errMsg = "registry not loaded — restored on disk but entry not removed"
		} else {
			a.reg.Remove(msg.entryID)
			if err := registry.Save(a.reg); err != nil {
				a.errMsg = err.Error()
			}
			a.list.setEntries(a.reg, a.vols)
			a.status = "Restored successfully"
		}
		return a, nil

	case importCompleteMsg:
		a.screen = screenList
		if msg.err != nil {
			a.errMsg = msg.err.Error()
		} else if a.reg == nil {
			a.errMsg = "registry not loaded — imports not saved"
		} else {
			if err := registry.Save(a.reg); err != nil {
				a.errMsg = err.Error()
			}
			a.list.setEntries(a.reg, a.vols)
			a.status = fmt.Sprintf("Imported %d entries", msg.count)
		}
		return a, nil

	case startRestoreMsg:
		a.restore = newRestoreModel(msg.entry)
		a.screen = screenRestore
		a.errMsg = ""
		a.status = ""
		return a, nil

	case repairDoneMsg:
		if msg.err != nil {
			a.errMsg = msg.err.Error()
		} else if a.reg == nil {
			a.errMsg = "registry not loaded — repair not recorded"
		} else {
			if err := registry.Save(a.reg); err != nil {
				a.errMsg = err.Error()
			}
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
			a.moveW.resize(a.width, a.height-4)
		}
		if msg.s == screenImport {
			if a.reg == nil {
				a.errMsg = "registry not loaded — import unavailable"
				a.screen = screenList
				return a, nil
			}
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

