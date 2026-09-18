package ui

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"extmover/internal/disks"
	"extmover/internal/registry"
)

const spicyPath = "/tmp/My Disk 📦/日本語 ファイル.txt"

func TestCommandForConstruction(t *testing.T) {
	tests := []struct {
		name     string
		action   pathAction
		target   string
		wantPath string
		wantArgs []string
		stdin    bool
	}{
		{"reveal source", actRevealSource, spicyPath, openBin, []string{openBin, "-R", spicyPath}, false},
		{"reveal dest", actRevealDest, spicyPath, openBin, []string{openBin, "-R", spicyPath}, false},
		{"open dest", actOpenDest, spicyPath, openBin, []string{openBin, spicyPath}, false},
		{"open volume", actOpenVolume, "/Volumes/Test Vol", openBin, []string{openBin, "/Volumes/Test Vol"}, false},
		{"copy source", actCopySource, spicyPath, pbcopyBin, []string{pbcopyBin}, true},
		{"copy dest", actCopyDest, spicyPath, pbcopyBin, []string{pbcopyBin}, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cmd := commandFor(tt.action, tt.target)
			if cmd.Path != tt.wantPath {
				t.Errorf("cmd.Path = %q, want %q", cmd.Path, tt.wantPath)
			}
			if !reflect.DeepEqual(cmd.Args, tt.wantArgs) {
				t.Errorf("cmd.Args = %q, want %q", cmd.Args, tt.wantArgs)
			}
			if tt.stdin {
				content, err := io.ReadAll(cmd.Stdin)
				if err != nil {
					t.Fatalf("read stdin: %v", err)
				}
				if string(content) != tt.target {
					t.Errorf("stdin = %q, want the path verbatim %q", string(content), tt.target)
				}
			}
		})
	}
}

// TestCommandForNeverUsesShell proves metacharacter-laden paths are handed
// to the tool verbatim — as one argv element for open, or via stdin for
// pbcopy — never through a shell.
func TestCommandForNeverUsesShell(t *testing.T) {
	hostile := "/tmp/with 'quotes' & spaces; rm -rf $HOME `x` *(*)"
	shells := []string{"sh", "bash", "zsh", "fish", "dash"}
	for _, a := range []pathAction{actRevealSource, actRevealDest, actOpenDest, actCopySource, actCopyDest, actOpenVolume} {
		cmd := commandFor(a, hostile)
		if slices.Contains(shells, filepath.Base(cmd.Path)) {
			t.Errorf("%s runs through shell %q", a, cmd.Path)
		}
		switch a {
		case actCopySource, actCopyDest:
			content, err := io.ReadAll(cmd.Stdin)
			if err != nil || string(content) != hostile {
				t.Errorf("%s stdin = %q (%v), want the path verbatim", a, string(content), err)
			}
		default:
			if !slices.Contains(cmd.Args, hostile) {
				t.Errorf("%s args %q do not carry the path verbatim as a single argument", a, cmd.Args)
			}
		}
	}
}

func TestResolveAction(t *testing.T) {
	base := t.TempDir()
	realDir := filepath.Join(base, "Real Dir 日本語")
	if err := os.MkdirAll(realDir, 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(base, "Source Link")
	if err := os.Symlink(realDir, link); err != nil {
		t.Fatal(err)
	}
	brokenLink := filepath.Join(base, "Broken Link")
	if err := os.Symlink(filepath.Join(base, "nowhere"), brokenLink); err != nil {
		t.Fatal(err)
	}

	volMounted := []disks.Volume{{UUID: "VOL-1", Name: "One", MountPoint: "/Volumes/One"}}
	volAbsent := []disks.Volume{}

	okEntry := &registry.Entry{
		ID: "1", Source: link, ExternalPath: realDir,
		DiskUUID: "VOL-1", DiskName: "One",
	}

	t.Run("all actions resolve on a healthy entry", func(t *testing.T) {
		want := map[pathAction]string{
			actRevealSource: link,
			actRevealDest:   realDir,
			actOpenDest:     realDir,
			actCopySource:   link,
			actCopyDest:     realDir,
			actOpenVolume:   "/Volumes/One",
		}
		for a, target := range want {
			got, err := resolveAction(a, okEntry, volMounted)
			if err != nil {
				t.Errorf("%s: unexpected error %v", a, err)
				continue
			}
			if got != target {
				t.Errorf("%s resolved to %q, want %q", a, got, target)
			}
		}
	})

	t.Run("broken source symlink is still revealable", func(t *testing.T) {
		e := &registry.Entry{ID: "2", Source: brokenLink, ExternalPath: realDir, DiskUUID: "VOL-1"}
		got, err := resolveAction(actRevealSource, e, volMounted)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got != brokenLink {
			t.Errorf("resolved %q, want %q", got, brokenLink)
		}
	})

	t.Run("missing source refuses only source actions", func(t *testing.T) {
		e := &registry.Entry{ID: "3", Source: filepath.Join(base, "deleted"), ExternalPath: realDir, DiskUUID: "VOL-1"}
		if _, err := resolveAction(actRevealSource, e, volMounted); err == nil || !strings.Contains(err.Error(), "source is missing") {
			t.Errorf("reveal source err = %v, want 'source is missing'", err)
		}
		// Copying the path is exactly how a missing item gets diagnosed.
		if _, err := resolveAction(actCopySource, e, volMounted); err != nil {
			t.Errorf("copy source should not require existence, got %v", err)
		}
	})

	t.Run("external missing while disk mounted blames the disk", func(t *testing.T) {
		e := &registry.Entry{ID: "4", Source: link, ExternalPath: filepath.Join(base, "vanished"), DiskUUID: "VOL-1"}
		for _, a := range []pathAction{actRevealDest, actOpenDest} {
			_, err := resolveAction(a, e, volMounted)
			if err == nil || !strings.Contains(err.Error(), "missing on the disk") {
				t.Errorf("%s err = %v, want 'missing on the disk'", a, err)
			}
		}
		if _, err := resolveAction(actCopyDest, e, volMounted); err != nil {
			t.Errorf("copy dest should not require existence, got %v", err)
		}
	})

	t.Run("external missing while disk absent blames the mount", func(t *testing.T) {
		e := &registry.Entry{ID: "5", Source: link, ExternalPath: filepath.Join(base, "vanished"), DiskUUID: "VOL-1"}
		for _, a := range []pathAction{actRevealDest, actOpenDest} {
			_, err := resolveAction(a, e, volAbsent)
			if err == nil || !strings.Contains(err.Error(), "offline") {
				t.Errorf("%s err = %v, want 'offline'", a, err)
			}
		}
	})

	t.Run("open volume names an unmounted disk", func(t *testing.T) {
		e := &registry.Entry{ID: "6", Source: link, ExternalPath: realDir, DiskUUID: "NOPE", DiskName: "Ghost"}
		_, err := resolveAction(actOpenVolume, e, volMounted)
		if err == nil || !strings.Contains(err.Error(), "not mounted") || !strings.Contains(err.Error(), "Ghost") {
			t.Errorf("err = %v, want 'not mounted' naming Ghost", err)
		}
		// Without a recorded name the UUID identifies the disk.
		e.DiskName = ""
		_, err = resolveAction(actOpenVolume, e, volMounted)
		if err == nil || !strings.Contains(err.Error(), "NOPE") {
			t.Errorf("err = %v, want 'not mounted' naming the UUID", err)
		}
	})

	t.Run("empty paths refuse", func(t *testing.T) {
		e := &registry.Entry{ID: "7"}
		for _, a := range []pathAction{actRevealSource, actCopySource} {
			if _, err := resolveAction(a, e, volMounted); err == nil || !strings.Contains(err.Error(), "no source path") {
				t.Errorf("%s err = %v, want 'no source path'", a, err)
			}
		}
		for _, a := range []pathAction{actRevealDest, actOpenDest, actCopyDest} {
			if _, err := resolveAction(a, e, volMounted); err == nil || !strings.Contains(err.Error(), "no destination path") {
				t.Errorf("%s err = %v, want 'no destination path'", a, err)
			}
		}
	})

	t.Run("nil entry refuses", func(t *testing.T) {
		if _, err := resolveAction(actRevealSource, nil, volMounted); err == nil || err.Error() != "no entry selected" {
			t.Errorf("err = %v, want 'no entry selected'", err)
		}
	})
}

// TestResolveActionsNeverMutateEntry pins the read-only guarantee: running
// every resolver over an entry leaves it byte-for-byte identical.
func TestResolveActionsNeverMutateEntry(t *testing.T) {
	base := t.TempDir()
	realDir := filepath.Join(base, "Real Dir")
	if err := os.MkdirAll(realDir, 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(base, "Source Link")
	if err := os.Symlink(realDir, link); err != nil {
		t.Fatal(err)
	}
	e := &registry.Entry{
		ID: "1", Source: link, ExternalPath: realDir,
		DiskUUID: "VOL-1", DiskName: "One", SizeBytes: 1234,
	}
	before := *e
	for _, a := range []pathAction{actRevealSource, actRevealDest, actOpenDest, actCopySource, actCopyDest, actOpenVolume} {
		if _, err := resolveAction(a, e, []disks.Volume{{UUID: "VOL-1", MountPoint: "/Volumes/One"}}); err != nil {
			t.Fatalf("%s: unexpected error %v", a, err)
		}
		if !reflect.DeepEqual(*e, before) {
			t.Fatalf("%s mutated the entry", a)
		}
	}
}

// TestAppHandlesPathActionDone checks failures land in the footer and
// successes in the status line, without crashing or switching screens.
func TestAppHandlesPathActionDone(t *testing.T) {
	app := NewApp()
	m, _ := app.Update(pathActionDoneMsg{action: actRevealSource, err: errors.New("source is missing: /x")})
	got := m.(*App)
	if got.errMsg != "source is missing: /x" {
		t.Errorf("errMsg = %q, want the failure text", got.errMsg)
	}
	if got.screen != screenList {
		t.Errorf("screen = %v, want screenList", got.screen)
	}
	if got.View() == "" {
		t.Error("view went empty after a failed action")
	}

	m, _ = NewApp().Update(pathActionDoneMsg{action: actCopyDest})
	got = m.(*App)
	if got.status != "Copied destination path" {
		t.Errorf("status = %q, want 'Copied destination path'", got.status)
	}
	if got.errMsg != "" {
		t.Errorf("errMsg = %q, want empty", got.errMsg)
	}
}
