package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"extmover/internal/disks"
	"extmover/internal/registry"
)

// The shared classifier's five states, as list and doctor must label them.
// Every fixture lives inside the temp HOME: one "external" area plays the
// recorded copies, and home/other is the wrong directory a broken link aims
// at. Volumes are pinned through the listExternal seam; the offline disk is
// simply absent from the pinned list.
const (
	statusMountedDiskUUID = "B03MOUNTED-0000-0000-0000-000000000001"
	statusOfflineDiskUUID = "B03OFFLINE-0000-0000-0000-000000000002"
)

type sourceShape int

const (
	sourceCorrectLink sourceShape = iota
	sourceWrongLink
	sourceMissing
)

// labelEntry prepares one entry's filesystem state in home and returns the
// registry entry describing it.
func labelEntry(t *testing.T, home string, name string, shape sourceShape, extExists, mounted bool) *registry.Entry {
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
	disk := statusOfflineDiskUUID
	if mounted {
		disk = statusMountedDiskUUID
	}
	return &registry.Entry{
		ID:           "01K5ZQB03STATUS0000000000" + name,
		Source:       src,
		ExternalPath: ext,
		DiskUUID:     disk,
		DiskName:     "LabelDisk",
		SizeBytes:    4096,
	}
}

// statusLabelVolumes pins the mounted-volume list the fixtures classify
// against: only the mounted disk's UUID ever appears in it.
func statusLabelVolumes(t *testing.T, home string, mounted bool) {
	t.Helper()
	var vols []disks.Volume
	if mounted {
		vols = append(vols, disks.Volume{
			UUID:       statusMountedDiskUUID,
			Name:       "LabelDisk",
			MountPoint: filepath.Join(home, "mnt"),
		})
	}
	pinVolumes(t, vols)
}

// lastField returns the final whitespace-separated token of a table row —
// the STATUS cell of list, whose labels never contain spaces.
func lastField(t *testing.T, row string) string {
	t.Helper()
	fields := strings.Fields(row)
	if len(fields) == 0 {
		t.Fatalf("no fields in row %q", row)
	}
	return fields[len(fields)-1]
}

// entryRows returns the non-header lines of a command's table output.
func entryRows(t *testing.T, out string, header string) []string {
	t.Helper()
	var rows []string
	for _, line := range strings.Split(strings.TrimRight(out, "\n"), "\n") {
		if line == "" || strings.HasPrefix(line, header) {
			continue
		}
		rows = append(rows, line)
	}
	if len(rows) == 0 {
		t.Fatalf("no entry rows in output:\n%s", out)
	}
	return rows
}

func TestCLIListAndDoctorShareClassifierLabels(t *testing.T) {
	cases := []struct {
		name      string
		shape     sourceShape
		extExists bool
		mounted   bool
		wantLabel string
		wantExit  int
	}{
		{name: "ok", shape: sourceCorrectLink, extExists: true, mounted: true, wantLabel: "OK", wantExit: 0},
		{name: "offline", shape: sourceCorrectLink, extExists: false, mounted: false, wantLabel: "OFFLINE", wantExit: 1},
		{name: "broken_symlink_missing_source", shape: sourceMissing, extExists: true, mounted: true, wantLabel: "BROKEN-SYMLINK", wantExit: 1},
		{name: "broken_symlink_wrong_target", shape: sourceWrongLink, extExists: true, mounted: true, wantLabel: "BROKEN-SYMLINK", wantExit: 1},
		{name: "broken_external", shape: sourceCorrectLink, extExists: false, mounted: true, wantLabel: "BROKEN-EXT", wantExit: 1},
		{name: "broken_both", shape: sourceMissing, extExists: false, mounted: true, wantLabel: "BROKEN", wantExit: 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			pinClock(t)
			inTempHome(t)
			home := os.Getenv("HOME")
			entry := labelEntry(t, home, tc.name, tc.shape, tc.extExists, tc.mounted)
			writeRegistryFixture(t, []*registry.Entry{entry})
			statusLabelVolumes(t, home, tc.mounted)

			var list bytes.Buffer
			runList(&list, nil)
			listRows := entryRows(t, list.String(), "SOURCE")
			if len(listRows) != 1 {
				t.Fatalf("list printed %d rows, want 1:\n%s", len(listRows), list.String())
			}
			listLabel := lastField(t, listRows[0])

			var doctor bytes.Buffer
			doctorExit := runDoctor(&doctor, nil)
			doctorRows := entryRows(t, doctor.String(), "STATUS")
			if len(doctorRows) != 1 {
				t.Fatalf("doctor printed %d rows, want 1:\n%s", len(doctorRows), doctor.String())
			}
			doctorLabel := strings.Fields(doctorRows[0])[0]

			if listLabel != doctorLabel {
				t.Errorf("list labels %q but doctor labels %q — the commands disagree", listLabel, doctorLabel)
			}
			if listLabel != tc.wantLabel {
				t.Errorf("list label = %q, want %q\nlist output:\n%s", listLabel, tc.wantLabel, list.String())
			}
			if doctorExit != tc.wantExit {
				t.Errorf("doctor exit = %d, want %d", doctorExit, tc.wantExit)
			}
		})
	}
}

// TestWrongTargetSymlinkAgreesEverywhere is the packet's acceptance case:
// with one entry whose source symlink points somewhere other than its
// recorded external path while the external copy exists, list and doctor
// print BROKEN-SYMLINK, doctor returns exit 1, and status reports
// broken_symlink — all in one test.
func TestWrongTargetSymlinkAgreesEverywhere(t *testing.T) {
	pinClock(t)
	inTempHome(t)
	home := os.Getenv("HOME")
	entry := labelEntry(t, home, "wrong-target", sourceWrongLink, true, true)
	writeRegistryFixture(t, []*registry.Entry{entry})
	statusLabelVolumes(t, home, true)

	var list bytes.Buffer
	runList(&list, nil)
	if !strings.Contains(list.String(), "BROKEN-SYMLINK") {
		t.Errorf("list must label the wrong-target symlink BROKEN-SYMLINK, got:\n%s", list.String())
	}

	var doctor bytes.Buffer
	if code := runDoctor(&doctor, nil); code != 1 {
		t.Errorf("doctor exit = %d, want 1", code)
	}
	if !strings.Contains(doctor.String(), "BROKEN-SYMLINK") {
		t.Errorf("doctor must label the wrong-target symlink BROKEN-SYMLINK, got:\n%s", doctor.String())
	}

	var statusBuf bytes.Buffer
	if code := runStatus(&statusBuf, nil); code != 0 {
		t.Errorf("status exit = %d, want 0", code)
	}
	if !strings.Contains(statusBuf.String(), "BROKEN-SYMLINK") {
		t.Errorf("status must label the wrong-target symlink BROKEN-SYMLINK like list and doctor, got:\n%s", statusBuf.String())
	}
}

// TestStatusTextUsesSharedLabels pins that `status` text mode prints the
// same labels as list and doctor (fresh-review finding F21): it used to
// print the raw classifier strings ("ok", "broken_symlink") where the
// other commands print OK / BROKEN-SYMLINK.
func TestStatusTextUsesSharedLabels(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	statusLabelVolumes(t, home, true)

	good := labelEntry(t, home, "good", sourceCorrectLink, true, true)
	bad := labelEntry(t, home, "bad", sourceWrongLink, true, true)
	if _, err := registry.Mutate(func(r *registry.Registry) error {
		r.Add(good)
		r.Add(bad)
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	var buf bytes.Buffer
	if code := runStatus(&buf, nil); code != 0 {
		t.Fatalf("runStatus exit = %d, want 0; output:\n%s", code, buf.String())
	}
	out := buf.String()
	labels := map[string]bool{}
	for _, line := range strings.Split(out, "\n") {
		fields := strings.Fields(line)
		if len(fields) == 0 || fields[0] == "STATUS" || fields[0] == "!" {
			continue
		}
		labels[fields[0]] = true
	}
	if !labels["OK"] || !labels["BROKEN-SYMLINK"] {
		t.Errorf("status labels = %v, want OK and BROKEN-SYMLINK (the shared labels, not raw classifier strings):\n%s", labels, out)
	}
	if strings.Contains(out, "broken_symlink") || strings.Contains(out, "\tok\t") {
		t.Errorf("status text still prints raw classifier strings:\n%s", out)
	}
}
