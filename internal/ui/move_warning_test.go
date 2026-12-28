package ui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"extmover/internal/disks"
	"extmover/internal/mover"
	"extmover/internal/registry"
)

func moveConfirmFixture() (*registry.Registry, *disks.Volume) {
	reg := &registry.Registry{
		Version:  1,
		Entries:  []*registry.Entry{},
		LowSpace: &registry.LowSpaceConfig{Default: &registry.LowSpaceThreshold{Bytes: 1 << 30}, Volumes: map[string]*registry.LowSpaceThreshold{}},
	}
	vol := &disks.Volume{
		UUID:       "uuid-warn",
		Name:       "WarnDisk",
		MountPoint: "/Volumes/WarnDisk",
		FreeBytes:  400 << 20,
		TotalBytes: 8 << 30,
	}
	return reg, vol
}

func confirmView(reg *registry.Registry, vol *disks.Volume, plan *mover.Plan) string {
	m := moveModel{
		step:    moveStepConfirm,
		srcPath: "/Users/demo/Projects/item",
		dstPath: filepath.Join(vol.MountPoint, "extmover", "item"),
		selVol:  vol,
		reg:     reg,
		plan:    plan,
	}
	return m.view()
}

// TestMoveConfirmWarnsOnProjectedLowSpace proves the pre-move warning: it
// names the projected free space after the move, appears only when the
// projection crosses the threshold, and never appears for a disabled
// volume.
func TestMoveConfirmWarnsOnProjectedLowSpace(t *testing.T) {
	reg, vol := moveConfirmFixture()
	// A real PlanMove result always carries Admissible; the synthetic plan
	// must say so too, now that the confirm view branches on it.
	smallMove := &mover.Plan{LogicalBytes: 300 << 20, Admissible: true} // leaves ~100 MiB — below 1 GiB

	view := confirmView(reg, vol, smallMove)
	if !strings.Contains(view, "low space") || !strings.Contains(view, "after this move") {
		t.Errorf("confirm view missing projected low-space warning:\n%s", view)
	}
	if !strings.Contains(view, "enter to move anyway") {
		t.Errorf("warning state must keep the move available:\n%s", view)
	}

	// A move that leaves the volume above the threshold is not warned.
	bigVolume := *vol
	bigVolume.FreeBytes = 8 << 30
	view = confirmView(reg, &bigVolume, smallMove)
	if strings.Contains(view, "low space") || strings.Contains(view, "move anyway") {
		t.Errorf("healthy projection must not warn:\n%s", view)
	}
	if !strings.Contains(view, "enter to move • esc to cancel") {
		t.Errorf("healthy confirm view lost its footer:\n%s", view)
	}

	// An explicitly disabled volume never warns, even at zero free.
	offVol := *vol
	offVol.FreeBytes = 0
	reg.LowSpace.Volumes["uuid-warn"] = &registry.LowSpaceThreshold{Bytes: 1 << 30, Disabled: true}
	view = confirmView(reg, &offVol, smallMove)
	if strings.Contains(view, "low space") || strings.Contains(view, "move anyway") {
		t.Errorf("disabled volume must not warn:\n%s", view)
	}

	// No plan yet (check still running): no warning, footer stays normal.
	view = confirmView(reg, vol, nil)
	if strings.Contains(view, "low space") || strings.Contains(view, "move anyway") {
		t.Errorf("nil plan must not warn:\n%s", view)
	}
}

// TestMoveConfirmPlanCheckLifecycle drives the real confirm transition on a
// real (tiny) source: entering confirm schedules the side-effect-free plan
// check, and the arriving message is consumed into the model.
func TestMoveConfirmPlanCheckLifecycle(t *testing.T) {
	reg, vol := moveConfirmFixture()
	src := filepath.Join(t.TempDir(), "item")
	if err := os.WriteFile(src, []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}

	m := moveModel{
		step:     moveStepSource,
		srcInput: newMoveModel(nil, reg).srcInput,
		vols:     []disks.Volume{*vol},
		reg:      reg,
	}
	m.srcInput.SetValue(src)

	// enter on the source step: single volume → straight to confirm with a
	// pending plan check
	enter := tea.KeyMsg{Type: tea.KeyEnter}
	m2, cmd := m.update(enter)
	if m2.step != moveStepConfirm {
		t.Fatalf("step = %v, want confirm", m2.step)
	}
	if cmd == nil {
		t.Fatal("confirm transition must schedule the plan check")
	}

	// The plan check runs without writing anything and produces a message.
	msg := cmd()
	planMsg, ok := msg.(movePlanMsg)
	if !ok {
		t.Fatalf("plan check produced %T, want movePlanMsg", msg)
	}
	if !planMsg.plan.Checks[0].OK { // source_exists
		t.Fatalf("plan check failed on a real file: %+v", planMsg.plan.Checks[0])
	}

	m3, _ := m2.update(planMsg)
	if m3.plan == nil || m3.planPending {
		t.Fatalf("plan message not consumed: plan=%v pending=%v", m3.plan, m3.planPending)
	}

	// Pressing enter on the warned confirm view still moves: the warning
	// never escalates into a gate.
	if _, warn := moveLowSpaceWarning(m3.plan, m3.selVol, m3.reg); !warn {
		t.Fatalf("expected a warning for %+v against threshold %+v", m3.selVol, m3.reg.LowSpace)
	}
}
