package ui

import (
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"

	"extmover/internal/registry"
)

// TestPathActionRuntimeCheck exercises every navigation action against the
// real macOS tools (/usr/bin/open, /usr/bin/pbcopy). It is opt-in because it
// opens real Finder windows and overwrites the clipboard:
//
//	EXTMOVER_RUN_ACTION_RUNTIME_CHECK=1 go test ./internal/ui/ -run TestPathActionRuntimeCheck -v
func TestPathActionRuntimeCheck(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("macOS-only runtime check")
	}
	if os.Getenv("EXTMOVER_RUN_ACTION_RUNTIME_CHECK") != "1" {
		t.Skip("set EXTMOVER_RUN_ACTION_RUNTIME_CHECK=1 to launch Finder/pbcopy for real")
	}

	base := t.TempDir()
	srcDir := filepath.Join(base, "Source Dir 日本語 📁")
	extDir := filepath.Join(base, "Ext Vol 📦", "extmover", "Dest Dir 🗂")
	for _, d := range []string{srcDir, extDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	link := filepath.Join(base, "Link to Dest")
	if err := os.Symlink(extDir, link); err != nil {
		t.Fatal(err)
	}

	e := &registry.Entry{
		ID: "01RUNTIMECHECK00000000000000", Source: link, ExternalPath: extDir,
		DiskUUID: "RUNTIME-CHECK-NO-SUCH-VOLUME", DiskName: "RuntimeCheckVol",
	}
	before := *e

	// Five actions launch for real against the fixture; the volume action
	// targets a UUID that is never mounted, so its refusal path runs too.
	for _, a := range []pathAction{actRevealSource, actRevealDest, actOpenDest, actCopySource, actCopyDest} {
		if err := runPathAction(a, e); err != nil {
			t.Errorf("%s: %v", a, err)
		}
		if !reflect.DeepEqual(*e, before) {
			t.Fatalf("%s mutated the entry", a)
		}
	}

	// The clipboard really carries the path, spaces and Unicode intact.
	got, err := exec.Command("/usr/bin/pbpaste").Output()
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(string(got)) != extDir {
		t.Errorf("clipboard = %q, want %q", string(got), extDir)
	}

	if err := runPathAction(actOpenVolume, e); err == nil {
		t.Error("open volume for an unmounted disk unexpectedly succeeded")
	} else {
		t.Logf("open volume refusal: %v", err)
	}
	if !reflect.DeepEqual(*e, before) {
		t.Fatal("open volume mutated the entry")
	}
}
