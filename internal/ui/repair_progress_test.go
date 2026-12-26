package ui

import (
	"strings"
	"testing"

	"extmover/internal/registry"
	"extmover/internal/status"
)

// During repairStepProgress the relink is actually running, so the screen
// must show a busy indication — not the read-only preview's "nothing
// written yet" title and "enter to relink" hint, which are false while the
// relink is in flight.

func TestTUIRepairProgressStepRendersBusyNotPreview(t *testing.T) {
	entry := &registry.Entry{ID: "E-busy", Source: "/Users/demo/Projects/Assets"}
	plan := status.RepairPlanEntry{
		Actions: []status.RepairAction{{
			Action:    status.ActionRecreateLink,
			Available: true,
			Paths:     []string{"/Users/demo/Projects/Assets", "/Volumes/ext/extmover/Assets"},
		}},
	}
	m := newRepairModel(entry, plan)

	// The preview step keeps its read-only framing.
	if view := m.view(); !strings.Contains(view, "read-only preview") {
		t.Fatalf("preview view must keep its read-only title, got:\n%s", view)
	}

	// Confirm transitions to the progress step. The returned command is
	// deliberately not run: it would perform a real relink.
	m2, cmd := m.update(enterKey())
	if cmd == nil {
		t.Fatal("enter on a confirmable preview must start the repair")
	}
	if m2.step != repairStepProgress {
		t.Fatalf("step = %v, want repairStepProgress", m2.step)
	}

	view := m2.view()
	if strings.Contains(view, "read-only preview") || strings.Contains(view, "nothing written yet") {
		t.Fatalf("progress view still renders the preview text:\n%s", view)
	}
	if strings.Contains(view, "enter to relink") {
		t.Fatalf("progress view still invites a confirm:\n%s", view)
	}
	if !strings.Contains(view, "Relinking") {
		t.Fatalf("progress view must show a busy indication, got:\n%s", view)
	}
	if !strings.Contains(view, entry.Source) {
		t.Fatalf("progress view must name the entry being relinked, got:\n%s", view)
	}
}
