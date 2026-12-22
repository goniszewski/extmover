package mover

import (
	"os"
	"strings"
	"testing"
)

// boundsProductionCeiling mirrors the stored-manifest byte ceiling in
// verify.go. It is deliberately a literal: this file must also compile
// against the pre-fix loader (which has no ceiling), so the oversized-input
// test below is a real negative control — it fails on the pre-fix behaviour
// of accepting any file, not on a missing symbol.
const boundsProductionCeiling = 256 << 20

// writeRawManifest drops bytes as the stored manifest of entry id, inside
// the temp HOME the test pinned via t.Setenv.
func writeRawManifest(t *testing.T, id string, data []byte) {
	t.Helper()
	if err := os.MkdirAll(ManifestsDir(), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(ManifestPath(id), data, 0o644); err != nil {
		t.Fatal(err)
	}
}

// minimalManifestJSON is a valid single-document stored manifest: one dir
// node, no entries of its own.
const minimalManifestJSON = `{"version":1,"entry_id":"REPLACE","source":"/src/item","external_path":"/Volumes/TestDisk/item","created_at":"2026-01-01T00:00:00Z","entries":{".":{"Kind":"dir","Mode":493}}}`

func minimalManifest(id string) []byte {
	return []byte(strings.Replace(minimalManifestJSON, "REPLACE", id, 1))
}

// oversizedManifestJSON builds a valid single-document manifest of exactly
// limit bytes: a symlink entry whose Link string is padded to size. The
// huge string is the hostile shape — oversized, yet perfectly parseable, so
// only a size gate can reject it before decoding.
func oversizedManifestJSON(t *testing.T, limit int) []byte {
	t.Helper()
	prefix := `{"version":1,"entry_id":"bounds-oversized","source":"/src/item","external_path":"/Volumes/TestDisk/item","created_at":"2026-01-01T00:00:00Z","entries":{".":{"Kind":"symlink","Link":"`
	suffix := `","Mode":493}}}`
	pad := limit - len(prefix) - len(suffix)
	if pad <= 0 {
		t.Fatalf("limit %d too small to pad manifest into", limit)
	}
	return []byte(prefix + strings.Repeat("a", pad) + suffix)
}

// TestStoredManifestOversizedFileIsRejected is the negative control for the
// bounded-read fix: a parseable manifest one byte over the production
// ceiling must be refused, not silently loaded. Run against the pre-fix
// loader, loadStoredManifest returned the parsed manifest and this test
// failed — the defect, reproduced.
func TestStoredManifestOversizedFileIsRejected(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	data := oversizedManifestJSON(t, boundsProductionCeiling+1)
	id := "bounds-oversized-1"
	writeRawManifest(t, id, data)

	_, err := loadStoredManifest(id)
	if err == nil {
		t.Fatalf("loadStoredManifest accepted a %d byte manifest, over the %d byte ceiling", len(data), boundsProductionCeiling)
	}
	if !strings.Contains(err.Error(), "exceeds") {
		t.Fatalf("error does not name the size limit: %v", err)
	}
}

// TestStoredManifestTruncatedJSONFailsCleanly pins the truncated-file
// behaviour: a clean parse refusal naming the file, never a panic.
func TestStoredManifestTruncatedJSONFailsCleanly(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	id := "bounds-truncated-1"
	writeRawManifest(t, id, []byte(`{"version":1,"entry_id":"`+id+`"`))

	_, err := loadStoredManifest(id)
	if err == nil {
		t.Fatal("truncated manifest must not load")
	}
	if !strings.Contains(err.Error(), "parse manifest") {
		t.Fatalf("truncated manifest error does not name the file's parse failure: %v", err)
	}
}

// TestStoredManifestRejectsSecondJSONObject pins single-document
// strictness: a well-formed manifest followed by another well-formed
// document is corrupt, whatever the error's exact wording.
func TestStoredManifestRejectsSecondJSONObject(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	id := "bounds-twodocs-1"
	data := append(minimalManifest(id), []byte(`{"version":1,"entry_id":"other"}`)...)
	writeRawManifest(t, id, data)

	if _, err := loadStoredManifest(id); err == nil {
		t.Fatal("second JSON object after the manifest must not load")
	}
}

// TestStoredManifestAcceptsTrailingWhitespace pins the preserved behaviour
// that newlines and spaces after the document are not corruption.
func TestStoredManifestAcceptsTrailingWhitespace(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	id := "bounds-ws-1"
	data := append(minimalManifest(id), []byte("\n  \n")...)
	writeRawManifest(t, id, data)

	stored, err := loadStoredManifest(id)
	if err != nil {
		t.Fatalf("trailing whitespace must not be rejected: %v", err)
	}
	if stored.EntryID != id {
		t.Fatalf("entry_id = %q, want %q", stored.EntryID, id)
	}
}
