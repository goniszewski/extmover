package ui

// The TUI repair flow's contract: f opens a read-only preview of the
// selected entry's repair plan, only an explicit confirm relinks, the
// relink is gated by the fresh classified refusal inside the registry
// transaction (the same gate as the CLI), and healthy, offline, ambiguous,
// cancelled, refused and failed requests change neither registry nor
// journal. Fixtures are entirely synthetic: temp HOME (registry, journal),
// local payload files, dangling links and volume UUIDs that match nothing
// mounted — no real volume, disk or user data is touched.

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"extmover/internal/journal"
	"extmover/internal/registry"
	"extmover/internal/status"
)

// repairFixture is one synthetic entry's on-disk shape under a temp HOME.
type repairFixture struct {
	home, source, external, payload string
}

func newRepairFixture(t *testing.T) repairFixture {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	f := repairFixture{
		home:     home,
		source:   filepath.Join(home, "src", "Assets"),
		external: filepath.Join(home, "disk", "extmover", "Assets"),
		payload:  "extmover-tui-repair-payload",
	}
	if err := os.MkdirAll(filepath.Dir(f.external), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(f.source), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f.external, []byte(f.payload), 0o644); err != nil {
		t.Fatal(err)
	}
	return f
}

// withDanglingLink points the source at a target that does not exist, so
// the entry classifies link-broken and recreate-link is confirmable.
func (f repairFixture) withDanglingLink(t *testing.T) repairFixture {
	t.Helper()
	if err := os.Symlink(f.external+"-gone", f.source); err != nil {
		t.Fatal(err)
	}
	return f
}

func (f repairFixture) withHealthyLink(t *testing.T) repairFixture {
	t.Helper()
	if err := os.Symlink(f.external, f.source); err != nil {
		t.Fatal(err)
	}
	return f
}

// withOfflineLink aims the link text at a unique, unmounted /Volumes path,
// so the entry classifies offline.
func (f repairFixture) withOfflineLink(t *testing.T) repairFixture {
	t.Helper()
	offlineExt := filepath.Join("/Volumes", "extmover-tui-offline-fixture", "extmover", "Assets")
	if err := os.Symlink(offlineExt, f.source); err != nil {
		t.Fatal(err)
	}
	return f
}

// withOccupiedSource replaces the source path with a real directory, so
// the entry classifies ambiguous.
func (f repairFixture) withOccupiedSource(t *testing.T) repairFixture {
	t.Helper()
	if err := os.MkdirAll(f.source, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(f.source, "user-file.txt"), []byte("user bytes"), 0o644); err != nil {
		t.Fatal(err)
	}
	return f
}

func (f repairFixture) register(t *testing.T) *registry.Entry {
	t.Helper()
	e := &registry.Entry{
		Source:       f.source,
		ExternalPath: f.external,
		DiskUUID:     "V-TUI-FIXTURE",
		DiskName:     "disk",
	}
	if _, err := registry.Mutate(func(r *registry.Registry) error {
		r.AddIfNew(e)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return e
}

// repairApp returns an app whose list shows exactly the fixture's entry.
// The startup state matches a finished load, so View renders the screens
// instead of the loading placeholder.
func repairApp(t *testing.T, f repairFixture) (*App, *registry.Entry) {
	t.Helper()
	a := newTestApp()
	a.regDone, a.volsDone, a.loading = true, true, false
	a.reg, _ = registry.Load()
	a.list.setEntries(a.reg, nil)
	return a, a.reg.FindBySource(f.source)
}

// openRepairPreview presses f on the list and runs the preview command.
func openRepairPreview(t *testing.T, a *App) startRepairMsg {
	t.Helper()
	_, cmd := a.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'f'}})
	if cmd == nil {
		t.Fatal("f with a selected entry must open the repair preview")
	}
	msg, ok := cmd().(startRepairMsg)
	if !ok {
		t.Fatalf("f must produce a repair preview, got %T", cmd())
	}
	return msg
}

func enterKey() tea.KeyMsg { return tea.KeyMsg{Type: tea.KeyEnter} }

func TestTUIRepairPreviewIsReadOnlyAndShowsTheRelink(t *testing.T) {
	f := newRepairFixture(t).withDanglingLink(t)
	entry := f.register(t)
	a, _ := repairApp(t, f)

	msg := openRepairPreview(t, a)
	if msg.err != nil {
		t.Fatalf("preview: %v", msg.err)
	}
	if msg.plan.State != status.RepairLinkBroken {
		t.Fatalf("preview state = %q, want %q", msg.plan.State, status.RepairLinkBroken)
	}
	relink, ok := recreateLinkAction(msg.plan)
	if !ok || !relink.Available || !reflectPaths(relink.Paths, f.source, f.external) {
		t.Fatalf("preview recreate-link = %+v, want an available relink %s -> %s", relink, f.source, f.external)
	}

	a.Update(msg)
	if a.screen != screenRepair {
		t.Fatalf("screen = %v, want the repair preview", a.screen)
	}
	// A wide window first, so the fixture paths render in full; the narrow
	// truncation behavior has its own test.
	a.Update(tea.WindowSizeMsg{Width: 260, Height: 30})
	view := a.View()
	for _, want := range []string{f.source, f.external, "Would relink", string(status.RepairLinkBroken)} {
		if !strings.Contains(view, want) {
			t.Fatalf("preview view must show %q, got:\n%s", want, view)
		}
	}

	// The preview wrote nothing.
	if recs := loadJournal(t); len(recs) != 0 {
		t.Fatalf("preview journaled %+v", recs)
	}
	reg, _ := registry.Load()
	if e := reg.FindByID(entry.ID); e == nil || e.ExternalPath != f.external {
		t.Fatalf("preview changed the registry: %+v", reg.Entries)
	}
	if target, err := os.Readlink(f.source); err != nil || target != f.external+"-gone" {
		t.Fatalf("preview changed the source link: %q %v", target, err)
	}
}

func TestTUIRepairConfirmRelinksAndJournalsExactlyOnce(t *testing.T) {
	f := newRepairFixture(t).withDanglingLink(t)
	entry := f.register(t)
	a, _ := repairApp(t, f)

	a.Update(openRepairPreview(t, a))
	_, cmd := a.Update(enterKey())
	if cmd == nil {
		t.Fatal("enter on a confirmable preview must start the repair")
	}
	if !a.busy() {
		t.Fatal("the confirmed repair must hold the busy guard until it completes")
	}
	// Keys are refused while the confirmed repair runs.
	if _, keyCmd := a.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'r'}}); keyCmd != nil {
		t.Fatal("keys must be refused while the repair runs")
	}

	done, ok := cmd().(repairDoneMsg)
	if !ok {
		t.Fatalf("confirm must complete the repair, got %T", cmd())
	}
	if done.err != nil {
		t.Fatalf("repair: %v", done.err)
	}
	a.Update(done)

	if a.busy() {
		t.Fatal("the repair completion must end the busy state")
	}
	if a.status != "Repaired" {
		t.Fatalf("status = %q, want Repaired", a.status)
	}
	if a.screen != screenList {
		t.Fatalf("screen = %v, want the list after completion", a.screen)
	}

	// Exactly one record, after the registry persisted, with the live path.
	recs := loadJournal(t)
	if len(recs) != 1 {
		t.Fatalf("repair journaled %d records, want 1: %+v", len(recs), recs)
	}
	if recs[0].Event != journal.Repair || recs[0].EntryID != entry.ID ||
		recs[0].Source != f.source || recs[0].ExternalPath != f.external {
		t.Fatalf("repair record = %+v", recs[0])
	}

	// The link is real now, the payload never moved.
	if target, err := os.Readlink(f.source); err != nil || target != f.external {
		t.Fatalf("relinked link = %q %v, want %q", target, err, f.external)
	}
	got, err := os.ReadFile(f.external)
	if err != nil || string(got) != f.payload {
		t.Fatalf("external payload changed: %q %v", got, err)
	}
	if reg, _ := registry.Load(); reg.FindByID(entry.ID) == nil {
		t.Fatalf("repaired entry vanished from the registry: %+v", reg.Entries)
	}
}

func TestTUIRepairHealthyEntryIsRefusedAndChangesNothing(t *testing.T) {
	f := newRepairFixture(t).withHealthyLink(t)
	entry := f.register(t)
	a, _ := repairApp(t, f)

	// The preview names the refusal and offers nothing to confirm.
	msg := openRepairPreview(t, a)
	if msg.plan.State != status.RepairHealthy {
		t.Fatalf("preview state = %q, want %q", msg.plan.State, status.RepairHealthy)
	}
	a.Update(msg)
	if relink, ok := recreateLinkAction(msg.plan); ok && relink.Available {
		t.Fatalf("healthy preview must not offer a relink: %+v", relink)
	}
	if _, cmd := a.Update(enterKey()); cmd != nil {
		t.Fatal("enter on a healthy preview must not start a repair")
	}
	view := a.View()
	if !strings.Contains(view, "nothing to relink") {
		t.Fatalf("healthy preview must say why nothing is offered, got:\n%s", view)
	}

	// The transaction refuses too — the guard is in the registry
	// transaction, not the rendered state.
	if repaired, err := applyRepair(entry); err == nil || repaired != nil {
		t.Fatalf("healthy repair must be refused, got entry %+v err %v", repaired, err)
	} else if !strings.Contains(err.Error(), "repair refused") || !strings.Contains(err.Error(), "nothing to relink") {
		t.Fatalf("refusal = %v, want the classified refusal", err)
	}

	if recs := loadJournal(t); len(recs) != 0 {
		t.Fatalf("healthy repair journaled %+v", recs)
	}
	if target, err := os.Readlink(f.source); err != nil || target != f.external {
		t.Fatalf("healthy link changed: %q %v", target, err)
	}
}

func TestTUIRepairCancelChangesNothing(t *testing.T) {
	f := newRepairFixture(t).withDanglingLink(t)
	f.register(t)
	a, _ := repairApp(t, f)

	a.Update(openRepairPreview(t, a))
	// esc is the shared back key: it leaves the preview without acting.
	a.Update(tea.KeyMsg{Type: tea.KeyEscape})
	if a.screen != screenList {
		t.Fatalf("esc must cancel back to the list, got %v", a.screen)
	}
	if recs := loadJournal(t); len(recs) != 0 {
		t.Fatalf("cancelled repair journaled %+v", recs)
	}
	if reg, _ := registry.Load(); len(reg.Entries) != 1 {
		t.Fatalf("cancelled repair changed the registry: %+v", reg.Entries)
	}
	if target, err := os.Readlink(f.source); err != nil || target != f.external+"-gone" {
		t.Fatalf("cancelled repair changed the source link: %q %v", target, err)
	}
}

func TestTUIApplyRepairRefusesOccupiedSource(t *testing.T) {
	f := newRepairFixture(t).withOccupiedSource(t)
	entry := f.register(t)

	repaired, err := applyRepair(entry)
	if err == nil || repaired != nil {
		t.Fatalf("occupied source must be refused, got %+v %v", repaired, err)
	}
	if !strings.Contains(err.Error(), "ambiguous") || !strings.Contains(err.Error(), "two candidate copies") {
		t.Fatalf("refusal = %v, want the ambiguous refusal", err)
	}
	// The user's real directory is byte-for-byte intact and unlinked from
	// nothing.
	got, err := os.ReadFile(filepath.Join(f.source, "user-file.txt"))
	if err != nil || string(got) != "user bytes" {
		t.Fatalf("user data at the source changed: %q %v", got, err)
	}
	if recs := loadJournal(t); len(recs) != 0 {
		t.Fatalf("refused repair journaled %+v", recs)
	}
}

func TestTUIApplyRepairRefusesOffline(t *testing.T) {
	f := newRepairFixture(t).withOfflineLink(t)
	// The recorded copy must be unreachable for offline: point the record
	// at the same unmounted /Volumes path the link text carries.
	entry := f.register(t)
	entry.ExternalPath = filepath.Join("/Volumes", "extmover-tui-offline-fixture", "extmover", "Assets")
	if _, err := registry.Mutate(func(r *registry.Registry) error {
		cur := r.FindByID(entry.ID)
		cur.ExternalPath = entry.ExternalPath
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	repaired, err := applyRepair(entry)
	if err == nil || repaired != nil {
		t.Fatalf("offline entry must be refused, got %+v %v", repaired, err)
	}
	if !strings.Contains(err.Error(), "offline") {
		t.Fatalf("refusal = %v, want the offline refusal", err)
	}
	if recs := loadJournal(t); len(recs) != 0 {
		t.Fatalf("refused repair journaled %+v", recs)
	}
}

// TestTUIApplyRepairRefusesAfterInterveningReplacement pins the fresh
// guard: the preview saw a relinkable broken link, but by confirm time a
// real directory sits at the source — the in-transaction classification
// refuses, and the directory's bytes survive.
func TestTUIApplyRepairRefusesAfterInterveningReplacement(t *testing.T) {
	f := newRepairFixture(t).withDanglingLink(t)
	entry := f.register(t)
	a, _ := repairApp(t, f)

	msg := openRepairPreview(t, a)
	if msg.plan.State != status.RepairLinkBroken {
		t.Fatalf("preview state = %q, want link-broken", msg.plan.State)
	}

	// Between preview and confirm, the user puts a real directory at the
	// source path.
	if err := os.Remove(f.source); err != nil {
		t.Fatal(err)
	}
	f = f.withOccupiedSource(t)

	repaired, err := applyRepair(entry)
	if err == nil || repaired != nil {
		t.Fatalf("replaced source must be refused, got %+v %v", repaired, err)
	}
	if !strings.Contains(err.Error(), "ambiguous") {
		t.Fatalf("refusal = %v, want the ambiguous refusal", err)
	}
	got, err := os.ReadFile(filepath.Join(f.source, "user-file.txt"))
	if err != nil || string(got) != "user bytes" {
		t.Fatalf("user data placed after the preview changed: %q %v", got, err)
	}
	if recs := loadJournal(t); len(recs) != 0 {
		t.Fatalf("refused repair journaled %+v", recs)
	}
}

func TestTUIApplyRepairRefusesMissingEntry(t *testing.T) {
	f := newRepairFixture(t).withDanglingLink(t)
	ghost := &registry.Entry{
		ID:           "E-ghost",
		Source:       f.source,
		ExternalPath: f.external,
		DiskUUID:     "V-TUI-FIXTURE",
	}
	if repaired, err := applyRepair(ghost); err == nil || repaired != nil {
		t.Fatalf("missing entry must be refused, got %+v %v", repaired, err)
	} else if !strings.Contains(err.Error(), "entry no longer in registry") {
		t.Fatalf("refusal = %v, want the missing-entry refusal", err)
	}
	if recs := loadJournal(t); len(recs) != 0 {
		t.Fatalf("refused repair journaled %+v", recs)
	}
}

// TestTUIRepairFailureKeepsDataAndJournalsNothing makes mover.Repair fail
// after the guard passes (an unwritable source directory), so the failure
// path — no journal, no registry change, truthful error — is exercised.
func TestTUIRepairFailureKeepsDataAndJournalsNothing(t *testing.T) {
	f := newRepairFixture(t) // source missing entirely: link-broken, confirmable
	entry := f.register(t)

	parent := filepath.Dir(f.source)
	if err := os.Chmod(parent, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(parent, 0o700) })

	repaired, err := applyRepair(entry)
	if err == nil || repaired != nil {
		t.Fatalf("failing repair must report an error, got %+v %v", repaired, err)
	}
	if strings.Contains(err.Error(), "repair refused") {
		t.Fatalf("the guard must pass here; the failure must come from the relink, got %v", err)
	}
	if recs := loadJournal(t); len(recs) != 0 {
		t.Fatalf("failed repair journaled %+v", recs)
	}
	if reg, _ := registry.Load(); reg.FindByID(entry.ID) == nil ||
		reg.FindByID(entry.ID).ExternalPath != f.external {
		t.Fatalf("failed repair changed the registry: %+v", reg.Entries)
	}
	if got, err := os.ReadFile(f.external); err != nil || string(got) != f.payload {
		t.Fatalf("external payload changed: %q %v", got, err)
	}
}

func TestTUIRepairPreviewErrorStaysOnList(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	a := newTestApp()
	a.Update(startRepairMsg{entry: &registry.Entry{ID: "E-x", Source: "/gone"}, err: fmt.Errorf("registry unreadable")})
	if a.screen != screenList {
		t.Fatalf("screen = %v, want the list after a preview error", a.screen)
	}
	if a.errMsg == "" {
		t.Fatal("the preview error must be reported in the footer")
	}
	if recs := loadJournal(t); len(recs) != 0 {
		t.Fatalf("errored preview journaled %+v", recs)
	}
}

// TestTUIRepairPreviewSmallLayoutTruncatesPaths renders the preview at a
// narrow width: long paths truncate with an ellipsis instead of overflowing
// the window. The header and footer are the app's fixed chrome and are not
// part of this check; the repair body must fit.
func TestTUIRepairPreviewSmallLayoutTruncatesPaths(t *testing.T) {
	f := newRepairFixture(t).withDanglingLink(t)
	f.register(t)
	a, _ := repairApp(t, f)

	msg := openRepairPreview(t, a)
	a.Update(msg)
	a.Update(tea.WindowSizeMsg{Width: 40, Height: 20})
	body := a.repair.view()
	if !strings.Contains(body, "…") {
		t.Fatalf("narrow preview must truncate long paths, got:\n%s", body)
	}
	lines := strings.Split(body, "\n")
	for i, line := range lines {
		if i == 0 {
			// The title is the screen's fixed label; path lines are what
			// must adapt to the window.
			continue
		}
		if w := lipgloss.Width(line); w > 40 {
			t.Fatalf("preview line exceeds the 40-cell width (%d): %q", w, line)
		}
	}
}

func reflectPaths(got []string, want ...string) bool {
	if len(got) != len(want) {
		return false
	}
	for i := range got {
		if got[i] != want[i] {
			return false
		}
	}
	return true
}
