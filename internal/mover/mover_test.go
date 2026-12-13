package mover

import (
	"context"
	"errors"
	"extmover/internal/registry"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func file(t *testing.T, path, body string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func contents(t *testing.T, path, want string) {
	t.Helper()
	got, err := os.ReadFile(path)
	if err != nil || string(got) != want {
		t.Fatalf("%s: got %q (%v), want %q", path, got, err, want)
	}
}

func copyFile(ctx context.Context, src, dst string, _ bool, _ func(string)) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	info, err := os.Lstat(src)
	if err != nil {
		return err
	}
	b, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	if err = os.WriteFile(dst, b, info.Mode().Perm()); err != nil {
		return err
	}
	return os.Chtimes(dst, info.ModTime(), info.ModTime())
}

func TestVerifiedRoundTripRetainsCopies(t *testing.T) {
	root := t.TempDir()
	src, dst := filepath.Join(root, "original"), filepath.Join(root, "external", "copy")
	file(t, src, "before")
	file(t, src+".pre-symlink-backup", "unrelated")
	file(t, src+".restore-tmp", "unrelated")
	e, err := Move(MoveOptions{Source: src, Destination: dst, copy: copyFile})
	if err != nil {
		t.Fatal(err)
	}
	if target, err := os.Readlink(src); err != nil || target != dst {
		t.Fatalf("readlink: %q, %v", target, err)
	}
	contents(t, e.RecoveryPath, "before")
	file(t, dst, "after")
	if err := Restore(RestoreOptions{Entry: e, copy: copyFile}); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Lstat(src)
	if err != nil || !fi.Mode().IsRegular() {
		t.Fatalf("restore did not install a regular file: %v", err)
	}
	contents(t, src, "after")
	contents(t, dst, "after")
	contents(t, e.RecoveryPath, "before")
	contents(t, src+".pre-symlink-backup", "unrelated")
	contents(t, src+".restore-tmp", "unrelated")
}

func TestMoveFailuresLeaveOriginalAndNeverPublish(t *testing.T) {
	for _, name := range []string{"same-length-corruption", "source-changed", "copy-interrupted", "verification-cancelled", "destination-created"} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			src, dst := filepath.Join(root, "original"), filepath.Join(root, "copy")
			file(t, src, "source")
			wantSource := "source"
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			copy := func(ctx context.Context, source, stage string, dir bool, progress func(string)) error {
				if err := copyFile(ctx, source, stage, dir, progress); err != nil {
					return err
				}
				switch name {
				case "same-length-corruption":
					fi, _ := os.Stat(stage)
					file(t, stage, "corrupt"[:len("source")])
					return os.Chtimes(stage, fi.ModTime(), fi.ModTime())
				case "source-changed":
					fi, _ := os.Stat(src)
					wantSource = "edited"
					file(t, src, wantSource)
					return os.Chtimes(src, fi.ModTime(), fi.ModTime())
				case "copy-interrupted":
					return errors.New("injected I/O failure")
				case "verification-cancelled":
					cancel()
				case "destination-created":
					file(t, dst, "someone else")
				}
				return nil
			}
			if _, err := Move(MoveOptions{Source: src, Destination: dst, copy: copy, Context: ctx}); err == nil {
				t.Fatal("expected failure")
			}
			contents(t, src, wantSource)
			if fi, err := os.Lstat(src); err != nil || !fi.Mode().IsRegular() {
				t.Fatalf("source replaced: %v", err)
			}
			if name == "destination-created" {
				contents(t, dst, "someone else")
			} else if _, err := os.Lstat(dst); !errors.Is(err, fs.ErrNotExist) {
				t.Fatalf("destination unexpectedly exists: %v", err)
			}
		})
	}
}

func TestRestoreRejectsUnexpectedLinkAndCorruptCopy(t *testing.T) {
	root := t.TempDir()
	src, dst, other := filepath.Join(root, "link"), filepath.Join(root, "copy"), filepath.Join(root, "other")
	file(t, dst, "external")
	file(t, other, "unrelated")
	e, err := Move(MoveOptions{Source: other, Destination: filepath.Join(root, "move"), copy: copyFile})
	if err != nil {
		t.Fatal(err)
	}
	e.Source, e.ExternalPath = src, dst
	if err := os.Symlink(other, src); err != nil {
		t.Fatal(err)
	}
	if err := Restore(RestoreOptions{Entry: e, copy: copyFile}); err == nil || !strings.Contains(err.Error(), "registered target") {
		t.Fatalf("expected link mismatch, got %v", err)
	}
	if err := os.Remove(src); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(dst, src); err != nil {
		t.Fatal(err)
	}
	if err := Restore(RestoreOptions{Entry: e, copy: func(_ context.Context, _, stage string, _ bool, _ func(string)) error {
		file(t, stage, "bad copy")
		return nil
	}}); err == nil {
		t.Fatal("expected verification error")
	}
	if target, err := os.Readlink(src); err != nil || target != dst {
		t.Fatalf("managed link did not survive: %q %v", target, err)
	}
	contents(t, dst, "external")
}

func TestOverlapThroughSymlinkParent(t *testing.T) {
	root := t.TempDir()
	src, alias := filepath.Join(root, "source"), filepath.Join(root, "alias")
	if err := os.Mkdir(src, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(src, alias); err != nil {
		t.Fatal(err)
	}
	_, err := Move(MoveOptions{Source: src, Destination: filepath.Join(alias, "nested", "copy"), copy: copyFile})
	if err == nil || !strings.Contains(err.Error(), "overlap") {
		t.Fatalf("expected overlap, got %v", err)
	}
}

func TestRepairAfterRemountKeepsReplacementFiles(t *testing.T) {
	root := t.TempDir()
	src, volume := filepath.Join(root, "link"), filepath.Join(root, "new-volume")
	if err := os.Mkdir(volume, 0o700); err != nil {
		t.Fatal(err)
	}
	dst, old := filepath.Join(volume, "copy"), "/Volumes/ExtMover-fixture-old/copy"
	file(t, dst, "external sample")
	e := &registry.Entry{Source: src, ExternalPath: old}
	file(t, src, "replacement data")
	if err := Repair(e, volume); err == nil {
		t.Fatal("repair overwrote a real file")
	}
	contents(t, src, "replacement data")
	if err := os.Remove(src); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(old, src); err != nil {
		t.Fatal(err)
	}
	if err := Repair(e, volume); err != nil {
		t.Fatal(err)
	}
	if link, err := os.Readlink(src); err != nil || link != dst || e.ExternalPath != dst {
		t.Fatalf("want remounted volume path: %q, registry %q, %v", link, e.ExternalPath, err)
	}
	contents(t, src, "external sample")
}
