package ui

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/charmbracelet/lipgloss"

	"extmover/internal/disks"
	"extmover/internal/mover"
	"extmover/internal/registry"
	"extmover/internal/status"
)

const uiMountedDiskUUID = "B03UIMOUNTED-0000-0000-0000-000000000001"

type sourceShape int

const (
	sourceCorrectLink sourceShape = iota
	sourceWrongLink
	sourceMissing
)

// uiLabelEntry prepares one entry's filesystem state in home (outside any
// real registry) and returns the registry entry describing it. The "ext"
// directory plays the recorded external copies, "other" is the wrong target
// a broken link can aim at.
func uiLabelEntry(t *testing.T, home, name string, shape sourceShape, extExists bool) *registry.Entry {
	t.Helper()
	ext := filepath.Join(home, "ext", name)
	if extExists {
		if err := os.MkdirAll(ext, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	src := filepath.Join(home, name)
	switch shape {
	case sourceCorrectLink:
		if err := os.Symlink(ext, src); err != nil {
			t.Fatal(err)
		}
	case sourceWrongLink:
		other := filepath.Join(home, "other")
		if err := os.MkdirAll(other, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(other, src); err != nil {
			t.Fatal(err)
		}
	case sourceMissing:
		// nothing at the source path
	}
	return &registry.Entry{
		ID:           "01K5ZQB03UI00000000000000" + name,
		Source:       src,
		ExternalPath: ext,
		DiskUUID:     uiMountedDiskUUID,
		DiskName:     "LabelDisk",
		SizeBytes:    4096,
	}
}

func TestEntryStatusMapsEveryClassifierState(t *testing.T) {
	cases := []struct {
		name      string
		shape     sourceShape
		extExists bool
		mounted   bool
		imported  bool
		want      string
	}{
		{name: "ok", shape: sourceCorrectLink, extExists: true, mounted: true, want: "OK"},
		{name: "offline", shape: sourceCorrectLink, extExists: false, mounted: false, want: "OFFLINE"},
		{name: "wrong-target-link", shape: sourceWrongLink, extExists: true, mounted: true, want: "BAD LINK"},
		{name: "missing-source", shape: sourceMissing, extExists: true, mounted: true, want: "BAD LINK"},
		// broken_external and broken_both both mean the copy is unusable
		// while the disk is mounted; the column has one label for each.
		{name: "broken_external", shape: sourceCorrectLink, extExists: false, mounted: true, want: "NO COPY"},
		{name: "broken_both", shape: sourceMissing, extExists: false, mounted: true, want: "BROKEN"},
		{name: "imported-ok", shape: sourceCorrectLink, extExists: true, mounted: true, imported: true, want: "IMPORT"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			entry := uiLabelEntry(t, home, tc.name, tc.shape, tc.extExists)
			entry.Imported = tc.imported
			var vols []disks.Volume
			if tc.mounted {
				vols = append(vols, disks.Volume{
					UUID:       uiMountedDiskUUID,
					Name:       "LabelDisk",
					MountPoint: filepath.Join(home, "mnt"),
				})
			}

			m := newListModel()
			m.setEntries(&registry.Registry{Version: 1, Entries: []*registry.Entry{entry}}, vols)
			if len(m.allRows) != 1 {
				t.Fatalf("setEntries produced %d rows, want 1", len(m.allRows))
			}
			if got := m.allRows[0].status; got != tc.want {
				t.Errorf("entryStatus = %q, want %q", got, tc.want)
			}
		})
	}
}

// TestTUIStatusLabelsStyledAndBounded pins the Status column's contract:
// every label the mapping can emit has a styleStatus entry — warn for
// offline, error for the three broken states — and fits the column's
// 8 cells, so no state ever renders unstyled or beheaded.
func TestTUIStatusLabelsStyledAndBounded(t *testing.T) {
	emitted := map[string]status.Status{}
	for _, s := range []status.Status{
		status.StatusOK,
		status.StatusOffline,
		status.StatusBrokenSymlink,
		status.StatusBrokenExterna,
		status.StatusBrokenBoth,
	} {
		emitted[tuiStatusLabel(s)] = s
	}
	emitted["IMPORT"] = status.StatusOK // entryStatus for an ok imported entry

	for label, s := range emitted {
		if w := lipgloss.Width(label); w > 8 {
			t.Errorf("label %q for %q is %d cells wide; the Status column is 8", label, s, w)
		}
		style, ok := styleStatus[label]
		if !ok {
			t.Errorf("label %q (state %q) has no styleStatus entry and would render unstyled", label, s)
			continue
		}
		switch s {
		case status.StatusOffline:
			if style.GetForeground() != colorWarn {
				t.Errorf("OFFLINE label %q must use the warn colour, got %v", label, style.GetForeground())
			}
		case status.StatusBrokenSymlink, status.StatusBrokenExterna, status.StatusBrokenBoth:
			if style.GetForeground() != colorErr {
				t.Errorf("broken label %q for %q must use the error colour, got %v", label, s, style.GetForeground())
			}
		}
	}
}

func TestRepairPreviewShowsRecoverySeparatelyFromLinkHealth(t *testing.T) {
	root := t.TempDir()
	e := uiLabelEntry(t, root, "fixture", sourceCorrectLink, true)
	reg := &registry.Registry{Entries: []*registry.Entry{e}}
	m := newListModel()
	m.setEntries(reg, nil)
	if m.allRows[0].status != "OK" || strings.Contains(m.view(), "Recovery needed") {
		t.Fatalf("normal move incorrectly warns: %s", m.view())
	}
	marker := e.Source + mover.MoveBackupSuffix
	if err := os.Mkdir(marker, 0o700); err != nil {
		t.Fatal(err)
	}
	m.setEntries(reg, nil)
	if !strings.Contains(m.view(), "Recovery needed: inspect move backup") || strings.Contains(m.view(), "original retained") {
		t.Fatalf("empty marker incorrectly claims an original: %s", m.view())
	}
	original := filepath.Join(marker, "original")
	if err := os.WriteFile(original, []byte("fixture"), 0o600); err != nil {
		t.Fatal(err)
	}
	m.setEntries(reg, nil)
	if m.allRows[0].status != "RECOVERY" || !strings.Contains(m.view(), "Recovery needed: original retained") {
		t.Fatalf("registered pending move not visible: %s", m.view())
	}
	plan := status.BuildRepairPlanEntry(e, nil, nil)
	r := newRepairModel(e, plan)
	r.width = 240
	if got := r.view(); !strings.Contains(got, "Recovery needed: original retained") ||
		!strings.Contains(got, "original") || !strings.Contains(got, "healthy") ||
		!strings.Contains(got, e.ExternalPath) || strings.Contains(got, "enter to relink") {
		t.Fatalf("repair preview lost status, paths or mutation guard: %s", got)
	}
}

func TestUnregisteredPendingMoveIsVisibleInEmptyList(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	id := "01ARZ3NDEKTSV4RRFFQ69G5FAV"
	s := filepath.Join(t.TempDir(), "source")
	dir := filepath.Join(registry.Dir(), "pending-moves")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	intent := mover.PendingMove{Version: 1, ID: id, Source: s,
		Original:     filepath.Join(s+mover.MoveBackupSuffix, "original"),
		ExternalPath: filepath.Join(filepath.Dir(s), "external"),
		StagedPath:   filepath.Join(filepath.Dir(s), ".extmover-copy-fixture", "copy")}
	data, err := json.Marshal(intent)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, id+".json"), data, 0o600); err != nil {
		t.Fatal(err)
	}
	m := newListModel()
	m.setEntries(&registry.Registry{}, nil)
	if view := m.view(); !strings.Contains(view, "pending moves") || !strings.Contains(view, "repair --plan") || strings.Contains(view, "Press m") {
		t.Fatalf("missing read-only guidance: %s", view)
	}
	if _, err := os.Lstat(registry.Path()); !os.IsNotExist(err) {
		t.Fatalf("list created registry: %v", err)
	}
}
