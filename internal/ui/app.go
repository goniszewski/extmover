package ui

import (
	"fmt"

	"github.com/charmbracelet/bubbles/key"
	tea "github.com/charmbracelet/bubbletea"

	"extmover/internal/disks"
	"extmover/internal/journal"
	"extmover/internal/registry"
)

type screen int

const (
	screenList screen = iota
	screenMove
	screenRestore
	screenImport
	screenDisks
	screenRepair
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
	entryID      string
	source       string
	externalPath string
	keptCopy     bool
	err          error
}
type importCompleteMsg struct {
	entries []*registry.Entry
	err     error
}
type switchScreenMsg struct{ s screen }
type startRestoreMsg struct{ entry *registry.Entry }
type repairDoneMsg struct {
	entryID      string
	source       string
	externalPath string
	err          error
}
type pathActionDoneMsg struct {
	action pathAction
	err    error
}

// noticeMsg lets a sub-model that cannot see the App's footer state (the
// list, the move confirm step) deliver a footer message of its own.
type noticeMsg struct {
	text  string
	isErr bool
}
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
	// regDone/volsDone record that each startup load finished, whatever it
	// produced: ListExternal returns a nil slice when no external disk is
	// mounted, so nil-ness of the results cannot stand in for completion.
	regDone  bool
	volsDone bool

	list    listModel
	moveW   moveModel
	restore restoreModel
	importW importModel
	disksP  disksPanelModel
	repair  repairModel
}

func NewApp() *App {
	return &App{
		screen:  screenList,
		loading: true,
		list:    newListModel(),
	}
}

// busyNotice is the footer shown while an operation runs; every key that
// could abandon the operation is refused while it is on screen.
const busyNotice = "operation in progress — wait for it to finish"

// busy reports whether a move, restore or confirmed repair is in its
// progress step, i.e. its operation is running and its completion message
// has not arrived yet.
func (a *App) busy() bool {
	return (a.screen == screenMove && a.moveW.step == moveStepProgress) ||
		(a.screen == screenRestore && a.restore.step == restoreStepProgress) ||
		(a.screen == screenRepair && a.repair.step == repairStepProgress)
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
		case screenRepair:
			a.repair.resize(msg.Width, inner)
		}
		return a, nil

	case regLoadedMsg:
		a.regDone = true
		if msg.err != nil {
			a.errMsg = msg.err.Error()
		} else {
			a.reg = msg.reg
			a.list.setEntries(a.reg, a.vols)
		}
		a.loading = !a.regDone || !a.volsDone
		return a, nil

	case volsLoadedMsg:
		a.volsDone = true
		if msg.err != nil {
			a.errMsg = msg.err.Error()
		} else {
			a.vols = msg.vols
			if a.reg != nil {
				a.list.setEntries(a.reg, a.vols)
			}
		}
		a.loading = !a.regDone || !a.volsDone
		return a, nil

	case refreshVolsMsg:
		return a, func() tea.Msg {
			vols, err := disks.ListExternal()
			return volsLoadedMsg{vols: vols, err: err}
		}

	case moveCompleteMsg:
		// Return to the list only if the move's own screen is still
		// showing; this completion also ends the busy state.
		if a.screen == screenMove {
			a.screen = screenList
		}
		if msg.err != nil {
			a.errMsg = msg.err.Error()
		} else if msg.entry == nil {
			a.errMsg = "move finished but produced no entry — not recorded"
		} else {
			// The move completed and its entry is registered on disk, so
			// journal it unconditionally: a registry reload failure below
			// must not suppress the record. The contract is one JSON line
			// per completed lifecycle operation, whichever entry point
			// performed it (docs/cli-reference.md); the CLI journals
			// unconditionally after success too.
			journal.Event(journal.Record{
				Event:        journal.Move,
				EntryID:      msg.entry.ID,
				Source:       msg.entry.Source,
				ExternalPath: msg.entry.ExternalPath,
			})
			reg, err := registry.Load()
			if err != nil {
				// The reload failure itself still reaches the footer.
				a.errMsg = err.Error()
			} else {
				a.reg = reg
				a.status = fmt.Sprintf("Moved: %s", msg.entry.Source)
				if msg.entry.ReclaimWarning != "" {
					a.status = "Moved; " + msg.entry.ReclaimWarning
				}
			}
			a.list.setEntries(a.reg, a.vols)
		}
		return a, nil

	case restoreCompleteMsg:
		// Return to the list only if the restore's own screen is still
		// showing; this completion also ends the busy state.
		if a.screen == screenRestore {
			a.screen = screenList
		}
		if msg.err != nil {
			a.errMsg = msg.err.Error()
		} else {
			// The engine untracked the entry inside its own registry
			// transaction (RestoreOptions.Untrack), atomically with the
			// external-copy removal and with swap rollback on failure, so
			// by now the entry is already gone. Journal the operation
			// unconditionally — a view-reload failure below must not
			// suppress the record of an operation that already happened —
			// then simply reload the registry view.
			journal.Event(journal.Record{
				Event:        journal.Restore,
				EntryID:      msg.entryID,
				Source:       msg.source,
				ExternalPath: msg.externalPath,
			})
			reg, err := registry.Load()
			if err != nil {
				a.errMsg = err.Error()
				// The engine already untracked the entry; drop it from
				// the in-memory view too, so the list does not keep
				// showing a restored entry until the next successful
				// reload.
				if a.reg != nil {
					a.reg.Remove(msg.entryID)
				}
			} else {
				a.reg = reg
				if msg.keptCopy {
					// The engine's stderr warning is invisible under the
					// alt screen, so surface the retained copy here.
					a.status = "Restored — external copy kept, no longer managed"
				} else {
					a.status = "Restored successfully"
				}
			}
			a.list.setEntries(a.reg, a.vols)
		}
		return a, nil

	case importCompleteMsg:
		a.screen = screenList
		if msg.err != nil {
			a.errMsg = msg.err.Error()
		} else {
			var added []*registry.Entry
			reg, err := registry.Mutate(func(r *registry.Registry) error {
				for _, e := range msg.entries {
					if r.AddIfNew(e) {
						added = append(added, e)
					}
				}
				return nil
			})
			if err != nil {
				a.errMsg = err.Error()
			} else {
				a.reg = reg
				a.status = fmt.Sprintf("Imported %d entries", len(added))
				// One record per entry actually imported; already-registered
				// sources are skipped by AddIfNew and record nothing, matching
				// the CLI import path and the documented contract.
				for _, e := range added {
					journal.Event(journal.Record{
						Event:        journal.Import,
						EntryID:      e.ID,
						Source:       e.Source,
						ExternalPath: e.ExternalPath,
					})
				}
			}
			a.list.setEntries(a.reg, a.vols)
		}
		return a, nil

	case startRestoreMsg:
		a.restore = newRestoreModel(msg.entry)
		a.screen = screenRestore
		a.errMsg = ""
		a.status = ""
		return a, nil

	case startRepairMsg:
		// The preview was built read-only; a load or lookup failure keeps
		// the list on screen and reports why in the footer.
		if msg.err != nil {
			a.errMsg = msg.err.Error()
			return a, nil
		}
		a.repair = newRepairModel(msg.entry, msg.plan)
		a.repair.resize(a.width, a.height-4)
		a.screen = screenRepair
		a.errMsg = ""
		a.status = ""
		return a, nil

	case repairDoneMsg:
		// Return to the list only if the repair's own screen is still
		// showing; this completion also ends the busy state.
		if a.screen == screenRepair {
			a.screen = screenList
		}
		if msg.err != nil {
			a.errMsg = msg.err.Error()
		} else {
			// doRepair persisted the repair in its own transaction; refresh
			// the in-memory copy from disk.
			if r, err := registry.Load(); err == nil {
				a.reg = r
				a.list.setEntries(a.reg, a.vols)
			}
			a.status = "Repaired"
			// The repair is persisted; journal it with the (possibly
			// relinked) external path the link now points at.
			journal.Event(journal.Record{
				Event:        journal.Repair,
				EntryID:      msg.entryID,
				Source:       msg.source,
				ExternalPath: msg.externalPath,
			})
		}
		return a, nil

	case pathActionDoneMsg:
		// Navigation actions never touch the registry or the table, so the
		// selection survives both success and failure. The footer always
		// reflects the latest action outcome, so a stale error cannot mask
		// a later success.
		if msg.err != nil {
			a.errMsg = msg.err.Error()
			a.status = ""
		} else {
			a.errMsg = ""
			a.status = msg.action.successLabel()
		}
		return a, nil

	case noticeMsg:
		// A sub-model's own footer message; the latest notice wins so a
		// stale error cannot mask a later success, as with path actions.
		if msg.isErr {
			a.errMsg = msg.text
			a.status = ""
		} else {
			a.errMsg = ""
			a.status = msg.text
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
		// A running move or restore owns the TUI until its completion
		// message arrives: the registry write and journal record happen
		// then, so leaving earlier would strand an untracked link or a
		// half-restored source. Every key is refused; the footer carries
		// the busy notice.
		if a.busy() {
			return a, nil
		}
		if key.Matches(msg, keys.Quit) && a.screen == screenList {
			// The list filter owns the keyboard while it is open: every
			// printable key (including "q") must reach the filter input,
			// so only ctrl+c still quits here.
			if !a.list.filtering || msg.String() == "ctrl+c" {
				return a, tea.Quit
			}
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
		a.importW, cmd = a.importW.update(msg)
	case screenDisks:
		a.disksP, cmd = a.disksP.update(msg, a)
	case screenRepair:
		a.repair, cmd = a.repair.update(msg)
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
		case screenRepair:
			body = a.repair.view()
		case screenHelp:
			body = helpView()
		}
	}

	footer := shortHelp()
	switch {
	case a.busy():
		footer = styleWarn.Render("⏳ " + busyNotice)
	case a.errMsg != "":
		footer = styleError.Render("✗ " + a.errMsg)
	case a.status != "":
		footer = styleOK.Render("✓ " + a.status)
	}

	return header + "\n" + body + "\n" + footer
}

func helpView() string {
	return `
  Key bindings:

  m        Move a file/directory to external disk
  r        Restore selected entry to original location
  f        Preview the selected entry's repair plan, confirm to relink
  s        Reveal the selected entry's source link in Finder
  o        Reveal the destination (external copy) in Finder
  O        Open the destination in Finder
  y        Copy the source path to the clipboard
  Y        Copy the destination path to the clipboard
  v        Open the destination volume in Finder
  i        Import existing symlinks from disk scan
  d        Show external disks panel
  t        Toggle the low-space warning for the selected disk (disks panel)
  /        Filter entries
  esc      Go back / cancel
  enter    Confirm action
  space    Toggle selection (import checklist)
  ?        This help screen
  q        Quit
`
}
