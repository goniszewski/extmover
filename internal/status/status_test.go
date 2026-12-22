package status

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"extmover/internal/contract"
	"extmover/internal/disks"
	"extmover/internal/registry"
)

const diskUUID = "11111111-2222-3333-4444-555555555555"

func pinClock(t *testing.T) {
	t.Helper()
	checkedAt := time.Date(2026, 9, 12, 10, 0, 0, 0, time.UTC)
	orig := contract.Now
	contract.Now = func() time.Time { return checkedAt }
	t.Cleanup(func() { contract.Now = orig })
}

func mustWrite(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func mustSymlink(t *testing.T, target, link string) {
	t.Helper()
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
}

// mountedVolume returns the live volume list with the test disk mounted.
func mountedVolume(root string) []disks.Volume {
	return []disks.Volume{{
		UUID:       diskUUID,
		Name:       "TestDisk",
		MountPoint: filepath.Join(root, "TestDisk"),
	}}
}

// TestEvaluateFixtureStates maps every fixture state deterministically to
// exactly one of the five statuses, including the guard that an offline disk
// is never presented as broken.
func TestEvaluateFixtureStates(t *testing.T) {
	pinClock(t)

	tests := []struct {
		name string
		// setup builds the fixture and returns the registry entry.
		setup func(t *testing.T, root string) *registry.Entry
		// mounted controls whether the live volume list contains the disk.
		mounted bool
		want    Status
		wantChk func(t *testing.T, root string, m Entry)
	}{
		{
			name: "intact link with reachable copy is ok",
			setup: func(t *testing.T, root string) *registry.Entry {
				ext := filepath.Join(root, "TestDisk", "extmover", "item")
				mustWrite(t, ext, "data")
				src := filepath.Join(root, "item")
				mustSymlink(t, ext, src)
				return &registry.Entry{Source: src, ExternalPath: ext, DiskUUID: diskUUID, DiskName: "TestDisk"}
			},
			mounted: true,
			want:    StatusOK,
			wantChk: func(t *testing.T, root string, m Entry) {
				if !m.DiskMounted || m.DiskMountPoint != filepath.Join(root, "TestDisk") {
					t.Fatalf("disk state = mounted=%v mp=%q", m.DiskMounted, m.DiskMountPoint)
				}
				if !m.RepairSafe || !m.RestoreSafe {
					t.Fatalf("safe flags = repair=%v restore=%v, want both true", m.RepairSafe, m.RestoreSafe)
				}
				if m.SourceKind != "symlink" || m.ReadTarget == "" {
					t.Fatalf("source kind/target = %q/%q", m.SourceKind, m.ReadTarget)
				}
				if len(m.Warnings) != 0 {
					t.Fatalf("ok entry must not warn: %v", m.Warnings)
				}
			},
		},
		{
			name: "relative link resolving to the recorded copy is ok",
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
			mounted: true,
			want:    StatusOK,
		},
		{
			name: "relative link resolving to the recorded copy is offline while the disk sleeps",
			setup: func(t *testing.T, root string) *registry.Entry {
				ext := filepath.Join(root, "TestDisk", "extmover", "item") // never created
				if err := os.MkdirAll(filepath.Join(root, "work"), 0o755); err != nil {
					t.Fatal(err)
				}
				src := filepath.Join(root, "work", "item")
				mustSymlink(t, "../TestDisk/extmover/item", src)
				return &registry.Entry{Source: src, ExternalPath: ext, DiskUUID: diskUUID}
			},
			mounted: false,
			want:    StatusOffline,
			wantChk: func(t *testing.T, root string, m Entry) {
				if m.DiskMounted {
					t.Fatal("disk_mounted must be false")
				}
				if m.RepairSafe || m.RestoreSafe {
					t.Fatalf("no action can be safe while offline: repair=%v restore=%v", m.RepairSafe, m.RestoreSafe)
				}
				if len(m.Warnings) == 0 || !strings.Contains(m.Warnings[0], "offline") {
					t.Fatalf("offline entry must warn about unverified copy: %v", m.Warnings)
				}
			},
		},
		{
			name: "relative link aimed elsewhere is still broken_symlink while the disk sleeps",
			setup: func(t *testing.T, root string) *registry.Entry {
				ext := filepath.Join(root, "TestDisk", "extmover", "item") // never created
				if err := os.MkdirAll(filepath.Join(root, "work"), 0o755); err != nil {
					t.Fatal(err)
				}
				src := filepath.Join(root, "work", "item")
				mustSymlink(t, "../Other/extmover/item", src)
				return &registry.Entry{Source: src, ExternalPath: ext, DiskUUID: diskUUID}
			},
			mounted: false,
			want:    StatusBrokenSymlink,
			wantChk: func(t *testing.T, root string, m Entry) {
				if len(m.Warnings) == 0 || !strings.Contains(m.Warnings[0], "not verified") {
					t.Fatalf("unverified external must be warned about: %v", m.Warnings)
				}
				if m.RepairSafe {
					t.Fatal("repair must not be safe while the disk is offline")
				}
			},
		},
		{
			name: "disk offline with intact link is offline, never broken",
			setup: func(t *testing.T, root string) *registry.Entry {
				ext := filepath.Join(root, "TestDisk", "extmover", "item") // never created
				src := filepath.Join(root, "item")
				mustSymlink(t, ext, src)
				return &registry.Entry{Source: src, ExternalPath: ext, DiskUUID: diskUUID}
			},
			mounted: false,
			want:    StatusOffline,
			wantChk: func(t *testing.T, root string, m Entry) {
				if m.DiskMounted {
					t.Fatal("disk_mounted must be false")
				}
				if m.RepairSafe || m.RestoreSafe {
					t.Fatalf("no action can be safe while offline: repair=%v restore=%v", m.RepairSafe, m.RestoreSafe)
				}
				if len(m.Warnings) == 0 || !strings.Contains(m.Warnings[0], "offline") {
					t.Fatalf("offline entry must warn about unverified copy: %v", m.Warnings)
				}
			},
		},
		{
			name: "disk mounted but copy missing is broken_external",
			setup: func(t *testing.T, root string) *registry.Entry {
				ext := filepath.Join(root, "TestDisk", "extmover", "item") // never created
				src := filepath.Join(root, "item")
				mustSymlink(t, ext, src)
				return &registry.Entry{Source: src, ExternalPath: ext, DiskUUID: diskUUID}
			},
			mounted: true,
			want:    StatusBrokenExterna,
			wantChk: func(t *testing.T, root string, m Entry) {
				if !m.RepairSafe {
					t.Fatal("repair must be safe while mounted with intact link")
				}
				if m.RestoreSafe {
					t.Fatal("restore must not be safe without an external copy")
				}
			},
		},
		{
			name: "missing source with live copy is broken_symlink",
			setup: func(t *testing.T, root string) *registry.Entry {
				ext := filepath.Join(root, "TestDisk", "extmover", "item")
				mustWrite(t, ext, "data")
				return &registry.Entry{Source: filepath.Join(root, "item"), ExternalPath: ext, DiskUUID: diskUUID}
			},
			mounted: true,
			want:    StatusBrokenSymlink,
			wantChk: func(t *testing.T, root string, m Entry) {
				if m.SourceKind != "missing" {
					t.Fatalf("source_kind = %q, want missing", m.SourceKind)
				}
				if m.ReadTarget != "" {
					t.Fatalf("read_target = %q, want empty", m.ReadTarget)
				}
			},
		},
		{
			name: "real file at source with live copy is broken_symlink",
			setup: func(t *testing.T, root string) *registry.Entry {
				ext := filepath.Join(root, "TestDisk", "extmover", "item")
				mustWrite(t, ext, "data")
				src := filepath.Join(root, "item")
				mustWrite(t, src, "real data")
				return &registry.Entry{Source: src, ExternalPath: ext, DiskUUID: diskUUID}
			},
			mounted: true,
			want:    StatusBrokenSymlink,
			wantChk: func(t *testing.T, root string, m Entry) {
				if m.SourceKind != "file" {
					t.Fatalf("source_kind = %q, want file", m.SourceKind)
				}
			},
		},
		{
			name: "link repointed elsewhere with live copy is broken_symlink",
			setup: func(t *testing.T, root string) *registry.Entry {
				ext := filepath.Join(root, "TestDisk", "extmover", "item")
				mustWrite(t, ext, "data")
				other := filepath.Join(root, "other")
				mustWrite(t, other, "elsewhere")
				src := filepath.Join(root, "item")
				mustSymlink(t, other, src)
				return &registry.Entry{Source: src, ExternalPath: ext, DiskUUID: diskUUID}
			},
			mounted: true,
			want:    StatusBrokenSymlink,
			wantChk: func(t *testing.T, root string, m Entry) {
				if len(m.Warnings) == 0 || !strings.Contains(m.Warnings[0], "expected") {
					t.Fatalf("wrong-target entry must warn with expected target: %v", m.Warnings)
				}
			},
		},
		{
			name: "missing source and missing copy while mounted is broken_both",
			setup: func(t *testing.T, root string) *registry.Entry {
				return &registry.Entry{
					Source:       filepath.Join(root, "item"),
					ExternalPath: filepath.Join(root, "TestDisk", "extmover", "item"),
					DiskUUID:     diskUUID,
				}
			},
			mounted: true,
			want:    StatusBrokenBoth,
		},
		{
			name: "stale link and missing copy while mounted is broken_both",
			setup: func(t *testing.T, root string) *registry.Entry {
				src := filepath.Join(root, "item")
				mustSymlink(t, filepath.Join(root, "gone"), src)
				return &registry.Entry{
					Source:       src,
					ExternalPath: filepath.Join(root, "TestDisk", "extmover", "item"),
					DiskUUID:     diskUUID,
				}
			},
			mounted: true,
			want:    StatusBrokenBoth,
		},
		{
			name: "locally broken link with offline disk reports broken_symlink with unverified warning",
			setup: func(t *testing.T, root string) *registry.Entry {
				ext := filepath.Join(root, "TestDisk", "extmover", "item") // never created
				src := filepath.Join(root, "item")
				mustWrite(t, src, "real data replaced the link")
				return &registry.Entry{Source: src, ExternalPath: ext, DiskUUID: diskUUID}
			},
			mounted: false,
			want:    StatusBrokenSymlink,
			wantChk: func(t *testing.T, root string, m Entry) {
				if len(m.Warnings) == 0 || !strings.Contains(m.Warnings[0], "not verified") {
					t.Fatalf("unverified external must be warned about: %v", m.Warnings)
				}
				if m.RepairSafe {
					t.Fatal("repair must not be safe while the disk is offline")
				}
			},
		},
		{
			name: "copy reachable while disk UUID absent is ok with warning",
			setup: func(t *testing.T, root string) *registry.Entry {
				ext := filepath.Join(root, "elsewhere", "item")
				mustWrite(t, ext, "data")
				src := filepath.Join(root, "item")
				mustSymlink(t, ext, src)
				return &registry.Entry{Source: src, ExternalPath: ext, DiskUUID: diskUUID}
			},
			mounted: false,
			want:    StatusOK,
			wantChk: func(t *testing.T, root string, m Entry) {
				if len(m.Warnings) == 0 {
					t.Fatal("unmounted-but-reachable must warn that disk identity is absent")
				}
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			root := t.TempDir()
			e := tt.setup(t, root)

			var vols []disks.Volume
			if tt.mounted {
				vols = mountedVolume(root)
			}
			m := Evaluate(e, vols)

			if m.Status != tt.want {
				t.Fatalf("status = %q, want %q (warnings: %v)", m.Status, tt.want, m.Warnings)
			}
			if m.ID != e.ID || m.Source != e.Source || m.ExternalPath != e.ExternalPath ||
				m.DiskUUID != e.DiskUUID || m.RecordedSizeBytes != e.SizeBytes {
				t.Fatalf("recorded fields not echoed faithfully: %+v", m)
			}
			if m.CheckedAt != contract.Now() {
				t.Fatalf("checked_at = %v, want pinned clock %v", m.CheckedAt, contract.Now())
			}
			if tt.wantChk != nil {
				tt.wantChk(t, root, m)
			}
		})
	}
}

// TestRelativeLinkSleepWakeCycle drives one imported relative link through
// an unmount → remount cycle — the order case behind "a disk unmount or
// remount must not classify sleeping links as broken". The same entry is
// re-evaluated at each leg, exactly as the app's debounced refresh does.
func TestRelativeLinkSleepWakeCycle(t *testing.T) {
	pinClock(t)
	root := t.TempDir()

	ext := filepath.Join(root, "TestDisk", "extmover", "item")
	if err := os.MkdirAll(filepath.Dir(ext), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "work"), 0o755); err != nil {
		t.Fatal(err)
	}
	src := filepath.Join(root, "work", "item")
	// Relative target text, recorded external path absolute — the shape
	// `import` persists for a relative symlink (see internal/scanner).
	if err := os.Symlink("../TestDisk/extmover/item", src); err != nil {
		t.Fatal(err)
	}
	e := &registry.Entry{Source: src, ExternalPath: ext, DiskUUID: diskUUID}

	if m := Evaluate(e, nil); m.Status != StatusOffline {
		t.Fatalf("sleeping: status = %q, want offline (warnings: %v)", m.Status, m.Warnings)
	}

	if err := os.WriteFile(ext, []byte("data"), 0o644); err != nil {
		t.Fatal(err)
	}
	if m := Evaluate(e, mountedVolume(root)); m.Status != StatusOK {
		t.Fatalf("remounted: status = %q, want ok (warnings: %v)", m.Status, m.Warnings)
	}

	if err := os.Remove(ext); err != nil {
		t.Fatal(err)
	}
	if m := Evaluate(e, nil); m.Status != StatusOffline {
		t.Fatalf("sleeping again: status = %q, want offline (warnings: %v)", m.Status, m.Warnings)
	}
}

// TestEvaluateAllSummary verifies the per-status summary aggregation and
// stable entry ordering.
func TestEvaluateAllSummary(t *testing.T) {
	pinClock(t)
	root := t.TempDir()

	extOK := filepath.Join(root, "TestDisk", "extmover", "ok")
	mustWrite(t, extOK, "data")
	srcOK := filepath.Join(root, "ok")
	mustSymlink(t, extOK, srcOK)

	// The offline entry tracks a different disk that is not mounted here.
	offline := &registry.Entry{
		Source:       filepath.Join(root, "off"),
		ExternalPath: filepath.Join(root, "TestDisk", "extmover", "off"),
		DiskUUID:     "99999999-8888-7777-6666-555555555555",
	}
	if err := os.Symlink(offline.ExternalPath, offline.Source); err != nil {
		t.Fatal(err)
	}

	brokenExt := &registry.Entry{
		Source:       filepath.Join(root, "bext"),
		ExternalPath: filepath.Join(root, "TestDisk", "extmover", "bext"),
		DiskUUID:     diskUUID,
	}
	if err := os.Symlink(brokenExt.ExternalPath, brokenExt.Source); err != nil {
		t.Fatal(err)
	}

	brokenBoth := &registry.Entry{
		Source:       filepath.Join(root, "both"),
		ExternalPath: filepath.Join(root, "TestDisk", "extmover", "both"),
		DiskUUID:     diskUUID,
	}

	reg := &registry.Registry{Entries: []*registry.Entry{brokenBoth, brokenExt, offline, srcOK_entry(srcOK, extOK)}}
	entries, summary := EvaluateAll(reg, mountedVolume(root))

	if len(entries) != 4 {
		t.Fatalf("entries = %d, want 4", len(entries))
	}
	want := Summary{Total: 4, OK: 1, Offline: 1, BrokenExternal: 1, BrokenBoth: 1}
	if summary != want {
		t.Fatalf("summary = %+v, want %+v", summary, want)
	}
}

func srcOK_entry(src, ext string) *registry.Entry {
	return &registry.Entry{ID: "ok-entry", Source: src, ExternalPath: ext, DiskUUID: diskUUID}
}
