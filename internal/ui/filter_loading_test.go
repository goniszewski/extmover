package ui

import (
	"errors"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"extmover/internal/registry"
)

// While the list's filter is open it owns the keyboard: every printable
// key — "q" included — must reach the filter input, with only ctrl+c still
// quitting. And the Loading screen must end when both startup loads have
// finished, whatever they produced: ListExternal returns a nil slice when
// no external disk is mounted and an error when the scan fails, so
// nil-ness of the results cannot stand in for completion. These tests
// drive App.Update with synthetic keys and messages.

// loadedApp returns an app whose registry and volume loads have both
// completed: an empty registry and no external volumes, list showing.
func loadedApp() *App {
	a := newTestApp()
	m, _ := a.Update(regLoadedMsg{reg: a.reg})
	a = m.(*App)
	m, _ = a.Update(volsLoadedMsg{vols: nil})
	return m.(*App)
}

func runeKey(r rune) tea.KeyMsg {
	return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}}
}

// cmdQuits reports whether cmd yields tea.QuitMsg, i.e. quits the program.
func cmdQuits(cmd tea.Cmd) bool {
	if cmd == nil {
		return false
	}
	if msg := cmd(); msg != nil {
		_, quit := msg.(tea.QuitMsg)
		return quit
	}
	return false
}

func openFilter(t *testing.T, a *App) *App {
	t.Helper()
	m, _ := a.Update(runeKey('/'))
	a = m.(*App)
	if !a.list.filtering {
		t.Fatal("/ must open the filter")
	}
	return a
}

func TestFilterAcceptsRunesIncludingQ(t *testing.T) {
	a := openFilter(t, loadedApp())

	for _, r := range []rune("quick") {
		m, cmd := a.Update(runeKey(r))
		a = m.(*App)
		if cmdQuits(cmd) {
			t.Fatalf("rune %q quit the program while the filter was open", r)
		}
	}
	if got := a.list.filter.Value(); got != "quick" {
		t.Fatalf("filter value = %q, want %q", got, "quick")
	}
	if !a.list.filtering {
		t.Fatal("typing runes must not leave filter mode")
	}
	if v := a.View(); strings.Contains(v, "Loading") {
		t.Fatalf("the filter must render, not the loading screen:\n%s", v)
	}
}

func TestCtrlCQuitsWhileFiltering(t *testing.T) {
	a := openFilter(t, loadedApp())

	_, cmd := a.Update(tea.KeyMsg{Type: tea.KeyCtrlC})
	if !cmdQuits(cmd) {
		t.Fatal("ctrl+c must still quit while the filter is open")
	}
}

func TestQOutsideFilterStillQuits(t *testing.T) {
	a := loadedApp()

	_, cmd := a.Update(runeKey('q'))
	if !cmdQuits(cmd) {
		t.Fatal("q must quit when the filter is closed")
	}
	if a.list.filtering {
		t.Fatal("q must not open the filter")
	}
}

func TestLoadingEndsWhenBothLoadsFinish(t *testing.T) {
	t.Run("volumes first", func(t *testing.T) {
		a := newTestApp()
		a.reg = nil // the volume message arrives before the registry loaded
		m, _ := a.Update(volsLoadedMsg{vols: nil})
		a = m.(*App)
		m, _ = a.Update(regLoadedMsg{reg: &registry.Registry{}})
		a = m.(*App)

		if a.loading {
			t.Fatal("loading must end once both loads finished, even with no external volumes")
		}
		if v := a.View(); strings.Contains(v, "Loading") {
			t.Fatalf("view must not stay on the loading screen:\n%s", v)
		}
	})

	t.Run("registry first", func(t *testing.T) {
		a := newTestApp()
		m, _ := a.Update(regLoadedMsg{reg: &registry.Registry{}})
		a = m.(*App)
		m, _ = a.Update(volsLoadedMsg{vols: nil})
		a = m.(*App)

		if a.loading {
			t.Fatal("loading must end once both loads finished, even with no external volumes")
		}
		if v := a.View(); strings.Contains(v, "Loading") {
			t.Fatalf("view must not stay on the loading screen:\n%s", v)
		}
	})
}

func TestLoadingVolumeErrorEndsLoadingAndShowsFooter(t *testing.T) {
	const volErr = "diskutil failed"

	t.Run("volumes first", func(t *testing.T) {
		a := newTestApp()
		a.reg = nil // the volume message arrives before the registry loaded
		m, _ := a.Update(volsLoadedMsg{err: errors.New(volErr)})
		a = m.(*App)
		m, _ = a.Update(regLoadedMsg{reg: &registry.Registry{}})
		a = m.(*App)

		if a.loading {
			t.Fatal("a failed volume scan must still end loading")
		}
		if v := a.View(); !strings.Contains(v, volErr) {
			t.Fatalf("footer must show the volume error:\n%s", v)
		}
	})

	t.Run("registry first", func(t *testing.T) {
		a := newTestApp()
		m, _ := a.Update(regLoadedMsg{reg: &registry.Registry{}})
		a = m.(*App)
		m, _ = a.Update(volsLoadedMsg{err: errors.New(volErr)})
		a = m.(*App)

		if a.loading {
			t.Fatal("a failed volume scan must still end loading")
		}
		if v := a.View(); !strings.Contains(v, volErr) {
			t.Fatalf("footer must show the volume error:\n%s", v)
		}
	})
}

func TestRefreshVolsNeverRestoresLoading(t *testing.T) {
	a := loadedApp()

	m, cmd := a.Update(refreshVolsMsg{})
	a = m.(*App)
	if a.loading {
		t.Fatal("refreshVolsMsg must not show the loading screen")
	}
	if cmd == nil {
		t.Fatal("refreshVolsMsg must schedule a volume rescan")
	}
	msg := cmd()
	if _, ok := msg.(volsLoadedMsg); !ok {
		t.Fatalf("the refresh produced %T, want volsLoadedMsg", msg)
	}
	m, _ = a.Update(msg)
	a = m.(*App)

	if a.loading {
		t.Fatal("the refresh cycle must not bring loading back")
	}
	if v := a.View(); strings.Contains(v, "Loading") {
		t.Fatalf("view must not return to the loading screen:\n%s", v)
	}
}
