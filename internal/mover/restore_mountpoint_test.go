package mover

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"extmover/internal/registry"
)

// TestRestoreRefusesVolumeRootExternalPath is defence in depth for entries
// that are already registered: when the entry's external path classifies as
// a volume's mount point, restore refuses before any copy — the volume
// tree and the source symlink stay byte-identical, and no restore staging
// copy is left behind.
func TestRestoreRefusesVolumeRootExternalPath(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	root := t.TempDir()
	volMount := filepath.Join(root, "Volumes", "Ext")
	if err := os.MkdirAll(filepath.Join(volMount, "other-project"), 0o755); err != nil {
		t.Fatal(err)
	}
	keep := filepath.Join(volMount, "other-project", "keep.txt")
	writeFile(t, keep, testPayload)

	home := filepath.Join(root, "home")
	if err := os.MkdirAll(home, 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(home, "Ext")
	mustSymlink(t, volMount, link)

	orig := isMountPointPath
	isMountPointPath = func(path string) bool { return path == volMount }
	t.Cleanup(func() { isMountPointPath = orig })

	err := Restore(RestoreOptions{Entry: &registry.Entry{Source: link, ExternalPath: volMount}})
	if err == nil {
		t.Fatal("restore must refuse a mount-point external path")
	}
	if !strings.Contains(err.Error(), volMount) {
		t.Fatalf("refusal %q does not name the path %q", err, volMount)
	}
	assertFileContent(t, keep, testPayload)
	if got := linkTarget(t, link); got != volMount {
		t.Fatalf("source symlink changed: %q", got)
	}
	if _, err := os.Lstat(link + RestoreTmpSuffix); !os.IsNotExist(err) {
		t.Fatalf("restore staging copy left behind: %v", err)
	}
}

// TestIsMountPointSyntacticRoot pins the default detector's /Volumes
// branch, which also fires when the path cannot be Stat-ed (an unmounted or
// vanished mount point). The device branch of the same detector runs on
// every unrefused restore: the recorded external copy lives on the volume,
// so its device matches its parent's and restore proceeds.
func TestIsMountPointSyntacticRoot(t *testing.T) {
	if !isMountPoint("/Volumes/Ext") {
		t.Error("/Volumes/Ext must classify as a mount point")
	}
	if isMountPoint("/Volumes/Ext/data") {
		t.Error("a strict descendant of a mount point is not a mount point")
	}
	if isMountPoint(filepath.Join(t.TempDir(), "Volumes", "Ext")) {
		t.Error("a volume-root-shaped path outside /Volumes must not classify via the syntactic branch")
	}
}
