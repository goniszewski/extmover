package ui

import "github.com/charmbracelet/lipgloss"

var (
	colorOK      = lipgloss.Color("#22c55e")
	colorWarn    = lipgloss.Color("#f59e0b")
	colorErr     = lipgloss.Color("#ef4444")
	colorMuted   = lipgloss.Color("#6b7280")
	colorAccent  = lipgloss.Color("#38bdf8")
	colorBg      = lipgloss.Color("#1e1e2e")
	colorSurface = lipgloss.Color("#313244")
	colorText    = lipgloss.Color("#cdd6f4")

	styleTitle = lipgloss.NewStyle().
			Bold(true).
			Foreground(colorAccent).
			Padding(0, 1)

	// One entry per label tuiStatusLabel can emit: warn for offline (the
	// external copy is merely unverifiable), error for the three broken
	// states, muted for an imported entry.
	styleStatus = map[string]lipgloss.Style{
		"RECOVERY": lipgloss.NewStyle().Foreground(colorWarn),
		"OK":       lipgloss.NewStyle().Foreground(colorOK).Bold(true),
		"OFFLINE":  lipgloss.NewStyle().Foreground(colorWarn).Bold(true),
		"BAD LINK": lipgloss.NewStyle().Foreground(colorErr).Bold(true),
		"NO COPY":  lipgloss.NewStyle().Foreground(colorErr).Bold(true),
		"BROKEN":   lipgloss.NewStyle().Foreground(colorErr).Bold(true),
		"IMPORT":   lipgloss.NewStyle().Foreground(colorMuted),
	}

	styleHelp = lipgloss.NewStyle().
			Foreground(colorMuted).
			Padding(0, 1)

	styleSelected = lipgloss.NewStyle().
			Background(colorSurface).
			Foreground(colorText)

	styleBorder = lipgloss.NewStyle().
			Border(lipgloss.RoundedBorder()).
			BorderForeground(colorSurface)

	styleKey = lipgloss.NewStyle().Foreground(colorAccent)
	styleVal = lipgloss.NewStyle().Foreground(colorText)

	styleError     = lipgloss.NewStyle().Foreground(colorErr)
	styleOK        = lipgloss.NewStyle().Foreground(colorOK)
	styleWarn      = lipgloss.NewStyle().Foreground(colorWarn)
	lipglossAccent = lipgloss.NewStyle().Foreground(colorAccent)
)

func statusStyle(status string) lipgloss.Style {
	if s, ok := styleStatus[status]; ok {
		return s
	}
	return lipgloss.NewStyle()
}
