package ui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"extmover/internal/registry"
	"extmover/internal/status"
)

// The TUI must gate the restore key on the entry's live RestoreSafe
// classification, so an entry the engine would refuse on any
// cheaply-knowable precondition gets a footer explanation instead of a
// confirm screen, a progress run, and a late footer error. Content drift
// against the stored manifest is only knowable by hashing, so the engine
// re-validates it at runtime and that refusal surfaces in the progress
// run.

// restoreGateFixture builds one registered entry under a temp HOME whose
// source symlink is retargeted at a foreign path while the recorded
// external copy exists: live classification broken_symlink with
// RestoreSafe=false — exactly the conflict the CLI's restore refuses.
func restoreGateFixture(t *testing.T) (source, external string) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)

	external = filepath.Join(home, "disk", "extmover", "Lib")
	if err := os.MkdirAll(filepath.Dir(external), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(external, []byte("payload"), 0o644); err != nil {
		t.Fatal(err)
	}
	foreign := filepath.Join(home, "elsewhere", "Lib")
	if err := os.MkdirAll(filepath.Dir(foreign), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(foreign, []byte("foreign"), 0o644); err != nil {
		t.Fatal(err)
	}

	source = filepath.Join(home, "src", "Lib")
	if err := os.MkdirAll(filepath.Dir(source), 0o755); err != nil {
		t.Fatal(err)
	}
	// The retargeted link: points at the foreign path, not the recorded
	// external copy.
	if err := os.Symlink(foreign, source); err != nil {
		t.Fatal(err)
	}

	entry := &registry.Entry{
		Source:       source,
		ExternalPath: external,
		DiskUUID:     "V-RESTORE-GATE-FIXTURE",
		DiskName:     "fixture-disk",
	}
	if _, err := registry.Mutate(func(r *registry.Registry) error {
		r.AddIfNew(entry)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return source, external
}

// listApp returns an app whose list shows the temp-HOME registry, with the
// startup load finished so keys route to the list.
func listApp(t *testing.T) *App {
	t.Helper()
	a := newTestApp()
	a.regDone, a.volsDone, a.loading = true, true, false
	a.reg, _ = registry.Load()
	a.list.setEntries(a.reg, nil)
	return a
}

func pressKey(t *testing.T, a *App, r rune) tea.Msg {
	t.Helper()
	_, cmd := a.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
	if cmd == nil {
		t.Fatalf("key %q produced no command", string(r))
	}
	return cmd()
}

func TestTUIRestoreKeyRefusedOnRetargetedLink(t *testing.T) {
	source, _ := restoreGateFixture(t)
	a := listApp(t)

	// Sanity: the row under the cursor carries RestoreSafe=false.
	row := a.list.selectedRow()
	if row == nil || row.entry == nil || row.entry.Source != source {
		t.Fatalf("selected row = %+v, want the fixture entry", row)
	}
	if row.restoreSafe {
		t.Fatal("fixture entry must classify RestoreSafe=false")
	}

	msg := pressKey(t, a, 'r')
	if _, ok := msg.(startRestoreMsg); ok {
		t.Fatal("r on a RestoreSafe=false entry must not start the restore screen")
	}
	notice, ok := msg.(noticeMsg)
	if !ok {
		t.Fatalf("r on a refused entry produced %T, want noticeMsg", msg)
	}
	if !notice.isErr || !strings.Contains(notice.text, "restore disabled") {
		t.Fatalf("notice = %+v, want an error explaining the refusal", notice)
	}

	a.Update(msg)
	if a.screen != screenList {
		t.Fatalf("screen = %v, want the list — no restore screen may start", a.screen)
	}
	if !strings.Contains(a.errMsg, "restore disabled") {
		t.Fatalf("footer = %q, want the refusal explanation", a.errMsg)
	}
	// The explanation names the actual conflict and the repair path.
	if !strings.Contains(a.errMsg, "press f to repair") {
		t.Fatalf("footer = %q, want it to point at the repair flow", a.errMsg)
	}

	// Nothing ran: no journal record, entry still registered, link untouched.
	if recs := loadJournal(t); len(recs) != 0 {
		t.Fatalf("refused restore journaled %+v", recs)
	}
	if reg, _ := registry.Load(); reg.FindBySource(source) == nil {
		t.Fatal("refused restore changed the registry")
	}
}

// TestTUIRestoreKeyStartsForSafeEntry is the positive control: an entry
// whose live classification has RestoreSafe=true still opens the restore
// screen on r.
func TestTUIRestoreKeyStartsForSafeEntry(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	home, _ := os.UserHomeDir()

	external := filepath.Join(home, "disk", "extmover", "Lib")
	if err := os.MkdirAll(filepath.Dir(external), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(external, []byte("payload"), 0o644); err != nil {
		t.Fatal(err)
	}
	source := filepath.Join(home, "src", "Lib")
	if err := os.MkdirAll(filepath.Dir(source), 0o755); err != nil {
		t.Fatal(err)
	}
	// The intact link the move left behind: text equals the recorded
	// external path and the copy is reachable.
	if err := os.Symlink(external, source); err != nil {
		t.Fatal(err)
	}
	entry := &registry.Entry{
		Source:       source,
		ExternalPath: external,
		DiskUUID:     "V-RESTORE-GATE-FIXTURE",
		DiskName:     "fixture-disk",
	}
	if _, err := registry.Mutate(func(r *registry.Registry) error {
		r.AddIfNew(entry)
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	a := listApp(t)
	if row := a.list.selectedRow(); row == nil || !row.restoreSafe {
		t.Fatalf("fixture entry must classify RestoreSafe=true, row = %+v", row)
	}

	msg := pressKey(t, a, 'r')
	start, ok := msg.(startRestoreMsg)
	if !ok {
		t.Fatalf("r on a RestoreSafe=true entry produced %T, want startRestoreMsg", msg)
	}
	a.Update(start)
	if a.screen != screenRestore {
		t.Fatalf("screen = %v, want the restore screen", a.screen)
	}
}

// TestRestoreRefusalReasonSurfacesReadModelReason pins that refusal
// causes the shared classifier computed itself (operation-marker residue,
// volume-root external path — not derivable from the other Entry fields)
// reach the footer verbatim instead of being re-derived and drifting
// from the engine.
func TestRestoreRefusalReasonSurfacesReadModelReason(t *testing.T) {
	const reason = "restore disabled: operation marker residue at /x.restore-tmp — inspect it before restoring"
	m := status.Entry{Source: "/x", RestoreRefusal: reason}
	if got := restoreRefusalReason(m); got != reason {
		t.Errorf("restoreRefusalReason = %q, want the read model's reason verbatim %q", got, reason)
	}
}
