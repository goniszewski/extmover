package repair

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/oklog/ulid/v2"

	"extmover/internal/disks"
	"extmover/internal/mover"
	"extmover/internal/registry"
	"extmover/internal/status"
)

// fixture builds a disposable HOME whose registry holds one entry in the
// symlink-missing shape: the source path does not exist, the external copy
// is present on a synthetic mounted volume, and the recorded disk UUID
// matches that volume.
func fixture(t *testing.T) (source, external string, vols []disks.Volume) {
	t.Helper()
	root := t.TempDir()
	home := filepath.Join(root, "home")
	if err := os.MkdirAll(home, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)

	diskMount := filepath.Join(root, "TestDisk")
	external = filepath.Join(diskMount, "extmover", "data")
	if err := os.MkdirAll(filepath.Dir(external), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(external, []byte("payload"), 0o644); err != nil {
		t.Fatal(err)
	}
	source = filepath.Join(root, "data")
	vols = []disks.Volume{{UUID: "V-1", Name: "TestDisk", MountPoint: diskMount}}
	writeRegistry(t, &registry.Entry{
		ID: "E-1", Source: source, ExternalPath: external, DiskUUID: "V-1", DiskName: "TestDisk",
	})
	return source, external, vols
}

func writeRegistry(t *testing.T, entries ...*registry.Entry) {
	t.Helper()
	if err := os.MkdirAll(registry.Dir(), 0o755); err != nil {
		t.Fatal(err)
	}
	data, err := json.MarshalIndent(&registry.Registry{Version: 1, Entries: entries}, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(registry.Path(), data, 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestApplyRecreatesMissingSymlink(t *testing.T) {
	source, external, vols := fixture(t)
	entry, err := Apply(source, vols)
	if err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if entry == nil || entry.Source != source {
		t.Fatalf("Apply returned %+v, want the entry for %s", entry, source)
	}
	target, err := os.Readlink(source)
	if err != nil {
		t.Fatalf("source is not a symlink after Apply: %v", err)
	}
	if filepath.Clean(target) != filepath.Clean(external) {
		t.Fatalf("link points to %q, want %q", target, external)
	}
}

func TestApplyRefusesRealFileAtSource(t *testing.T) {
	source, external, vols := fixture(t)
	if err := os.WriteFile(source, []byte("new app data"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Apply(source, vols); err == nil || !strings.Contains(err.Error(), "refused") {
		t.Fatalf("Apply error = %v, want a refusal", err)
	}
	// The real file must be untouched and no link created.
	if b, err := os.ReadFile(source); err != nil || string(b) != "new app data" {
		t.Fatalf("source changed: %q, %v", b, err)
	}
	if fi, err := os.Lstat(source); err != nil || fi.Mode()&os.ModeSymlink != 0 {
		t.Fatalf("source became a symlink: %v", err)
	}
	if _, err := os.Stat(external); err != nil {
		t.Fatalf("external copy touched: %v", err)
	}
}

func TestApplyRefusesPendingMoveRecord(t *testing.T) {
	source, external, vols := fixture(t)
	// A well-formed pending-move record for this source suppresses the
	// relink even though no local marker directory exists: the record, not
	// the marker, is the authority on an interrupted move.
	id := ulid.Make().String()
	record := map[string]any{
		"version":       1,
		"id":            id,
		"source":        source,
		"original_path": filepath.Join(source+mover.MoveBackupSuffix, "original"),
		"external_path": external,
		"staged_path":   filepath.Join(filepath.Dir(external), ".extmover-copy-test", "copy"),
		"disk_uuid":     "V-1",
	}
	dir := filepath.Join(registry.Dir(), "pending-moves")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(record)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, id+".json"), data, 0o600); err != nil {
		t.Fatal(err)
	}

	if _, err := Apply(source, vols); err == nil || !strings.Contains(err.Error(), "pending move record") {
		t.Fatalf("Apply error = %v, want a pending-move refusal", err)
	}
	if _, err := os.Lstat(source); !os.IsNotExist(err) {
		t.Fatalf("source changed despite refusal: %v", err)
	}
}

// TestApplyRefusesUninspectablePendingMoves pins the fail-closed half of
// the pending-move authority: when the pending-moves directory cannot be
// inspected (replaced by a regular file) or a record inside it is corrupt,
// the inspection warnings must refuse the relink — an authority that
// cannot be read must not be assumed empty. The entry has no local marker,
// so without this refusal mover.Repair's own guards would not fire and the
// relink would proceed.
func TestApplyRefusesUninspectablePendingMoves(t *testing.T) {
	assertRefusedUnchanged := func(t *testing.T, source, external string, vols []disks.Volume, registryBefore string) {
		t.Helper()
		if _, err := Apply(source, vols); err == nil || !strings.Contains(err.Error(), "refused") {
			t.Fatalf("Apply error = %v, want a refusal", err)
		}
		// Nothing changed: no symlink at the source, the external copy and
		// the registry are byte-identical.
		if _, err := os.Lstat(source); !os.IsNotExist(err) {
			t.Fatalf("source changed despite refusal: %v", err)
		}
		if b, err := os.ReadFile(external); err != nil || string(b) != "payload" {
			t.Fatalf("external copy touched despite refusal: %q %v", b, err)
		}
		data, err := os.ReadFile(registry.Path())
		if err != nil {
			t.Fatal(err)
		}
		if string(data) != registryBefore {
			t.Fatal("registry changed despite refusal")
		}
	}

	t.Run("pending-moves path is a regular file", func(t *testing.T) {
		source, external, vols := fixture(t)
		registryBefore, err := os.ReadFile(registry.Path())
		if err != nil {
			t.Fatal(err)
		}
		// The pending-moves directory replaced by a regular file: the
		// inspection cannot even open it, so it reports a warning.
		planted := filepath.Join(registry.Dir(), "pending-moves")
		if err := os.WriteFile(planted, []byte("not a directory"), 0o644); err != nil {
			t.Fatal(err)
		}
		assertRefusedUnchanged(t, source, external, vols, string(registryBefore))
		if b, err := os.ReadFile(planted); err != nil || string(b) != "not a directory" {
			t.Fatalf("planted file touched despite refusal: %q %v", b, err)
		}
	})

	t.Run("corrupt pending-move record", func(t *testing.T) {
		source, external, vols := fixture(t)
		registryBefore, err := os.ReadFile(registry.Path())
		if err != nil {
			t.Fatal(err)
		}
		dir := filepath.Join(registry.Dir(), "pending-moves")
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "garbage.json"), []byte("{not json"), 0o600); err != nil {
			t.Fatal(err)
		}
		assertRefusedUnchanged(t, source, external, vols, string(registryBefore))
		if b, err := os.ReadFile(filepath.Join(dir, "garbage.json")); err != nil || string(b) != "{not json" {
			t.Fatalf("corrupt record touched despite refusal: %q %v", b, err)
		}
	})
}

func TestApplyRefusesUnknownSource(t *testing.T) {
	_, _, vols := fixture(t)
	if _, err := Apply(filepath.Join(t.TempDir(), "unregistered"), vols); err == nil ||
		!strings.Contains(err.Error(), "no registry entry") {
		t.Fatalf("Apply error = %v, want no-registry-entry refusal", err)
	}
}

func TestApplyRefusesUnverifiableTarget(t *testing.T) {
	source, external, _ := fixture(t)
	// Disk offline: the recorded UUID is not among the mounted volumes and
	// the external path does not exist, so the relink target cannot be
	// verified.
	if err := os.RemoveAll(filepath.Dir(filepath.Dir(external))); err != nil {
		t.Fatal(err)
	}
	if _, err := Apply(source, nil); err == nil || !strings.Contains(err.Error(), "refused") {
		t.Fatalf("Apply error = %v, want a refusal", err)
	}
	if _, err := os.Lstat(source); !os.IsNotExist(err) {
		t.Fatalf("source changed despite refusal: %v", err)
	}
}

func TestApplyRefusesHealthyEntry(t *testing.T) {
	source, external, vols := fixture(t)
	if err := os.Symlink(external, source); err != nil {
		t.Fatal(err)
	}
	if _, err := Apply(source, vols); err == nil || !strings.Contains(err.Error(), "nothing to relink") {
		t.Fatalf("Apply error = %v, want nothing-to-relink refusal", err)
	}
}

func TestPreflightRefusal(t *testing.T) {
	safe := status.Entry{RepairSafe: true}
	unsafe := status.Entry{RepairSafe: false}
	for _, tt := range []struct {
		state status.RepairState
		m     status.Entry
		want  string
	}{
		{status.RepairHealthy, safe, "nothing to relink"},
		{status.RepairOffline, safe, "not mounted"},
		{status.RepairAmbiguous, safe, "resolve manually"},
		{status.RepairLinkBroken, unsafe, "cannot be verified"},
		{status.RepairLinkBroken, safe, ""},
		{status.RepairDestMissing, safe, ""},
	} {
		if got := PreflightRefusal(tt.state, tt.m); !strings.Contains(got, tt.want) {
			t.Errorf("PreflightRefusal(%s, %+v) = %q, want containing %q", tt.state, tt.m, got, tt.want)
		}
	}
}
