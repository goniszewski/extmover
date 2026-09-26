package mover

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"extmover/internal/registry"
)

const testPayload = "extmover repair test payload\n"

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", filepath.Dir(path), err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func mustSymlink(t *testing.T, target, link string) {
	t.Helper()
	if err := os.Symlink(target, link); err != nil {
		t.Fatalf("symlink %s -> %s: %v", link, target, err)
	}
}

func linkTarget(t *testing.T, link string) string {
	t.Helper()
	target, err := os.Readlink(link)
	if err != nil {
		t.Fatalf("readlink %s: %v", link, err)
	}
	return target
}

func assertFileContent(t *testing.T, path, want string) {
	t.Helper()
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	if string(got) != want {
		t.Fatalf("%s content changed: got %q, want %q", path, got, want)
	}
}

// denyWrites makes dir non-writable so symlink creation inside it fails,
// restoring the mode on cleanup before TempDir removal.
func denyWrites(t *testing.T, dir string) {
	t.Helper()
	if err := os.Chmod(dir, 0o555); err != nil {
		t.Fatalf("chmod %s: %v", dir, err)
	}
	t.Cleanup(func() {
		if err := os.Chmod(dir, 0o755); err != nil {
			t.Fatalf("restore mode on %s: %v", dir, err)
		}
	})
}

func TestRepair(t *testing.T) {
	deadVolumePath := "/Volumes/OldDisk/data/item"

	tests := []struct {
		name    string
		setup   func(t *testing.T) (*registry.Entry, string)
		wantErr error
		verify  func(t *testing.T, e *registry.Entry)
	}{
		{
			name: "healthy link to live external is a no-op",
			setup: func(t *testing.T) (*registry.Entry, string) {
				root := t.TempDir()
				ext := filepath.Join(root, "external", "item")
				writeFile(t, ext, testPayload)
				src := filepath.Join(root, "item")
				mustSymlink(t, ext, src)
				return &registry.Entry{Source: src, ExternalPath: ext}, ""
			},
			verify: func(t *testing.T, e *registry.Entry) {
				if got := linkTarget(t, e.Source); got != e.ExternalPath {
					t.Fatalf("healthy link was rewritten: %q", got)
				}
			},
		},
		{
			name: "missing source with intact external is relinked",
			setup: func(t *testing.T) (*registry.Entry, string) {
				root := t.TempDir()
				ext := filepath.Join(root, "external", "item")
				writeFile(t, ext, testPayload)
				src := filepath.Join(root, "item")
				return &registry.Entry{Source: src, ExternalPath: ext}, ""
			},
			verify: func(t *testing.T, e *registry.Entry) {
				if got := linkTarget(t, e.Source); got != e.ExternalPath {
					t.Fatalf("relinked to %q, want %q", got, e.ExternalPath)
				}
				assertFileContent(t, e.ExternalPath, testPayload)
			},
		},
		{
			name: "dangling link with disk offline reports offline",
			setup: func(t *testing.T) (*registry.Entry, string) {
				root := t.TempDir()
				ext := filepath.Join(root, "external", "item") // never created
				src := filepath.Join(root, "item")
				mustSymlink(t, ext, src)
				return &registry.Entry{Source: src, ExternalPath: ext}, ""
			},
			wantErr: ErrDiskOffline,
			verify: func(t *testing.T, e *registry.Entry) {
				if got := linkTarget(t, e.Source); got != e.ExternalPath {
					t.Fatalf("dangling link was rewritten: %q", got)
				}
			},
		},
		{
			name: "real file at source is refused and preserved",
			setup: func(t *testing.T) (*registry.Entry, string) {
				root := t.TempDir()
				ext := filepath.Join(root, "external", "item")
				writeFile(t, ext, testPayload)
				src := filepath.Join(root, "item")
				writeFile(t, src, "real data — must survive\n")
				return &registry.Entry{Source: src, ExternalPath: ext}, ""
			},
			wantErr: ErrUnsafeSource,
			verify: func(t *testing.T, e *registry.Entry) {
				assertFileContent(t, e.Source, "real data — must survive\n")
				fi, err := os.Lstat(e.Source)
				if err != nil {
					t.Fatalf("lstat source: %v", err)
				}
				if fi.Mode()&os.ModeSymlink != 0 {
					t.Fatalf("real file was replaced by a symlink")
				}
				assertFileContent(t, e.ExternalPath, testPayload)
			},
		},
		{
			name: "real directory at source is refused and preserved",
			setup: func(t *testing.T) (*registry.Entry, string) {
				root := t.TempDir()
				ext := filepath.Join(root, "nowhere", "item") // disk offline
				src := filepath.Join(root, "item")
				writeFile(t, filepath.Join(src, "inner.txt"), "real data — must survive\n")
				return &registry.Entry{Source: src, ExternalPath: ext}, ""
			},
			wantErr: ErrUnsafeSource,
			verify: func(t *testing.T, e *registry.Entry) {
				fi, err := os.Lstat(e.Source)
				if err != nil {
					t.Fatalf("lstat source: %v", err)
				}
				if !fi.IsDir() || fi.Mode()&os.ModeSymlink != 0 {
					t.Fatalf("real directory was replaced: mode=%v", fi.Mode())
				}
				assertFileContent(t, filepath.Join(e.Source, "inner.txt"), "real data — must survive\n")
			},
		},
		{
			name: "renamed mount relinks to recomputed path and updates entry",
			setup: func(t *testing.T) (*registry.Entry, string) {
				root := t.TempDir()
				mount := filepath.Join(root, "NewDisk")
				newExt := filepath.Join(mount, "data", "item")
				writeFile(t, newExt, testPayload)
				src := filepath.Join(root, "item")
				mustSymlink(t, deadVolumePath, src)
				return &registry.Entry{Source: src, ExternalPath: deadVolumePath}, mount
			},
			verify: func(t *testing.T, e *registry.Entry) {
				if e.ExternalPath == deadVolumePath {
					t.Fatalf("entry ExternalPath not updated: %q", e.ExternalPath)
				}
				if got := linkTarget(t, e.Source); got != e.ExternalPath {
					t.Fatalf("link target %q, want %q", got, e.ExternalPath)
				}
				assertFileContent(t, e.ExternalPath, testPayload)
			},
		},
		{
			name: "renamed mount with copy missing at new location reports missing",
			setup: func(t *testing.T) (*registry.Entry, string) {
				root := t.TempDir()
				mount := filepath.Join(root, "NewDisk")
				if err := os.MkdirAll(mount, 0o755); err != nil {
					t.Fatalf("mkdir mount: %v", err)
				}
				src := filepath.Join(root, "item")
				mustSymlink(t, deadVolumePath, src)
				return &registry.Entry{Source: src, ExternalPath: deadVolumePath}, mount
			},
			wantErr: ErrExternalMissing,
			verify: func(t *testing.T, e *registry.Entry) {
				if got := linkTarget(t, e.Source); got != deadVolumePath {
					t.Fatalf("link was rewritten: %q", got)
				}
				if e.ExternalPath != deadVolumePath {
					t.Fatalf("ExternalPath mutated: %q", e.ExternalPath)
				}
			},
		},
		{
			name: "stale link target with live external is re-pointed",
			setup: func(t *testing.T) (*registry.Entry, string) {
				root := t.TempDir()
				ext := filepath.Join(root, "external", "item")
				writeFile(t, ext, testPayload)
				other := filepath.Join(root, "other")
				writeFile(t, other, "somewhere else\n")
				src := filepath.Join(root, "item")
				mustSymlink(t, other, src)
				return &registry.Entry{Source: src, ExternalPath: ext}, ""
			},
			verify: func(t *testing.T, e *registry.Entry) {
				if got := linkTarget(t, e.Source); got != e.ExternalPath {
					t.Fatalf("link target %q, want %q", got, e.ExternalPath)
				}
				assertFileContent(t, e.Source, testPayload)
			},
		},
		{
			name: "forced symlink failure keeps prior link and entry",
			setup: func(t *testing.T) (*registry.Entry, string) {
				root := t.TempDir()
				mount := filepath.Join(root, "NewDisk")
				newExt := filepath.Join(mount, "data", "item")
				writeFile(t, newExt, testPayload)
				src := filepath.Join(root, "item")
				mustSymlink(t, deadVolumePath, src)
				denyWrites(t, root)
				return &registry.Entry{Source: src, ExternalPath: deadVolumePath}, mount
			},
			wantErr: os.ErrPermission,
			verify: func(t *testing.T, e *registry.Entry) {
				if got := linkTarget(t, e.Source); got != deadVolumePath {
					t.Fatalf("prior link not preserved: %q", got)
				}
				if _, err := os.Lstat(e.Source + ".repair-tmp"); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("repair temp left behind: %v", err)
				}
			},
		},
		{
			name: "forced symlink failure with missing source leaves no link",
			setup: func(t *testing.T) (*registry.Entry, string) {
				root := t.TempDir()
				ext := filepath.Join(root, "external", "item")
				writeFile(t, ext, testPayload)
				src := filepath.Join(root, "item")
				denyWrites(t, root)
				return &registry.Entry{Source: src, ExternalPath: ext}, ""
			},
			wantErr: os.ErrPermission,
			verify: func(t *testing.T, e *registry.Entry) {
				if _, err := os.Lstat(e.Source); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("source appeared after failed repair: %v", err)
				}
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e, mountPoint := tt.setup(t)
			beforeExternal := e.ExternalPath

			err := Repair(e, mountPoint)

			if tt.wantErr != nil {
				if !errors.Is(err, tt.wantErr) {
					t.Fatalf("Repair() error = %v, want %v", err, tt.wantErr)
				}
				if e.ExternalPath != beforeExternal {
					t.Fatalf("ExternalPath mutated on error: %q -> %q", beforeExternal, e.ExternalPath)
				}
			} else if err != nil {
				t.Fatalf("Repair() error = %v, want nil", err)
			}

			if tt.verify != nil {
				tt.verify(t, e)
			}
		})
	}
}

// TestRepairCrashWindowCompletesRegistryOnly covers the interrupted-repair
// crash window: the link already points at the recomputed path under the
// new mount point, but the registry still records the old one. Repair must
// write nothing to the filesystem and complete the entry's recorded path.
func TestRepairCrashWindowCompletesRegistryOnly(t *testing.T) {
	root := t.TempDir()
	mount := filepath.Join(root, "NewDisk")
	newExt := filepath.Join(mount, "data", "item")
	writeFile(t, newExt, testPayload)
	src := filepath.Join(root, "item")
	mustSymlink(t, newExt, src)

	oldExternal := "/Volumes/OldDisk/data/item"
	e := &registry.Entry{Source: src, ExternalPath: oldExternal}

	before, err := os.Readlink(src)
	if err != nil {
		t.Fatal(err)
	}

	if err := Repair(e, mount); err != nil {
		t.Fatalf("Repair() error = %v, want nil", err)
	}

	if got := linkTarget(t, src); got != before {
		t.Fatalf("link was rewritten in the crash window: %q, want %q", got, before)
	}
	if e.ExternalPath != newExt {
		t.Fatalf("ExternalPath = %q, want the completion to %q", e.ExternalPath, newExt)
	}
	assertFileContent(t, newExt, testPayload)
}
