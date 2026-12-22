package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"extmover/internal/disks"
	"extmover/internal/journal"
	"extmover/internal/registry"
)

// restoreFixture moves the standard fixture tree and returns the source
// path plus the external copy's path, with one journal record (the move)
// already on disk.
func restoreFixture(t *testing.T) (src, dst string) {
	t.Helper()
	pinClock(t)
	inTempHome(t)
	root := t.TempDir()
	var volMount string
	src, volMount, dst = moveFixture(t, root)
	pinVolumes(t, []disks.Volume{{UUID: "V-1", Name: "TestDisk", MountPoint: volMount}})

	var buf bytes.Buffer
	if code := runMove(&buf, []string{src, "--to", "TestDisk", "--json"}); code != 0 {
		t.Fatalf("move exit = %d; output:\n%s", code, buf.String())
	}
	return src, dst
}

// TestRestoreKeepsExternalWithFlagAfterSource pins the documented argument
// order: `restore <src> --keep` must keep the external copy, not silently
// delete it (the flag package used to stop at the first positional).
func TestRestoreKeepsExternalWithFlagAfterSource(t *testing.T) {
	src, dst := restoreFixture(t)

	var buf bytes.Buffer
	if code := runRestore(&buf, []string{src, "--keep"}); code != 0 {
		t.Fatalf("restore exit = %d; output:\n%s", code, buf.String())
	}
	if _, err := os.Lstat(dst); err != nil {
		t.Fatalf("external copy deleted despite --keep: %v", err)
	}
	if fi, err := os.Lstat(src); err != nil || fi.Mode()&os.ModeSymlink != 0 {
		t.Fatalf("source not restored to a real tree: %v", err)
	}
	if reg, err := registry.Load(); err != nil || len(reg.Entries) != 0 {
		t.Fatalf("restore must untrack the entry: %+v (%v)", reg.Entries, err)
	}
}

// TestRestoreKeepsExternalWithFlagBeforeSource is the same behaviour with
// the flag first.
func TestRestoreKeepsExternalWithFlagBeforeSource(t *testing.T) {
	src, dst := restoreFixture(t)

	var buf bytes.Buffer
	if code := runRestore(&buf, []string{"--keep", src}); code != 0 {
		t.Fatalf("restore exit = %d; output:\n%s", code, buf.String())
	}
	if _, err := os.Lstat(dst); err != nil {
		t.Fatalf("external copy deleted despite --keep: %v", err)
	}
}

// TestRestoreRefusesUnknownOption proves `--keep`'s new freedom does not
// extend to typos: an unknown option exits 1 with the usage line and
// changes nothing.
func TestRestoreRefusesUnknownOption(t *testing.T) {
	src, dst := restoreFixture(t)

	regBefore, err := os.ReadFile(registry.Path())
	if err != nil {
		t.Fatal(err)
	}
	snapSrc := snapshotTree(t, filepath.Dir(src))
	snapDst := snapshotTree(t, dst)

	var buf bytes.Buffer
	var code int
	stderr := captureStderr(t, func() {
		code = runRestore(&buf, []string{src, "--bogus"})
	})
	if code != 1 {
		t.Fatalf("restore exit = %d, want 1", code)
	}
	if !strings.Contains(stderr, "usage: extmover restore <source> [--keep]") {
		t.Fatalf("stderr %q does not carry the usage line", stderr)
	}

	// Nothing changed and no "Restored." line was printed.
	if strings.Contains(buf.String(), "Restored.") {
		t.Fatalf("restore reported success despite an unknown option: %s", buf.String())
	}
	regAfter, err := os.ReadFile(registry.Path())
	if err != nil {
		t.Fatal(err)
	}
	if string(regBefore) != string(regAfter) {
		t.Error("registry changed despite unknown-option refusal")
	}
	if snapNow := snapshotTree(t, filepath.Dir(src)); !equalSnaps(snapSrc, snapNow) {
		t.Error("source tree changed despite unknown-option refusal")
	}
	if snapNow := snapshotTree(t, dst); !equalSnaps(snapDst, snapNow) {
		t.Error("external copy changed despite unknown-option refusal")
	}
}

func equalSnaps(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if b[k] != v {
			return false
		}
	}
	return true
}

// TestRestoreRefusedDriftChangesNothing is the shift's data-safety case at
// the CLI boundary: with the external copy drifted from its move-time
// manifest (same-size byte flip + a deleted file), restore exits non-zero,
// names both `verify` commands with the real source path on stderr, and
// leaves the registry file, the journal file, and both trees byte-identical.
func TestRestoreRefusedDriftChangesNothing(t *testing.T) {
	src, dst := restoreFixture(t)

	// Drift the external copy the way a failing disk would.
	docPath := filepath.Join(dst, "doc.txt")
	data, err := os.ReadFile(docPath)
	if err != nil {
		t.Fatal(err)
	}
	data[0] ^= 0xFF
	if err := os.WriteFile(docPath, data, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(dst, "sub", "nested.txt")); err != nil {
		t.Fatal(err)
	}

	regBefore, err := os.ReadFile(registry.Path())
	if err != nil {
		t.Fatal(err)
	}
	journalBefore, err := os.ReadFile(journal.Path())
	if err != nil {
		t.Fatal(err)
	}
	snapSrc := snapshotTree(t, filepath.Dir(src))
	snapDst := snapshotTree(t, dst)

	var buf bytes.Buffer
	var code int
	stderr := captureStderr(t, func() {
		code = runRestore(&buf, []string{src})
	})
	if code == 0 {
		t.Fatalf("restore exit = 0 despite manifest drift; output:\n%s", buf.String())
	}
	if strings.Contains(buf.String(), "Restored.") {
		t.Fatalf("restore reported success despite manifest drift: %s", buf.String())
	}
	for _, want := range []string{
		"extmover verify " + src,
		"extmover verify " + src + " --baseline",
	} {
		if !strings.Contains(stderr, want) {
			t.Errorf("drift refusal stderr %q does not contain %q", stderr, want)
		}
	}

	regAfter, err := os.ReadFile(registry.Path())
	if err != nil {
		t.Fatal(err)
	}
	journalAfter, err := os.ReadFile(journal.Path())
	if err != nil {
		t.Fatal(err)
	}
	if string(regBefore) != string(regAfter) {
		t.Error("registry changed despite drift refusal")
	}
	if string(journalBefore) != string(journalAfter) {
		t.Error("journal changed despite drift refusal")
	}
	if snapNow := snapshotTree(t, filepath.Dir(src)); !equalSnaps(snapSrc, snapNow) {
		t.Error("source tree changed despite drift refusal")
	}
	if snapNow := snapshotTree(t, dst); !equalSnaps(snapDst, snapNow) {
		t.Error("external copy changed despite drift refusal")
	}
	if _, err := os.Lstat(src + ".restore-tmp"); err == nil {
		t.Error("restore staging copy left behind despite drift refusal")
	}
}

// TestRestoreDriftAcceptPathAtCLI drives the documented accept path end to
// end: verify --baseline, then the same restore succeeds.
func TestRestoreDriftAcceptPathAtCLI(t *testing.T) {
	src, dst := restoreFixture(t)

	docPath := filepath.Join(dst, "doc.txt")
	data, err := os.ReadFile(docPath)
	if err != nil {
		t.Fatal(err)
	}
	data[0] ^= 0xFF
	if err := os.WriteFile(docPath, data, 0o644); err != nil {
		t.Fatal(err)
	}

	var buf bytes.Buffer
	if code := runRestore(&buf, []string{src}); code == 0 {
		t.Fatal("restore must refuse before the re-baseline")
	}
	buf.Reset()
	if code := runVerify(&buf, []string{src, "--baseline"}); code != 0 {
		t.Fatalf("verify --baseline exit = %d; output:\n%s", code, buf.String())
	}
	buf.Reset()
	if code := runRestore(&buf, []string{src, "--keep"}); code != 0 {
		t.Fatalf("restore after re-baseline exit = %d; output:\n%s", code, buf.String())
	}
	if _, err := os.Lstat(dst); err != nil {
		t.Fatalf("external copy deleted despite --keep: %v", err)
	}
}
