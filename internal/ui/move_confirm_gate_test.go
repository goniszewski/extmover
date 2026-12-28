package ui

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"extmover/internal/disks"
	"extmover/internal/mover"
	"extmover/internal/registry"
)

// The move confirm step must be a gate, not a formality: failed preflight
// checks are rendered on the confirm screen, and enter refuses to start an
// inadmissible move instead of failing later inside mover.Move.

// TestMoveConfirmRendersFailedChecksAndRefuses pins an inadmissible plan
// (the destination already exists), drives the confirm step through the
// model's own preflight command, and asserts the view names the failed
// check and enter does not start the move.
func TestMoveConfirmRendersFailedChecksAndRefuses(t *testing.T) {
	reg, _ := moveConfirmFixture()
	mount := t.TempDir()
	vol := &disks.Volume{
		UUID:       "uuid-gate",
		Name:       "GateDisk",
		MountPoint: mount,
		FreeBytes:  8 << 30,
		TotalBytes: 8 << 30,
	}

	src := filepath.Join(t.TempDir(), "item")
	if err := os.WriteFile(src, []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	// The destination already exists, so destination_free fails.
	dst := defaultDest(src, mount)
	if err := os.MkdirAll(dst, 0o755); err != nil {
		t.Fatal(err)
	}

	m := moveModel{
		step:    moveStepConfirm,
		srcPath: src,
		dstPath: dst,
		selVol:  vol,
		reg:     reg,
	}

	// The model's own side-effect-free preflight command produces the plan.
	msg, ok := m.doPlanCheck()().(movePlanMsg)
	if !ok {
		t.Fatalf("doPlanCheck produced %T, want movePlanMsg", m.doPlanCheck()())
	}
	if msg.plan.Admissible {
		t.Fatal("a plan whose destination exists must be inadmissible")
	}

	m2, _ := m.update(msg)
	view := m2.view()
	if !strings.Contains(view, "destination_free") && !strings.Contains(view, "destination already exists") {
		t.Fatalf("confirm view must name the failed check, got:\n%s", view)
	}
	if strings.Contains(view, "enter to move") {
		t.Fatalf("a refused confirm view must not invite the move, got:\n%s", view)
	}

	// enter must not start the move; the move operation is spied so any
	// start would be caught.
	spyCalled := false
	origOp := moveOp
	moveOp = func(mover.MoveOptions) (*registry.Entry, error) {
		spyCalled = true
		return nil, fmt.Errorf("spy")
	}
	t.Cleanup(func() { moveOp = origOp })

	m3, cmd := m2.update(enterKey())
	if m3.step != moveStepConfirm {
		t.Fatalf("enter on an inadmissible plan reached step %v, want confirm", m3.step)
	}
	if spyCalled {
		t.Fatal("enter on an inadmissible plan started the move")
	}
	// The refusal surfaces as a footer notice naming the failed check.
	if cmd == nil {
		t.Fatal("a refused enter must produce a footer notice")
	}
	notice, ok := cmd().(noticeMsg)
	if !ok {
		t.Fatalf("refused enter produced %T, want noticeMsg", cmd())
	}
	if !notice.isErr || !strings.Contains(notice.text, "destination_free") {
		t.Fatalf("notice = %+v, want an error naming the failed check", notice)
	}
}

// TestMoveConfirmEnterStartsAdmissibleMove is the positive control: an
// admissible plan still starts the move on enter. The source path does not
// exist, so the real mover.Move refuses at its own preflight before any
// write — the started operation touches nothing on disk.
func TestMoveConfirmEnterStartsAdmissibleMove(t *testing.T) {
	reg, vol := moveConfirmFixture()

	m := moveModel{
		step:    moveStepConfirm,
		srcPath: filepath.Join(t.TempDir(), "does-not-exist"),
		dstPath: filepath.Join(vol.MountPoint, "extmover", "item"),
		selVol:  vol,
		reg:     reg,
		plan: &mover.Plan{
			Admissible: true,
			Checks:     []mover.PlanCheck{{Name: "source_exists", OK: true}},
		},
	}
	m2, cmd := m.update(enterKey())
	if m2.step != moveStepProgress {
		t.Fatalf("enter on an admissible plan must start the move, step = %v", m2.step)
	}
	if cmd == nil {
		t.Fatal("enter on an admissible plan must return the progress stream command")
	}
}

// TestMoveConfirmEnterWaitsForPendingPlan pins the pending-preflight case:
// enter before the plan check returns refuses with an explanation rather
// than starting the move blind.
func TestMoveConfirmEnterWaitsForPendingPlan(t *testing.T) {
	reg, vol := moveConfirmFixture()
	m := moveModel{
		step:    moveStepConfirm,
		srcPath: "/Users/demo/Projects/item",
		dstPath: filepath.Join(vol.MountPoint, "extmover", "item"),
		selVol:  vol,
		reg:     reg,
		// plan nil: the preflight command has not delivered yet.
	}
	m2, cmd := m.update(enterKey())
	if m2.step != moveStepConfirm {
		t.Fatalf("enter with a pending plan reached step %v, want confirm", m2.step)
	}
	if cmd != nil {
		t.Fatal("enter with a pending plan must not start anything")
	}
	if !strings.Contains(m2.view(), "still running") {
		t.Fatalf("pending-plan view must explain the wait, got:\n%s", m2.view())
	}
}
