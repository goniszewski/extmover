package verify

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func bundle(t *testing.T, root, target string, hard bool) *Manifest {
	t.Helper()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(os.Mkdir(root, 0o700))
	main, second, link := filepath.Join(root, "first"), filepath.Join(root, "second"), filepath.Join(root, "link")
	must(os.WriteFile(main, []byte("example"), 0o600))
	if hard {
		must(os.Link(main, second))
	} else {
		must(os.WriteFile(second, []byte("example"), 0o600))
	}
	must(os.Symlink(target, link))
	stamp := unix.NsecToTimespec(time.Unix(1_700_000_000, 0).UnixNano())
	for _, p := range []string{main, second, link, root} {
		must(unix.UtimesNanoAt(unix.AT_FDCWD, p, []unix.Timespec{stamp, stamp}, unix.AT_SYMLINK_NOFOLLOW))
	}
	m, err := Read(context.Background(), root, nil)
	must(err)
	return m
}

func TestManifestTreeComparison(t *testing.T) {
	root := t.TempDir()
	want := bundle(t, filepath.Join(root, "want"), "first", true)
	got := bundle(t, filepath.Join(root, "got"), "first", true)
	if err := Compare(want, got, false); err != nil || want.Bytes != 7 {
		t.Fatalf("same tree did not match: %v, bytes=%d", err, want.Bytes)
	}
	for _, tc := range []struct {
		name, target, reason string
		hard                 bool
	}{
		{"different-target", "second", "symlink target", true},
		{"broken-hard-link", "first", "hard-link topology", false},
	} {
		got := bundle(t, filepath.Join(root, tc.name), tc.target, tc.hard)
		if err := Compare(want, got, false); err == nil || !strings.Contains(err.Error(), tc.reason) {
			t.Fatalf("expected %s, got %v", tc.reason, err)
		}
	}
}

func TestMissingXattrFailsVerification(t *testing.T) {
	root := t.TempDir()
	src, dst := filepath.Join(root, "source"), filepath.Join(root, "dest")
	for _, p := range []string{src, dst} {
		if err := os.WriteFile(p, []byte("same"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(p, time.Unix(100, 0), time.Unix(100, 0)); err != nil {
			t.Fatal(err)
		}
	}
	if err := unix.Lsetxattr(src, "user.extmover-test", []byte("recovery metadata"), 0); err != nil {
		t.Fatal(err)
	}
	a, err := Read(context.Background(), src, nil)
	if err != nil {
		t.Fatal(err)
	}
	b, err := Read(context.Background(), dst, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := Compare(a, b, false); err == nil || !strings.Contains(err.Error(), "extended attributes") {
		t.Fatalf("expected xattr mismatch, got %v", err)
	}
}

func TestOutsideHardLinkAndCancellation(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "first")
	if err := os.WriteFile(path, []byte("linked"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(path, filepath.Join(root, "outside")); err != nil {
		t.Fatal(err)
	}
	if _, err := Read(context.Background(), path, nil); err == nil || !strings.Contains(err.Error(), "leaves the tree") {
		t.Fatalf("expected external hard link refusal, got %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := Read(ctx, path, nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected cancellation, got %v", err)
	}
}

func TestRelativeLinkPolicy(t *testing.T) {
	for _, test := range []struct{ target, want string }{{"nested/../data", ""}, {"../outside", "escapes"}, {"link", "cycle"}} {
		t.Run(test.target, func(t *testing.T) {
			root := t.TempDir()
			if err := os.Mkdir(filepath.Join(root, "nested"), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(test.target, filepath.Join(root, "link")); err != nil {
				t.Fatal(err)
			}
			m, err := Read(context.Background(), root, nil)
			if err != nil {
				t.Fatal(err)
			}
			err = m.ValidateLinks()
			if (test.want == "" && err != nil) || (test.want != "" && (err == nil || !strings.Contains(err.Error(), test.want))) {
				t.Fatalf("want %q got %v", test.want, err)
			}
		})
	}
}
