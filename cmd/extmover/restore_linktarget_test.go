package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"extmover/internal/registry"
)

// CLI-level regression test for the restore symlink-target concern: the
// engine refuses a retargeted link (mover.ErrLinkRetargeted), and the
// command must surface that refusal as a non-zero exit with the registry,
// the foreign link, and the external copy all untouched.
func TestRestoreRefusesRetargetedLinkAtCLI(t *testing.T) {
	src, dst := restoreFixture(t)

	foreign := filepath.Join(t.TempDir(), "foreign")
	if err := os.MkdirAll(foreign, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(foreign, "foreign.txt"), []byte("foreign"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(src); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(foreign, src); err != nil {
		t.Fatal(err)
	}

	regBefore, err := os.ReadFile(registry.Path())
	if err != nil {
		t.Fatal(err)
	}
	extBefore := snapshotTree(t, dst)

	var buf bytes.Buffer
	code := runRestore(&buf, []string{src, "--json"})
	if code == 0 {
		t.Fatalf("restore exit = 0 on a retargeted link; output:\n%s", buf.String())
	}
	if !strings.Contains(buf.String(), "no longer points at the recorded external copy") {
		t.Fatalf("output does not name the retarget refusal:\n%s", buf.String())
	}

	// The foreign link, the external copy, and the registry are untouched.
	if target, rerr := os.Readlink(src); rerr != nil || target != foreign {
		t.Errorf("foreign link changed: target=%q err=%v", target, rerr)
	}
	if snapNow := snapshotTree(t, dst); !equalSnaps(extBefore, snapNow) {
		t.Error("external copy changed despite the refusal")
	}
	regAfter, err := os.ReadFile(registry.Path())
	if err != nil {
		t.Fatal(err)
	}
	if string(regBefore) != string(regAfter) {
		t.Error("registry changed despite the refusal")
	}
	if _, lerr := os.Lstat(src + ".restore-tmp"); !os.IsNotExist(lerr) {
		t.Errorf("staging path left behind: %v", lerr)
	}
}

// The status read model the app and TUI consume must agree with the
// engine: a retargeted entry reports restore_safe=false, so the Restore
// button is disabled for exactly the entries the CLI would refuse.
func TestStatusRestoreSafeFalseForRetargetedLink(t *testing.T) {
	src, _ := restoreFixture(t)

	foreign := filepath.Join(t.TempDir(), "foreign")
	if err := os.MkdirAll(foreign, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(src); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(foreign, src); err != nil {
		t.Fatal(err)
	}

	var buf bytes.Buffer
	if code := runStatus(&buf, []string{"--json"}); code != 0 {
		t.Fatalf("status exit = %d; output:\n%s", code, buf.String())
	}
	if !strings.Contains(buf.String(), `"restore_safe": false`) {
		t.Fatalf("status JSON does not mark the retargeted entry restore_safe=false:\n%s", buf.String())
	}
}
