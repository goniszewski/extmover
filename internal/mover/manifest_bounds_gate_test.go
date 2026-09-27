package mover

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"extmover/internal/registry"
)

// shrinkCeiling sets the loader's byte ceiling to limit for the test and
// restores the production value afterwards. Tests that exercise the
// boundary do this instead of writing 256 MiB fixtures.
func shrinkCeiling(t *testing.T, limit int64) {
	t.Helper()
	orig := maxStoredManifestBytes
	maxStoredManifestBytes = limit
	t.Cleanup(func() { maxStoredManifestBytes = orig })
}

// TestStoredManifestByteCeilingBoundary pins the ceiling's edges: a file of
// exactly the limit loads, one byte more is refused with ErrManifestTooLarge
// whether or not it is valid JSON, and a sparse file whose apparent size is
// over the limit is refused from the Stat check without reading its bytes.
func TestStoredManifestByteCeilingBoundary(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	const limit = 4096
	shrinkCeiling(t, limit)

	t.Run("at limit succeeds", func(t *testing.T) {
		id := "bounds-at-limit-1"
		writeRawManifest(t, id, oversizedManifestJSON(t, limit))
		stored, err := loadStoredManifest(id)
		if err != nil {
			t.Fatalf("manifest of exactly %d bytes must load: %v", limit, err)
		}
		if stored.EntryID != "bounds-oversized" {
			t.Fatalf("entry_id = %q, want bounds-oversized", stored.EntryID)
		}
	})

	t.Run("limit plus one valid document fails", func(t *testing.T) {
		id := "bounds-over-limit-1"
		path := filepath.Join(ManifestsDir(), id+".json")
		writeRawManifest(t, id, oversizedManifestJSON(t, limit+1))

		_, err := loadStoredManifest(id)
		if !errors.Is(err, ErrManifestTooLarge) {
			t.Fatalf("error is %v, want ErrManifestTooLarge", err)
		}
		if !strings.Contains(err.Error(), path) || !strings.Contains(err.Error(), "limit is 4096") {
			t.Fatalf("error must name the file and the limit: %v", err)
		}
	})

	t.Run("limit plus one of garbage fails before decoding", func(t *testing.T) {
		id := "bounds-over-garbage-1"
		writeRawManifest(t, id, []byte(strings.Repeat("x", limit+1)))

		_, err := loadStoredManifest(id)
		if !errors.Is(err, ErrManifestTooLarge) {
			t.Fatalf("error is %v, want ErrManifestTooLarge (size gate must precede decode)", err)
		}
		if strings.Contains(err.Error(), "parse manifest") {
			t.Fatalf("oversized file reached the decoder: %v", err)
		}
	})

	t.Run("sparse file over limit fails on size", func(t *testing.T) {
		id := "bounds-sparse-1"
		path := ManifestPath(id)
		if err := os.MkdirAll(ManifestsDir(), 0o755); err != nil {
			t.Fatal(err)
		}
		f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY, 0o644)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.WriteString(`{"version":1}`); err != nil {
			f.Close()
			t.Fatal(err)
		}
		if err := f.Truncate(1 << 20); err != nil {
			f.Close()
			t.Fatal(err)
		}
		if err := f.Close(); err != nil {
			t.Fatal(err)
		}

		_, err = loadStoredManifest(id)
		if !errors.Is(err, ErrManifestTooLarge) {
			t.Fatalf("error is %v, want ErrManifestTooLarge for a sparse over-limit file", err)
		}
	})
}

// TestStoredManifestStrictSingleDocument pins the decode contract: exactly
// one JSON object, then end of input. Whitespace after the object is fine;
// any other trailing byte is ErrManifestTrailingData, and a truncated or
// empty file stays a parse refusal.
func TestStoredManifestStrictSingleDocument(t *testing.T) {
	t.Setenv("HOME", t.TempDir())

	t.Run("second object", func(t *testing.T) {
		id := "bounds-strict-twodocs-1"
		writeRawManifest(t, id, append(minimalManifest(id), []byte(`{}`)...))
		if _, err := loadStoredManifest(id); !errors.Is(err, ErrManifestTrailingData) {
			t.Fatalf("error is %v, want ErrManifestTrailingData", err)
		}
	})

	t.Run("trailing garbage", func(t *testing.T) {
		id := "bounds-strict-garbage-1"
		writeRawManifest(t, id, append(minimalManifest(id), 'x'))
		if _, err := loadStoredManifest(id); !errors.Is(err, ErrManifestTrailingData) {
			t.Fatalf("error is %v, want ErrManifestTrailingData", err)
		}
	})

	t.Run("trailing whitespace still loads", func(t *testing.T) {
		id := "bounds-strict-ws-1"
		writeRawManifest(t, id, append(minimalManifest(id), []byte("\n\t ")...))
		if _, err := loadStoredManifest(id); err != nil {
			t.Fatalf("trailing whitespace must load: %v", err)
		}
	})

	t.Run("empty file is a parse refusal", func(t *testing.T) {
		id := "bounds-strict-empty-1"
		writeRawManifest(t, id, nil)
		_, err := loadStoredManifest(id)
		if err == nil || !strings.Contains(err.Error(), "parse manifest") {
			t.Fatalf("error is %v, want a parse-manifest refusal", err)
		}
		if errors.Is(err, ErrManifestTrailingData) || errors.Is(err, ErrManifestTooLarge) {
			t.Fatalf("empty file misclassified: %v", err)
		}
	})
}

// TestRestoreRefusesBoundViolationsWithoutMutation runs a real move, then
// replaces the persisted manifest with one that violates a read bound.
// Restore must refuse with the loader's error — never drift, never the
// warn-and-continue no-manifest path — and leave the source symlink, the
// external tree, and the staging path exactly as they were. wantSentinel
// is the bound error VerifyEntry must surface; nil means a parse refusal.
func TestRestoreRefusesBoundViolationsWithoutMutation(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	const limit = 4096
	shrinkCeiling(t, limit)

	cases := []struct {
		name         string
		id           string
		content      []byte
		wantSentinel error
	}{
		{"trailing second object", "bounds-restore-twodocs", append(minimalManifest("bounds-restore-twodocs"), []byte(`{"version":1}`)...), ErrManifestTrailingData},
		{"trailing garbage", "bounds-restore-garbage", append(minimalManifest("bounds-restore-garbage"), '!'), ErrManifestTrailingData},
		{"oversized", "bounds-restore-oversized", oversizedManifestJSON(t, limit+1), ErrManifestTooLarge},
		{"truncated", "bounds-restore-truncated", []byte(`{"version":1,"entry_id":"x"`), nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			fx := makeFidelityFixture(t, filepath.Join(home, "src", "item"))
			dst := filepath.Join(home, "Volumes", "TestDisk", "item")
			entry, err := Move(MoveOptions{Source: fx.root, Destination: dst})
			if err != nil {
				t.Fatalf("Move: %v", err)
			}
			writeRawManifest(t, tc.id, tc.content)
			entry.ID = tc.id

			externalBefore, err := buildManifest(dst)
			if err != nil {
				t.Fatalf("manifest external before: %v", err)
			}

			err = Restore(RestoreOptions{Entry: entry})
			if err == nil {
				t.Fatal("restore must refuse a manifest that violates a read bound")
			}
			var de *DriftError
			if errors.As(err, &de) {
				t.Fatalf("bound violation misreported as drift: %v", err)
			}
			if errors.Is(err, ErrNoStoredManifest) {
				t.Fatalf("bound violation misreported as missing manifest: %v", err)
			}

			if got := linkTarget(t, fx.root); got != dst {
				t.Fatalf("source symlink rewritten by refused restore: %q", got)
			}
			externalNow, err := buildManifest(dst)
			if err != nil {
				t.Fatalf("manifest external after refusal: %v", err)
			}
			if diffs := compareManifests(externalBefore, externalNow); len(diffs) > 0 {
				t.Fatalf("external copy modified by refused restore: %v", diffs)
			}
			requireNotExist(t, fx.root+RestoreTmpSuffix, "restore staging copy")

			_, verr := VerifyEntry(&registry.Entry{ID: entry.ID, Source: entry.Source, ExternalPath: entry.ExternalPath})
			if tc.wantSentinel != nil {
				if !errors.Is(verr, tc.wantSentinel) {
					t.Fatalf("VerifyEntry error is %v, want %v", verr, tc.wantSentinel)
				}
			} else if verr == nil || !strings.Contains(verr.Error(), "parse manifest") {
				t.Fatalf("VerifyEntry error is %v, want a parse-manifest refusal", verr)
			}
		})
	}
}
