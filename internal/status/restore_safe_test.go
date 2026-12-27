package status

import (
	"os"
	"path/filepath"
	"strings"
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

// TestRestoreSafeGateRefusesMarkerResidue pins the fresh-review finding:
// a crashed restore leaves <source>.restore-tmp behind, and the gate used
// to keep advertising restore-safe — sending the TUI user through a
// confirm screen and a progress run into the engine's runtime refusal.
// The read model now refuses on the same marker residue the engine's
// foreign-marker scan refuses on, with a one-line reason GUIs surface
// verbatim.
func TestRestoreSafeGateRefusesMarkerResidue(t *testing.T) {
	pinClock(t)
	for _, suffix := range []string{".restore-tmp", ".undo-tmp"} {
		t.Run(suffix, func(t *testing.T) {
			root := t.TempDir()
			ext := filepath.Join(root, "TestDisk", "extmover", "item")
			mustWrite(t, ext, "data")
			src := filepath.Join(root, "item")
			mustSymlink(t, ext, src)
			// Crashed-operation residue beside the source.
			if err := os.MkdirAll(src+suffix, 0o700); err != nil {
				t.Fatal(err)
			}
			e := &registry.Entry{Source: src, ExternalPath: ext, DiskUUID: diskUUID, DiskName: "TestDisk"}

			m := Evaluate(e, mountedVolume(root))
			if m.RestoreSafe {
				t.Errorf("RestoreSafe = true with %s residue present; the engine refuses this at runtime", suffix)
			}
			if m.RestoreRefusal == "" {
				t.Error("RestoreRefusal is empty; the GUI has no reason to surface")
			}
			if !strings.Contains(m.RestoreRefusal, src+suffix) {
				t.Errorf("RestoreRefusal = %q, want it to name the residue path", m.RestoreRefusal)
			}
		})
	}

	// Negative control within the same test: without residue the same
	// entry is restore-safe and carries no refusal reason.
	root := t.TempDir()
	ext := filepath.Join(root, "TestDisk", "extmover", "item")
	mustWrite(t, ext, "data")
	src := filepath.Join(root, "item")
	mustSymlink(t, ext, src)
	e := &registry.Entry{Source: src, ExternalPath: ext, DiskUUID: diskUUID, DiskName: "TestDisk"}
	m := Evaluate(e, mountedVolume(root))
	if !m.RestoreSafe {
		t.Error("RestoreSafe = false for a healthy entry without residue")
	}
	if m.RestoreRefusal != "" {
		t.Errorf("RestoreRefusal = %q for a healthy entry, want empty", m.RestoreRefusal)
	}
}

// TestRestoreSafeGateRefusesVolumeRootExternal pins that an entry whose
// recorded external path is a volume root — which the engine refuses
// before any write — is not advertised as restore-safe by the read model.
func TestRestoreSafeGateRefusesVolumeRootExternal(t *testing.T) {
	pinClock(t)
	root := t.TempDir()
	ext := filepath.Join(root, "TestDisk", "extmover", "item")
	mustWrite(t, ext, "data")
	src := filepath.Join(root, "item")
	mustSymlink(t, ext, src)

	prev := volumeRootPath
	volumeRootPath = func(path string) bool { return path == ext }
	t.Cleanup(func() { volumeRootPath = prev })

	e := &registry.Entry{Source: src, ExternalPath: ext, DiskUUID: diskUUID, DiskName: "TestDisk"}
	m := Evaluate(e, mountedVolume(root))
	if m.RestoreSafe {
		t.Error("RestoreSafe = true for a volume-root external path; the engine refuses this before any write")
	}
	if !strings.Contains(m.RestoreRefusal, "volume root") {
		t.Errorf("RestoreRefusal = %q, want it to name the volume-root refusal", m.RestoreRefusal)
	}
}
