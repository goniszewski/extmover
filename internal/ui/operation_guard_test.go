package ui

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"extmover/internal/disks"
	"extmover/internal/mover"
	"extmover/internal/registry"
)

// A move or restore that is in its progress step owns the TUI until its
// completion message arrives: the registry write and the journal record for
// the operation happen only in the completion handler, so quitting or
// navigating away mid-operation would strand an untracked link (move) or a
// half-restored source (restore). These tests drive App.Update with
// synthetic keys and messages; no real copy ever runs.

// runningMoveApp returns an app showing a move wizard in its progress step,
// i.e. a move that is running.
func runningMoveApp() *App {
	a := newTestApp()
	a.loading = false
	a.moveW = newMoveModel(nil, a.reg)
	a.moveW.step = moveStepProgress
	a.screen = screenMove
	return a
}

// runningRestoreApp returns an app showing a restore in its progress step,
// i.e. a restore that is running.
func runningRestoreApp() *App {
	a := newTestApp()
	a.loading = false
	a.restore = newRestoreModel(&registry.Entry{
		ID:           "E-restore",
		Source:       "/Users/demo/Projects/Lib",
		ExternalPath: "/Volumes/ext/extmover/Lib",
		DiskUUID:     "V-1",
		DiskName:     "ext",
	})
	a.restore.step = restoreStepProgress
	a.screen = screenRestore
	return a
}

// busyRefusals drives keys against the running operation and returns one
// line per violation, so a single red run shows every escaped key.
func busyRefusals(a *App, ks ...tea.KeyMsg) []string {
	var violations []string
	for _, k := range ks {
		_, cmd := a.Update(k)
		if a.screen != screenMove && a.screen != screenRestore {
			violations = append(violations, "key "+k.String()+" left the operation screen")
		}
		if cmd != nil {
			if msg := cmd(); msg != nil {
				if _, quit := msg.(tea.QuitMsg); quit {
					violations = append(violations, "key "+k.String()+" quit the program")
				}
			}
		}
	}
	return violations
}

var busyEscapeKeys = []tea.KeyMsg{
	{Type: tea.KeyEscape},
	{Type: tea.KeyRunes, Runes: []rune("q")},
	{Type: tea.KeyCtrlC},
}

var busyScreenKeys = []tea.KeyMsg{
	{Type: tea.KeyRunes, Runes: []rune("m")},
	{Type: tea.KeyRunes, Runes: []rune("i")},
	{Type: tea.KeyRunes, Runes: []rune("d")},
}

const busyNoticeText = "operation in progress"

func TestBusyMoveRefusesBackAndQuit(t *testing.T) {
	a := runningMoveApp()

	if violations := busyRefusals(a, busyEscapeKeys...); len(violations) > 0 {
		t.Fatalf("a running move must refuse esc/q/ctrl+c: %s", strings.Join(violations, "; "))
	}
	if !strings.Contains(a.View(), busyNoticeText) {
		t.Fatalf("footer must carry the busy notice during a running move, got:\n%s", a.View())
	}
}

func TestBusyRestoreRefusesBackAndQuit(t *testing.T) {
	a := runningRestoreApp()

	if violations := busyRefusals(a, busyEscapeKeys...); len(violations) > 0 {
		t.Fatalf("a running restore must refuse esc/q/ctrl+c: %s", strings.Join(violations, "; "))
	}
	if !strings.Contains(a.View(), busyNoticeText) {
		t.Fatalf("footer must carry the busy notice during a running restore, got:\n%s", a.View())
	}
}

func TestBusyMoveRefusesScreenSwitching(t *testing.T) {
	a := runningMoveApp()

	if violations := busyRefusals(a, busyScreenKeys...); len(violations) > 0 {
		t.Fatalf("a running move must refuse opening other screens: %s", strings.Join(violations, "; "))
	}
}

func TestBusyRestoreRefusesScreenSwitching(t *testing.T) {
	a := runningRestoreApp()

	if violations := busyRefusals(a, busyScreenKeys...); len(violations) > 0 {
		t.Fatalf("a running restore must refuse opening other screens: %s", strings.Join(violations, "; "))
	}
}

// movedEntry is the entry a completed move reports; the completion handler
// registers it, so the tests using it need a temporary HOME.
func movedEntry() *registry.Entry {
	return &registry.Entry{
		ID:           "E-move",
		Source:       "/Users/demo/Projects/Big",
		ExternalPath: "/Volumes/ext/extmover/Big",
		DiskUUID:     "V-1",
		DiskName:     "ext",
	}
}

func TestMoveCompletionReturnsToListAndQuits(t *testing.T) {
	inTempHome(t)
	a := runningMoveApp()

	a.Update(moveCompleteMsg{entry: movedEntry()})

	if a.screen != screenList {
		t.Fatalf("after the move completes the list must be shown, got screen %v", a.screen)
	}
	_, cmd := a.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("q")})
	if cmd == nil {
		t.Fatal("q must quit again after the move completed")
	}
	if _, ok := cmd().(tea.QuitMsg); !ok {
		t.Fatal("q must produce tea.QuitMsg after the move completed")
	}
}

func TestRestoreCompletionReturnsToListAndQuits(t *testing.T) {
	inTempHome(t)
	a := runningRestoreApp()

	a.Update(restoreCompleteMsg{
		entryID:      "E-restore",
		source:       "/Users/demo/Projects/Lib",
		externalPath: "/Volumes/ext/extmover/Lib",
	})

	if a.screen != screenList {
		t.Fatalf("after the restore completes the list must be shown, got screen %v", a.screen)
	}
	_, cmd := a.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("q")})
	if cmd == nil {
		t.Fatal("q must quit again after the restore completed")
	}
	if _, ok := cmd().(tea.QuitMsg); !ok {
		t.Fatal("q must produce tea.QuitMsg after the restore completed")
	}
}

// TestLateMoveCompletionDoesNotHijackScreen pins the completion handler's
// screen rule: it returns to the list only when the operation's own screen
// is still showing. The test forces another screen to isolate the handler
// from the busy guard (which normally keeps the operation screen up).
func TestLateMoveCompletionDoesNotHijackScreen(t *testing.T) {
	inTempHome(t)
	a := runningMoveApp()
	a.screen = screenHelp

	a.Update(moveCompleteMsg{entry: seedCommittedMove(t, movedEntry())})

	if a.screen != screenHelp {
		t.Fatalf("a late move completion must not hijack the screen, got screen %v", a.screen)
	}
	reg, err := registry.Load()
	if err != nil {
		t.Fatal(err)
	}
	if reg.FindByID("E-move") == nil {
		t.Fatalf("the late completion must not lose the registered entry: %+v", reg.Entries)
	}
}

func TestLateRestoreCompletionDoesNotHijackScreen(t *testing.T) {
	inTempHome(t)
	a := runningRestoreApp()
	a.screen = screenHelp

	a.Update(restoreCompleteMsg{
		entryID:      "E-restore",
		source:       "/Users/demo/Projects/Lib",
		externalPath: "/Volumes/ext/extmover/Lib",
	})

	if a.screen != screenHelp {
		t.Fatalf("a late restore completion must not hijack the screen, got screen %v", a.screen)
	}
}

// TestMoveProgressStreamsInOrderAndCompletesOnce runs a fake move through
// the model's own startMove path: three progress lines must reach the log
// tail in order, each delivered message must re-arm the stream, and the
// completion message must follow the last line exactly once.
func TestMoveProgressStreamsInOrderAndCompletesOnce(t *testing.T) {
	a := newTestApp()
	m := newMoveModel(nil, a.reg)
	m.step = moveStepProgress
	m.srcPath = "/Users/demo/Projects/Big"
	m.dstPath = "/Volumes/ext/extmover/Big"
	m.selVol = &disks.Volume{Name: "ext", MountPoint: "/Volumes/ext", UUID: "V-1"}

	prev := moveOp
	moveOp = func(opts mover.MoveOptions) (*registry.Entry, error) {
		opts.ProgressFn("copying /a")
		opts.ProgressFn("copying /b")
		opts.ProgressFn("copying /c")
		return &registry.Entry{
			ID:           "E-stream",
			Source:       opts.Source,
			ExternalPath: opts.Destination,
			DiskUUID:     opts.DiskUUID,
			DiskName:     opts.DiskName,
		}, nil
	}
	t.Cleanup(func() { moveOp = prev })

	want := []string{"copying /a", "copying /b", "copying /c"}
	var got []string
	var completions int
	for cmd := m.startMove(); cmd != nil; {
		msg := cmd()
		if msg == nil {
			break
		}
		switch msg := msg.(type) {
		case progressMsg:
			got = append(got, msg.line)
			var next tea.Cmd
			m, next = m.update(msg)
			if next == nil {
				t.Fatal("each progress message must re-arm the stream")
			}
			cmd = next
		case moveCompleteMsg:
			completions++
			// The completion must arrive after every line and end the
			// stream: the model must not re-arm on it.
			if len(got) != len(want) {
				t.Fatalf("completion arrived after %d lines, want %d first: %q", len(got), len(want), got)
			}
			if _, next := m.update(msg); next != nil {
				t.Fatal("the completion message must not re-arm the stream")
			}
			cmd = nil
		default:
			t.Fatalf("unexpected message from the stream: %T", msg)
		}
	}
	if completions != 1 {
		t.Fatalf("stream delivered %d completion messages, want exactly 1", completions)
	}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("progress lines = %q, want %q in order", got, want)
	}
	if strings.Join(m.logs, "|") != strings.Join(want, "|") {
		t.Fatalf("log tail = %q, want %q", m.logs, want)
	}
}

func TestRestoreProgressStreamsInOrderAndCompletesOnce(t *testing.T) {
	entry := &registry.Entry{
		ID:           "E-restore",
		Source:       "/Users/demo/Projects/Lib",
		ExternalPath: "/Volumes/ext/extmover/Lib",
		DiskUUID:     "V-1",
		DiskName:     "ext",
	}
	m := newRestoreModel(entry)
	m.step = restoreStepProgress

	prev := restoreOp
	restoreOp = func(opts mover.RestoreOptions) error {
		opts.ProgressFn("restoring /a")
		opts.ProgressFn("restoring /b")
		opts.ProgressFn("restoring /c")
		return nil
	}
	t.Cleanup(func() { restoreOp = prev })

	want := []string{"restoring /a", "restoring /b", "restoring /c"}
	var got []string
	var completions int
	for cmd := m.startRestore(); cmd != nil; {
		msg := cmd()
		if msg == nil {
			break
		}
		switch msg := msg.(type) {
		case progressMsg:
			got = append(got, msg.line)
			var next tea.Cmd
			m, next = m.update(msg)
			if next == nil {
				t.Fatal("each progress message must re-arm the stream")
			}
			cmd = next
		case restoreCompleteMsg:
			completions++
			if msg.entryID != entry.ID || msg.source != entry.Source || msg.externalPath != entry.ExternalPath {
				t.Fatalf("completion = %+v, want the restored entry's identity", msg)
			}
			if len(got) != len(want) {
				t.Fatalf("completion arrived after %d lines, want %d first: %q", len(got), len(want), got)
			}
			if _, next := m.update(msg); next != nil {
				t.Fatal("the completion message must not re-arm the stream")
			}
			cmd = nil
		default:
			t.Fatalf("unexpected message from the stream: %T", msg)
		}
	}
	if completions != 1 {
		t.Fatalf("stream delivered %d completion messages, want exactly 1", completions)
	}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("progress lines = %q, want %q in order", got, want)
	}
	if strings.Join(m.logs, "|") != strings.Join(want, "|") {
		t.Fatalf("log tail = %q, want %q", m.logs, want)
	}
}
