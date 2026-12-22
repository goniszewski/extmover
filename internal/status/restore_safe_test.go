package status

import (
	"os"
	"path/filepath"
	"testing"

	"extmover/internal/registry"
)

// Regression tests for the restore-safety gate: RestoreSafe used to be
// true for any symlink with a reachable external copy, even one retargeted
// at a foreign path. The engine's Restore now refuses such links (mover
// ErrLinkRetargeted), so the gate must not advertise them either — the UI
// and the engine must never disagree about what may run.

func TestRestoreSafeGateMatchesEngineRefusals(t *testing.T) {
	pinClock(t)

	tests := []struct {
		name           string
		setup          func(t *testing.T, root string) *registry.Entry
		wantStatus     Status
		wantRestore    bool
		wantRepairSafe bool
	}{
		{
			name: "healthy recorded link is restore-safe",
			setup: func(t *testing.T, root string) *registry.Entry {
				ext := filepath.Join(root, "TestDisk", "extmover", "item")
				mustWrite(t, ext, "data")
				src := filepath.Join(root, "item")
				mustSymlink(t, ext, src)
				return &registry.Entry{Source: src, ExternalPath: ext, DiskUUID: diskUUID, DiskName: "TestDisk"}
			},
			wantStatus:     StatusOK,
			wantRestore:    true,
			wantRepairSafe: true,
		},
		{
			name: "retargeted link is not restore-safe but is repairable",
			setup: func(t *testing.T, root string) *registry.Entry {
				ext := filepath.Join(root, "TestDisk", "extmover", "item")
				mustWrite(t, ext, "data")
				foreign := filepath.Join(root, "foreign")
				mustWrite(t, foreign, "foreign")
				src := filepath.Join(root, "item")
				mustSymlink(t, foreign, src)
				return &registry.Entry{Source: src, ExternalPath: ext, DiskUUID: diskUUID, DiskName: "TestDisk"}
			},
			wantStatus:     StatusBrokenSymlink,
			wantRestore:    false,
			wantRepairSafe: true,
		},
		{
			name: "relative link resolving to the copy is ok but not restore-safe",
			setup: func(t *testing.T, root string) *registry.Entry {
				ext := filepath.Join(root, "TestDisk", "extmover", "item")
				mustWrite(t, ext, "data")
				if err := os.MkdirAll(filepath.Join(root, "work"), 0o755); err != nil {
					t.Fatal(err)
				}
				src := filepath.Join(root, "work", "item")
				mustSymlink(t, "../TestDisk/extmover/item", src)
				return &registry.Entry{Source: src, ExternalPath: ext, DiskUUID: diskUUID}
			},
			// Classification stays lenient (the link does resolve to the
			// recorded copy), but the strict restore gate and the engine
			// both refuse: repair re-points it first.
			wantStatus:     StatusOK,
			wantRestore:    false,
			wantRepairSafe: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			root := t.TempDir()
			e := tt.setup(t, root)
			m := Evaluate(e, mountedVolume(root))
			if m.Status != tt.wantStatus {
				t.Errorf("status = %q, want %q", m.Status, tt.wantStatus)
			}
			if m.RestoreSafe != tt.wantRestore {
				t.Errorf("RestoreSafe = %v, want %v", m.RestoreSafe, tt.wantRestore)
			}
			if m.RepairSafe != tt.wantRepairSafe {
				t.Errorf("RepairSafe = %v, want %v", m.RepairSafe, tt.wantRepairSafe)
			}
		})
	}
}
