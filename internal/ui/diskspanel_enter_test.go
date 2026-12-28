package ui

import (
	"strings"
	"testing"

	"extmover/internal/disks"
	"extmover/internal/registry"
)

// The disks panel's enter key must resolve the row under the cursor through
// rowUUIDs (mounted rows first, then registered-but-unmounted rows): an
// unmounted row explains why nothing happened instead of silently no-oping,
// and a successful default-set gives footer feedback.

func disksPanelFixture(t *testing.T) (disksPanelModel, *App) {
	t.Helper()
	inTempHome(t)

	mounted := disks.Volume{
		UUID:       "V-mounted",
		Name:       "Mounted",
		MountPoint: "/Volumes/Mounted",
		FreeBytes:  1 << 30,
		TotalBytes: 2 << 30,
	}
	// A registered entry on a disk that is not mounted adds the second,
	// unmounted row.
	gone := &registry.Entry{
		ID:           "E-gone",
		Source:       "/Users/demo/Project",
		ExternalPath: "/Volumes/Gone/extmover/Project",
		DiskUUID:     "V-gone",
		DiskName:     "Gone",
	}
	if _, err := registry.Mutate(func(r *registry.Registry) error {
		r.AddIfNew(gone)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	reg, err := registry.Load()
	if err != nil {
		t.Fatal(err)
	}

	m := newDisksPanelModel([]disks.Volume{mounted}, reg)
	if len(m.rowUUIDs) != 2 || m.rowUUIDs[0] != "V-mounted" || m.rowUUIDs[1] != "V-gone" {
		t.Fatalf("rowUUIDs = %v, want [V-mounted V-gone]", m.rowUUIDs)
	}
	return m, newTestApp()
}

func TestDisksPanelEnterOnUnmountedRowExplains(t *testing.T) {
	m, app := disksPanelFixture(t)

	// Cursor on the unmounted row: enter explains why nothing happened.
	m.table.SetCursor(1)
	m, _ = m.update(enterKey(), app)
	if !strings.Contains(app.errMsg, "not mounted") {
		t.Fatalf("footer = %q, want an explanation that the disk is not mounted", app.errMsg)
	}
	if !strings.Contains(app.errMsg, "Gone") {
		t.Fatalf("footer = %q, want it to name the row's disk", app.errMsg)
	}
	// Nothing was persisted.
	if reg, _ := registry.Load(); reg.DefaultDiskUUID != "" {
		t.Fatalf("unmounted row set DefaultDiskUUID = %q, want empty", reg.DefaultDiskUUID)
	}
}

func TestDisksPanelEnterOnMountedRowSetsDefaultWithFeedback(t *testing.T) {
	m, app := disksPanelFixture(t)

	// Cursor on the mounted row: enter sets the default and says so.
	m.table.SetCursor(0)
	m, _ = m.update(enterKey(), app)
	if app.errMsg != "" {
		t.Fatalf("footer error = %q, want none", app.errMsg)
	}
	if !strings.Contains(app.status, "Mounted") {
		t.Fatalf("footer status = %q, want success feedback naming the disk", app.status)
	}
	reg, err := registry.Load()
	if err != nil {
		t.Fatal(err)
	}
	if reg.DefaultDiskUUID != "V-mounted" {
		t.Fatalf("DefaultDiskUUID = %q, want V-mounted", reg.DefaultDiskUUID)
	}
}
