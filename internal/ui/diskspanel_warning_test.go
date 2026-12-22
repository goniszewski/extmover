package ui

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"extmover/internal/disks"
	"extmover/internal/registry"
)

// lowSpaceUIFixture builds one registry and volume set covering all four
// warning states at once: a healthy volume under a custom per-volume
// threshold, a volume below the global default threshold, a disabled
// volume (at zero free, proving disabled wins over empty), and a registered
// destination whose disk is not mounted.
func lowSpaceUIFixture() (*registry.Registry, []disks.Volume) {
	reg := &registry.Registry{
		Version: 1,
		Entries: []*registry.Entry{
			{
				Source:       "/Users/demo/Projects/Gone",
				ExternalPath: "/Volumes/GoneDisk/extmover/Gone",
				DiskUUID:     "uuid-gone",
				DiskName:     "GoneDisk",
			},
		},
		LowSpace: &registry.LowSpaceConfig{
			Default: &registry.LowSpaceThreshold{Bytes: 1 << 30},
			Volumes: map[string]*registry.LowSpaceThreshold{
				"uuid-normal": {Bytes: 1 << 20},
				"uuid-off":    {Bytes: 1 << 30, Disabled: true},
			},
		},
	}
	vols := []disks.Volume{
		{UUID: "uuid-normal", Name: "NormalDisk", MountPoint: "/Volumes/NormalDisk", FreeBytes: 8 << 30, TotalBytes: 64 << 30},
		{UUID: "uuid-warn", Name: "WarnDisk", MountPoint: "/Volumes/WarnDisk", FreeBytes: 400 << 20, TotalBytes: 8 << 30},
		{UUID: "uuid-off", Name: "OffDisk", MountPoint: "/Volumes/OffDisk", FreeBytes: 0, TotalBytes: 8 << 30},
	}
	return reg, vols
}

// rowLine finds the rendered table row containing name.
func rowLine(t *testing.T, view, name string) string {
	t.Helper()
	for _, line := range strings.Split(view, "\n") {
		if strings.Contains(line, name) {
			return line
		}
	}
	t.Fatalf("no row line for %q in view:\n%s", name, view)
	return ""
}

// TestDisksPanelShowsAllFourLowSpaceStates is the native UI check: normal,
// warning, disabled, and unknown are each visible in the rendered panel,
// and a registered-but-unmounted volume shows unknown free space — never a
// zero reading.
func TestDisksPanelShowsAllFourLowSpaceStates(t *testing.T) {
	reg, vols := lowSpaceUIFixture()
	m := newDisksPanelModel(vols, reg)
	view := m.view()

	if got := rowLine(t, view, "NormalDisk"); !strings.Contains(got, "ok") {
		t.Errorf("normal volume row = %q, want it to carry the ok state", got)
	}
	if got := rowLine(t, view, "WarnDisk"); !strings.Contains(got, "low") {
		t.Errorf("warning volume row = %q, want it to carry the low state", got)
	}
	if got := rowLine(t, view, "OffDisk"); !strings.Contains(got, "off") {
		t.Errorf("disabled volume row = %q, want it to carry the off state", got)
	}
	if got := rowLine(t, view, "GoneDisk"); !strings.Contains(got, "unknown") || !strings.Contains(got, "not mounted") {
		t.Errorf("unmounted volume row = %q, want unknown free space, not zero", got)
	}

	// The compact warning banner names exactly the volumes in warning
	// state.
	if !strings.Contains(view, "LOW SPACE  WarnDisk") {
		t.Errorf("view missing the compact warning banner:\n%s", view)
	}
	if strings.Count(view, "LOW SPACE") != 1 {
		t.Errorf("banner must name only the warning volume:\n%s", view)
	}
}

// TestDisksPanelToggleLowSpaceWarning drives the real panel through the t
// key: the toggle persists through the registry transaction (pinned HOME)
// and the rendered states follow.
func TestDisksPanelToggleLowSpaceWarning(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	reg, vols := lowSpaceUIFixture()
	app := &App{reg: reg, vols: vols}
	m := newDisksPanelModel(vols, reg)

	toggle := tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'t'}}

	// NormalDisk starts healthy; t disables its warning; t again returns it
	// to following the default.
	m, _ = m.update(toggle, app)
	if got := rowLine(t, m.view(), "NormalDisk"); !strings.Contains(got, "off") {
		t.Errorf("after toggle, row = %q, want off", got)
	}
	if app.reg == nil || app.reg.LowSpace == nil ||
		app.reg.LowSpace.Volumes["uuid-normal"] == nil ||
		!app.reg.LowSpace.Volumes["uuid-normal"].Disabled {
		t.Fatalf("toggle did not persist a per-volume disable: %+v", app.reg.LowSpace)
	}

	m, _ = m.update(toggle, app)
	if got := rowLine(t, m.view(), "NormalDisk"); !strings.Contains(got, "ok") {
		t.Errorf("after second toggle, row = %q, want ok", got)
	}
	if _, ok := app.reg.LowSpace.Volumes["uuid-normal"]; ok {
		t.Fatal("second toggle should remove the per-volume entry")
	}
}
