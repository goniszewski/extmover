package ui

import (
	"testing"

	"extmover/internal/disks"
	"extmover/internal/registry"
)

// The TUI move flow must honor the registry's DefaultDiskUUID the way the
// CLI's selectMoveVolume does: when the default disk is mounted and present
// in the list, the move model's cursor starts on it instead of index 0.

func moveDiskFixture() []disks.Volume {
	return []disks.Volume{
		{UUID: "V-1", Name: "First", MountPoint: "/Volumes/First", FreeBytes: 1 << 30, TotalBytes: 2 << 30},
		{UUID: "V-2", Name: "Second", MountPoint: "/Volumes/Second", FreeBytes: 1 << 30, TotalBytes: 2 << 30},
	}
}

func TestMoveModelPreselectsDefaultDisk(t *testing.T) {
	vols := moveDiskFixture()
	reg := &registry.Registry{Version: 1, DefaultDiskUUID: "V-2", Entries: []*registry.Entry{}}

	m := newMoveModel(vols, reg)
	if got := m.diskList.Index(); got != 1 {
		t.Fatalf("disk list cursor = %d, want the default disk at index 1", got)
	}
	item, ok := m.diskList.SelectedItem().(diskItem)
	if !ok {
		t.Fatalf("selected item = %T, want diskItem", m.diskList.SelectedItem())
	}
	if item.vol.UUID != "V-2" {
		t.Fatalf("selected disk = %q, want the default %q", item.vol.UUID, "V-2")
	}
}

func TestMoveModelDefaultDiskNotMountedKeepsFirstCursor(t *testing.T) {
	vols := moveDiskFixture()

	// A default whose disk is not among the mounted volumes must not move
	// the cursor or panic; the first volume stays selected.
	reg := &registry.Registry{Version: 1, DefaultDiskUUID: "V-gone", Entries: []*registry.Entry{}}
	m := newMoveModel(vols, reg)
	if got := m.diskList.Index(); got != 0 {
		t.Fatalf("cursor = %d with an unmounted default, want 0", got)
	}

	// No default at all: same first-volume cursor as before.
	m = newMoveModel(vols, &registry.Registry{Version: 1, Entries: []*registry.Entry{}})
	if got := m.diskList.Index(); got != 0 {
		t.Fatalf("cursor = %d with no default, want 0", got)
	}

	// A nil registry (load failed) must not panic either.
	m = newMoveModel(vols, nil)
	if got := m.diskList.Index(); got != 0 {
		t.Fatalf("cursor = %d with nil registry, want 0", got)
	}
}
