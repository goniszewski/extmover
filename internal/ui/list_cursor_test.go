package ui

import (
	"testing"

	"extmover/internal/registry"
)

func cursorFixture(ids ...string) *registry.Registry {
	reg := &registry.Registry{Version: 1}
	for _, id := range ids {
		reg.Entries = append(reg.Entries, &registry.Entry{ID: id, Source: "/tmp/extmover-cursor-fixture/" + id})
	}
	return reg
}

// bubbles' SetRows leaves the cursor index untouched, so shrinking the rows
// past the cursor highlights nothing and r/f silently do nothing.
func TestApplyFilterClampsCursorToLastRow(t *testing.T) {
	m := newListModel()
	m.setEntries(cursorFixture("e0", "e1", "e2"), nil)
	m.table.SetCursor(2)

	m.setEntries(cursorFixture("e0", "e1"), nil)

	if got := m.table.Cursor(); got != 1 {
		t.Errorf("after shrinking 3 rows to 2, cursor = %d, want 1 (last real row)", got)
	}
	if m.selectedEntry() == nil {
		t.Errorf("selectedEntry() = nil after the shrink; no row is highlighted")
	}
}

// A refresh can reorder the rows; the cursor must follow the selected
// entry's ID, not its old row index.
func TestApplyFilterKeepsSelectedEntryAcrossReorder(t *testing.T) {
	m := newListModel()
	m.setEntries(cursorFixture("e0", "e1", "e2"), nil)
	m.table.SetCursor(2)

	m.setEntries(cursorFixture("e2", "e0", "e1"), nil)

	got := m.selectedEntry()
	if got == nil || got.ID != "e2" {
		t.Errorf("selectedEntry() = %v, want entry e2 after the reorder", got)
	}
	if got := m.table.Cursor(); got != 0 {
		t.Errorf("cursor = %d, want 0 (e2's new row)", got)
	}
}

// Narrowing the rows until the selected entry drops out must still leave
// the cursor on a real row, and an empty list must not panic.
func TestApplyFilterClampsWhenSelectionFilteredOut(t *testing.T) {
	m := newListModel()
	m.setEntries(cursorFixture("e0", "e1", "e2"), nil)
	m.table.SetCursor(1)

	m.setEntries(cursorFixture("e0", "e2"), nil)

	if got := m.table.Cursor(); got != 1 {
		t.Errorf("cursor = %d, want 1 after the selected middle row vanished", got)
	}
	if m.selectedEntry() == nil {
		t.Errorf("selectedEntry() = nil; the cursor fell off the list")
	}

	m.setEntries(cursorFixture(), nil)
	if m.selectedEntry() != nil {
		t.Errorf("selectedEntry() = %v, want nil for an empty list", m.selectedEntry())
	}

	m.setEntries(cursorFixture("e0"), nil)
	if m.selectedEntry() == nil {
		t.Errorf("selectedEntry() = nil after the list regained a row")
	}
}
