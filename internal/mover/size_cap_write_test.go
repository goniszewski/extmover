package mover

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"extmover/internal/registry"
)

// TestPersistStoredManifestRefusesOversizedWrite pins the manifest
// write-side ceiling (fresh-review finding: the caps were read-side only,
// so moving a tree with more nodes than the cap could baseline succeeded
// and left a manifest verify could not read and restore/undo refused on
// permanently). The persist chokepoint now refuses to write what this
// version cannot read back; a previous manifest stays byte-identical.
func TestPersistStoredManifestRefusesOversizedWrite(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	const limit = 1024
	shrinkCeiling(t, limit)

	// A manifest that fits persists fine (positive control).
	small := newStoredManifest("cap-small", "/src", "/vol/dst", map[string]manifestEntry{
		".": {Kind: "dir"},
	})
	if err := persistStoredManifest(small); err != nil {
		t.Fatalf("small manifest must persist: %v", err)
	}
	before, err := os.ReadFile(ManifestPath("cap-small"))
	if err != nil {
		t.Fatal(err)
	}

	// One whose serialized form exceeds the ceiling is refused, and the
	// previously persisted manifest for the same ID stays byte-identical.
	big := newStoredManifest("cap-small", "/src", "/vol/dst", map[string]manifestEntry{
		".":                          {Kind: "dir"},
		strings.Repeat("x", limit+1): {Kind: "file", Size: 1, SHA256: strings.Repeat("ab", 32)},
	})
	if err := persistStoredManifest(big); !errors.Is(err, ErrManifestTooLarge) {
		t.Fatalf("oversized persist error = %v, want ErrManifestTooLarge", err)
	}
	after, err := os.ReadFile(ManifestPath("cap-small"))
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != string(before) {
		t.Error("refused persist changed the existing manifest; want byte-identical")
	}

	// No new file appears for an ID that never had one.
	bigNew := newStoredManifest("cap-new", "/src", "/vol/dst", map[string]manifestEntry{
		strings.Repeat("y", limit+1): {Kind: "file"},
	})
	if err := persistStoredManifest(bigNew); !errors.Is(err, ErrManifestTooLarge) {
		t.Fatalf("oversized persist (new ID) error = %v, want ErrManifestTooLarge", err)
	}
	if _, err := os.Lstat(ManifestPath("cap-new")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("refused persist left a manifest file behind: %v", err)
	}
}

// TestMoveRefusesOversizedManifestBeforeTouchingSource pins the Move-level
// behavior of the manifest write-side ceiling: with the ceiling shrunk
// below what the fixture's manifest needs, the move is refused at the
// persist step — which runs before the source is touched — leaving the
// source, registry, and filesystem byte-identical with no residue.
func TestMoveRefusesOversizedManifestBeforeTouchingSource(t *testing.T) {
	src, dst, _ := integrationFixture(t)
	shrinkCeiling(t, 64) // any real manifest exceeds this

	_, err := Move(MoveOptions{Source: src, Destination: dst, DiskUUID: "test-uuid", DiskName: "test-volume"})
	if err == nil {
		t.Fatal("Move succeeded despite a manifest ceiling the tree cannot meet")
	}
	if !errors.Is(err, ErrManifestTooLarge) {
		t.Fatalf("Move error = %v, want it to wrap ErrManifestTooLarge", err)
	}

	// Source untouched: still a real directory with its content.
	fi, lerr := os.Lstat(src)
	if lerr != nil || !fi.IsDir() {
		t.Fatalf("source changed despite refusal: %v %v", fi, lerr)
	}
	if b, rerr := os.ReadFile(filepath.Join(src, "file.txt")); rerr != nil || string(b) != "hello world" {
		t.Fatalf("source content changed despite refusal: %q %v", b, rerr)
	}
	assertNoMoveResidue(t, src, dst)

	// Registry untouched: no entry was registered.
	reg, rerr := registry.LoadReadOnly()
	if rerr == nil && len(reg.Entries) != 0 {
		t.Fatalf("registry gained entries despite refusal: %+v", reg.Entries)
	}
}

// TestMoveRefusesRegistryGrowthBeforePublish pins the pre-publish
// registry-growth projection: when registering the move would grow the
// registry past its read ceiling, the move is refused at the last clean
// refusal point — after the copy but before any publish rename — so the
// source is untouched and the pending record and manifest retire cleanly
// instead of failing at register time with both copies stranded.
func TestMoveRefusesRegistryGrowthBeforePublish(t *testing.T) {
	t.Run("refused before publish", func(t *testing.T) {
		src, dst, _ := integrationFixture(t)
		prev := checkRegisterSize
		checkRegisterSize = func(*registry.Entry) error {
			return errors.New("registry exceeds size limit: projected overflow")
		}
		t.Cleanup(func() { checkRegisterSize = prev })

		_, err := Move(MoveOptions{Source: src, Destination: dst, DiskUUID: "test-uuid", DiskName: "test-volume"})
		if err == nil {
			t.Fatal("Move succeeded despite the projected registry overflow")
		}
		if !strings.Contains(err.Error(), "refused before publish") {
			t.Fatalf("Move error = %v, want a pre-publish refusal", err)
		}

		// Source untouched, no residue: the pending record and manifest
		// written earlier in the flow were retired by the refusal path.
		fi, lerr := os.Lstat(src)
		if lerr != nil || !fi.IsDir() {
			t.Fatalf("source changed despite refusal: %v %v", fi, lerr)
		}
		assertNoMoveResidue(t, src, dst)
		reg, rerr := registry.LoadReadOnly()
		if rerr == nil && len(reg.Entries) != 0 {
			t.Fatalf("registry gained entries despite refusal: %+v", reg.Entries)
		}
	})

	t.Run("positive control: projection passes", func(t *testing.T) {
		src, dst, _ := integrationFixture(t)
		prev := checkRegisterSize
		checkRegisterSize = func(*registry.Entry) error { return nil }
		t.Cleanup(func() { checkRegisterSize = prev })

		if _, err := Move(MoveOptions{Source: src, Destination: dst, DiskUUID: "test-uuid", DiskName: "test-volume"}); err != nil {
			t.Fatalf("Move with a passing projection: %v", err)
		}
		fi, err := os.Lstat(src)
		if err != nil || fi.Mode()&os.ModeSymlink == 0 {
			t.Fatalf("source is not a symlink after the successful move: %v %v", fi, err)
		}
	})
}
