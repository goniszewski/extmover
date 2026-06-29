package ui

import "github.com/charmbracelet/bubbles/key"

type keyMap struct {
	Move    key.Binding
	Restore key.Binding
	Repair  key.Binding
	Import  key.Binding
	Disks   key.Binding
	Filter  key.Binding
	Help    key.Binding
	Back    key.Binding
	Confirm key.Binding
	Toggle  key.Binding
	Quit    key.Binding
	Up      key.Binding
	Down    key.Binding
}

var keys = keyMap{
	Move:    key.NewBinding(key.WithKeys("m"), key.WithHelp("m", "move")),
	Restore: key.NewBinding(key.WithKeys("r"), key.WithHelp("r", "restore")),
	Repair:  key.NewBinding(key.WithKeys("f"), key.WithHelp("f", "repair")),
	Import:  key.NewBinding(key.WithKeys("i"), key.WithHelp("i", "import")),
	Disks:   key.NewBinding(key.WithKeys("d"), key.WithHelp("d", "disks")),
	Filter:  key.NewBinding(key.WithKeys("/"), key.WithHelp("/", "filter")),
	Help:    key.NewBinding(key.WithKeys("?"), key.WithHelp("?", "help")),
	Back:    key.NewBinding(key.WithKeys("esc"), key.WithHelp("esc", "back")),
	Confirm: key.NewBinding(key.WithKeys("enter"), key.WithHelp("enter", "confirm")),
	Toggle:  key.NewBinding(key.WithKeys(" "), key.WithHelp("space", "toggle")),
	Quit:    key.NewBinding(key.WithKeys("q", "ctrl+c"), key.WithHelp("q", "quit")),
	Up:      key.NewBinding(key.WithKeys("up", "k"), key.WithHelp("↑/k", "up")),
	Down:    key.NewBinding(key.WithKeys("down", "j"), key.WithHelp("↓/j", "down")),
}

func shortHelp() string {
	return styleHelp.Render(
		styleKey.Render("m") + styleVal.Render(" move  ") +
			styleKey.Render("r") + styleVal.Render(" restore  ") +
			styleKey.Render("f") + styleVal.Render(" repair  ") +
			styleKey.Render("i") + styleVal.Render(" import  ") +
			styleKey.Render("d") + styleVal.Render(" disks  ") +
			styleKey.Render("?") + styleVal.Render(" help  ") +
			styleKey.Render("q") + styleVal.Render(" quit"),
	)
}
