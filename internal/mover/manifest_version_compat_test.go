package mover

import (
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
	"time"

	"extmover/internal/registry"
)

// v1ManifestJSON renders a stored manifest in the old (pre-special-bits)
// format: version 1, modes masked to permission bits only.
func v1ManifestJSON(t *testing.T, id, source, external string, entries map[string]manifestEntry) []byte {
	t.Helper()
	masked := map[string]manifestEntry{}
	for p, e := range entries {
		e.Mode = e.Mode.Perm()
		masked[p] = e
	}
	data, err := json.MarshalIndent(StoredManifest{
		Version: 1, EntryID: id, Source: source, ExternalPath: external,
		CreatedAt: time.Now().UTC(), Entries: masked,
	}, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// stubLiveManifest replaces buildManifest with a fixed manifest, standing
// in for the live tree state (this sandbox strips special bits on chmod,
// so a real setuid file cannot be created end to end).
func stubLiveManifest(t *testing.T, m map[string]manifestEntry) {
	t.Helper()
	prev := buildManifest
	buildManifest = func(root string) (map[string]manifestEntry, error) { return m, nil }
	t.Cleanup(func() { buildManifest = prev })
}

// TestVerifyOldManifestNoFalseDrift pins fresh-review finding F17: entries
// baselined before fc19611 recorded permission bits only, so comparing
// them against a live build that now records setuid/setgid/sticky made
// every special-bit file show permanent drift and refuse restore/undo
// until re-baselined. A version-1 stored manifest now compares with the
// bits masked on the live side — the semantics it was written with.
func TestVerifyOldManifestNoFalseDrift(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	root := t.TempDir()
	ext := filepath.Join(root, "ext")
	if err := os.MkdirAll(ext, 0o755); err != nil {
		t.Fatal(err)
	}
	entry := &registry.Entry{ID: "compat-entry-1", Source: filepath.Join(root, "src"), ExternalPath: ext}

	// The live tree gained a setuid bit after the old baseline was written
	// (simulated: the sandbox strips special bits on chmod). Modes mirror
	// what manifestEntryFor actually records: Perm() plus the special
	// bits — type bits (ModeDir etc.) are not recorded.
	live := map[string]manifestEntry{
		".":         {Kind: "dir", Mode: 0o755},
		"run.sh":    {Kind: "file", Mode: 0o755 | fs.ModeSetuid, Size: 4, SHA256: "abcd"},
		"plain.txt": {Kind: "file", Mode: 0o644, Size: 4, SHA256: "efgh"},
	}
	// The old baseline recorded the same tree without the special bit.
	baseline := map[string]manifestEntry{
		".":         {Kind: "dir", Mode: 0o755},
		"run.sh":    {Kind: "file", Mode: 0o755, Size: 4, SHA256: "abcd"},
		"plain.txt": {Kind: "file", Mode: 0o644, Size: 4, SHA256: "efgh"},
	}
	writeRawManifest(t, entry.ID, v1ManifestJSON(t, entry.ID, entry.Source, ext, baseline))
	stubLiveManifest(t, live)

	res, err := VerifyEntry(entry)
	if err != nil {
		t.Fatalf("VerifyEntry against a v1 manifest: %v", err)
	}
	if !res.OK {
		t.Errorf("v1 baseline shows drift for a special-bit difference: %+v — old entries must not show permanent drift (F17)", res.Changed)
	}

	// Negative control within the test: a version-2 baseline (new
	// semantics) MUST still detect the gained setuid bit — the
	// compatibility mask must not weaken current detection.
	v2 := StoredManifest{
		Version: manifestVersion, EntryID: entry.ID, Source: entry.Source, ExternalPath: ext,
		CreatedAt: time.Now().UTC(), Entries: baseline,
	}
	data, err := json.MarshalIndent(v2, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	writeRawManifest(t, entry.ID, data)

	res, err = VerifyEntry(entry)
	if err != nil {
		t.Fatalf("VerifyEntry against a v2 manifest: %v", err)
	}
	if res.OK {
		t.Error("v2 baseline no longer detects a gained setuid bit — the compat mask weakened current detection")
	}
}

// TestLoadStoredManifestVersionGate pins the loader's version handling:
// versions 1 and 2 load, anything else is refused, and a version-1 file
// whose entries carry special bits (written in the short unreleased window
// where fc19611 recorded them without bumping the version) is normalized
// to full semantics instead of being masked.
func TestLoadStoredManifestVersionGate(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	entries := map[string]manifestEntry{
		"run.sh": {Kind: "file", Mode: 0o755 | fs.ModeSetuid, Size: 1, SHA256: "abcd"},
	}

	t.Run("v1 without bits loads as v1", func(t *testing.T) {
		writeRawManifest(t, "gate-v1", v1ManifestJSON(t, "gate-v1", "/s", "/e", entries))
		stored, err := loadStoredManifest("gate-v1")
		if err != nil {
			t.Fatalf("load: %v", err)
		}
		if stored.Version != 1 {
			t.Errorf("Version = %d, want 1 (old semantics preserved)", stored.Version)
		}
	})

	t.Run("v1 with bits normalizes to full semantics", func(t *testing.T) {
		data, err := json.MarshalIndent(StoredManifest{
			Version: 1, EntryID: "gate-v1bits", Source: "/s", ExternalPath: "/e",
			CreatedAt: time.Now().UTC(), Entries: entries,
		}, "", "  ")
		if err != nil {
			t.Fatal(err)
		}
		writeRawManifest(t, "gate-v1bits", data)
		stored, err := loadStoredManifest("gate-v1bits")
		if err != nil {
			t.Fatalf("load: %v", err)
		}
		if stored.Version != manifestVersionSpecialBits {
			t.Errorf("Version = %d, want %d (bits present proves the new recorder wrote it)", stored.Version, manifestVersionSpecialBits)
		}
	})

	t.Run("current version loads", func(t *testing.T) {
		data, err := json.MarshalIndent(StoredManifest{
			Version: manifestVersion, EntryID: "gate-v2", Source: "/s", ExternalPath: "/e",
			CreatedAt: time.Now().UTC(), Entries: entries,
		}, "", "  ")
		if err != nil {
			t.Fatal(err)
		}
		writeRawManifest(t, "gate-v2", data)
		if _, err := loadStoredManifest("gate-v2"); err != nil {
			t.Fatalf("load: %v", err)
		}
	})

	t.Run("unsupported versions refuse", func(t *testing.T) {
		for _, v := range []int{0, 3, 99} {
			data, err := json.MarshalIndent(StoredManifest{
				Version: v, EntryID: "gate-bad", Source: "/s", ExternalPath: "/e",
				CreatedAt: time.Now().UTC(), Entries: entries,
			}, "", "  ")
			if err != nil {
				t.Fatal(err)
			}
			writeRawManifest(t, "gate-bad", data)
			if _, err := loadStoredManifest("gate-bad"); err == nil {
				t.Errorf("version %d loaded, want a refusal", v)
			}
		}
	})
}

// TestNewManifestsWriteCurrentVersion pins that newly persisted manifests
// carry the current format version, so the compatibility path only ever
// applies to genuinely old files.
func TestNewManifestsWriteCurrentVersion(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	stored := newStoredManifest("ver-check", "/s", "/e", map[string]manifestEntry{
		".": {Kind: "dir", Mode: 0o755},
	})
	if stored.Version != manifestVersion {
		t.Fatalf("newStoredManifest Version = %d, want %d", stored.Version, manifestVersion)
	}
	if err := persistStoredManifest(stored); err != nil {
		t.Fatalf("persist: %v", err)
	}
	loaded, err := loadStoredManifest("ver-check")
	if err != nil {
		t.Fatalf("reload: %v", err)
	}
	if loaded.Version != manifestVersion {
		t.Errorf("reloaded Version = %d, want %d", loaded.Version, manifestVersion)
	}
}
