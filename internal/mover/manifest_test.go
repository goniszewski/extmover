package mover

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

var xattrsSupportedInTests = runtime.GOOS == "darwin"

// fidelityFixture is a tree exercising every manifest dimension: nested
// directories, Unicode and space names, an executable, a zero-length file,
// a symlink with a relative target, and custom xattrs on a file and a dir.
type fidelityFixture struct {
	root        string
	payloadFile string // regular file whose content is mutated for corruption
	payload     string
	execFile    string
	emptyFile   string
	unicodeFile string
	link        string
	linkTarget  string
	xattrFile   string
	xattrDir    string
	xattrName   string
	xattrValue  string
}

func makeFidelityFixture(t *testing.T, root string) fidelityFixture {
	t.Helper()
	fx := fidelityFixture{
		root:        root,
		payload:     "manifest fidelity probe payload\n",
		payloadFile: filepath.Join(root, "doc.txt"),
		execFile:    filepath.Join(root, "run.sh"),
		emptyFile:   filepath.Join(root, "empty.bin"),
		unicodeFile: filepath.Join(root, "ünïcode näme with spaces.txt"),
		link:        filepath.Join(root, "sub", "rel-link"),
		linkTarget:  "../doc.txt",
		xattrFile:   filepath.Join(root, "attr.txt"),
		xattrDir:    filepath.Join(root, "xattrdir"),
		xattrName:   "com.example.shift",
		xattrValue:  "probe-xattr-value",
	}
	writeFile(t, fx.payloadFile, fx.payload)
	writeFile(t, fx.execFile, "#!/bin/sh\necho fidelity\n")
	if err := os.Chmod(fx.execFile, 0o755); err != nil {
		t.Fatalf("chmod exec file: %v", err)
	}
	writeFile(t, fx.emptyFile, "")
	writeFile(t, fx.unicodeFile, "unicode content\n")
	writeFile(t, filepath.Join(root, "sub", "nested.txt"), "nested\n")
	mustSymlink(t, fx.linkTarget, fx.link)
	writeFile(t, fx.xattrFile, "xattr carrier\n")
	if err := os.MkdirAll(fx.xattrDir, 0o755); err != nil {
		t.Fatalf("mkdir xattrdir: %v", err)
	}
	if xattrsSupportedInTests {
		setTestXattr(t, fx.xattrFile, fx.xattrName, fx.xattrValue)
		setTestXattr(t, fx.xattrDir, fx.xattrName, fx.xattrValue)
	}
	return fx
}

func setTestXattr(t *testing.T, path, name, value string) {
	t.Helper()
	if err := unix.Setxattr(path, name, []byte(value), 0); err != nil {
		t.Fatalf("setxattr %s on %s: %v", name, path, err)
	}
}

func removeTestXattr(t *testing.T, path, name string) {
	t.Helper()
	if err := unix.Lremovexattr(path, name); err != nil {
		t.Fatalf("remove xattr %s from %s: %v", name, path, err)
	}
}

func sha256OfFile(t *testing.T, path string) string {
	t.Helper()
	e, err := manifestEntryFor(mustLstat(t, path), path)
	if err != nil {
		t.Fatalf("hash %s: %v", path, err)
	}
	return e.SHA256
}

func mustLstat(t *testing.T, path string) os.FileInfo {
	t.Helper()
	fi, err := os.Lstat(path)
	if err != nil {
		t.Fatalf("lstat %s: %v", path, err)
	}
	return fi
}

func requireNotExist(t *testing.T, path, what string) {
	t.Helper()
	if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("%s was left behind at %s: %v", what, path, err)
	}
}

// TestBuildManifestMatchesValidCopy is the golden control: a real directory
// copy of the full fixture produces zero manifest differences.
func TestBuildManifestMatchesValidCopy(t *testing.T) {
	home := t.TempDir()
	fx := makeFidelityFixture(t, filepath.Join(home, "orig"))

	want, err := buildManifest(fx.root)
	if err != nil {
		t.Fatalf("buildManifest source: %v", err)
	}
	if len(want) == 0 {
		t.Fatal("manifest is empty")
	}

	copyRoot := filepath.Join(home, "copy")
	if err := copyPath(context.Background(), fx.root, copyRoot, true, nil); err != nil {
		t.Fatalf("copyPath: %v", err)
	}
	got, err := buildManifest(copyRoot)
	if err != nil {
		t.Fatalf("buildManifest copy: %v", err)
	}

	if diffs := compareManifests(want, got); len(diffs) != 0 {
		t.Fatalf("valid copy flagged as unfaithful: %v", diffs)
	}
}

// TestCompareManifestsDetectsMatrix drives the fidelity matrix at the
// manifest level: every mutation of a valid copy must be detected with a
// path-level difference, and no difference may quote file content.
func TestCompareManifestsDetectsMatrix(t *testing.T) {
	home := t.TempDir()
	fx := makeFidelityFixture(t, filepath.Join(home, "orig"))

	want, err := buildManifest(fx.root)
	if err != nil {
		t.Fatalf("buildManifest: %v", err)
	}

	tests := []struct {
		name    string
		mutate  func(t *testing.T, copyRoot string)
		wantSub []string
	}{
		{
			name: "same-size byte corruption",
			mutate: func(t *testing.T, root string) {
				p := filepath.Join(root, "doc.txt")
				data, err := os.ReadFile(p)
				if err != nil {
					t.Fatalf("read: %v", err)
				}
				data[0] ^= 0xFF // same length, different content
				if err := os.WriteFile(p, data, 0o644); err != nil {
					t.Fatalf("write: %v", err)
				}
			},
			wantSub: []string{"doc.txt: content changed"},
		},
		{
			name: "missing file",
			mutate: func(t *testing.T, root string) {
				if err := os.Remove(filepath.Join(root, "sub", "nested.txt")); err != nil {
					t.Fatalf("remove: %v", err)
				}
			},
			wantSub: []string{"sub/nested.txt: missing from copy"},
		},
		{
			name: "extra file",
			mutate: func(t *testing.T, root string) {
				writeFile(t, filepath.Join(root, "extra.txt"), "sneaked in\n")
			},
			wantSub: []string{"extra.txt: unexpected in copy"},
		},
		{
			name: "zero-length file omitted",
			mutate: func(t *testing.T, root string) {
				if err := os.Remove(filepath.Join(root, "empty.bin")); err != nil {
					t.Fatalf("remove: %v", err)
				}
			},
			wantSub: []string{"empty.bin: missing from copy"},
		},
		{
			name: "executable bit lost",
			mutate: func(t *testing.T, root string) {
				if err := os.Chmod(filepath.Join(root, "run.sh"), 0o644); err != nil {
					t.Fatalf("chmod: %v", err)
				}
			},
			wantSub: []string{"run.sh: permission changed 0755 -> 0644"},
		},
		{
			name: "symlink target changed",
			mutate: func(t *testing.T, root string) {
				link := filepath.Join(root, "sub", "rel-link")
				if err := os.Remove(link); err != nil {
					t.Fatalf("remove link: %v", err)
				}
				mustSymlink(t, "../empty.bin", link)
			},
			wantSub: []string{`sub/rel-link: symlink target changed "../doc.txt" -> "../empty.bin"`},
		},
		{
			name: "kind changed",
			mutate: func(t *testing.T, root string) {
				p := filepath.Join(root, "sub", "nested.txt")
				if err := os.Remove(p); err != nil {
					t.Fatalf("remove: %v", err)
				}
				if err := os.Mkdir(p, 0o755); err != nil {
					t.Fatalf("mkdir: %v", err)
				}
			},
			wantSub: []string{"sub/nested.txt: kind changed file -> dir"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			copyRoot := filepath.Join(t.TempDir(), "copy")
			if err := copyPath(context.Background(), fx.root, copyRoot, true, nil); err != nil {
				t.Fatalf("copyPath: %v", err)
			}
			tt.mutate(t, copyRoot)

			got, err := buildManifest(copyRoot)
			if err != nil {
				t.Fatalf("buildManifest: %v", err)
			}
			diffs := compareManifests(want, got)
			if len(diffs) == 0 {
				t.Fatal("mutation was not detected")
			}
			for _, sub := range tt.wantSub {
				found := false
				for _, d := range diffs {
					if strings.Contains(d, sub) {
						found = true
						break
					}
				}
				if !found {
					t.Fatalf("differences %v do not mention %q", diffs, sub)
				}
			}
			// Differences are path-level only: the payload and xattr values
			// must never appear in the report.
			for _, d := range diffs {
				if strings.Contains(d, fx.payload) || strings.Contains(d, fx.xattrValue) {
					t.Fatalf("difference report leaked content: %q", d)
				}
			}
		})
	}
}

// TestCompareManifestsDetectsXattrLoss covers the xattr dimension separately
// so the suite still runs (without this case) off macOS.
func TestCompareManifestsDetectsXattrLoss(t *testing.T) {
	if !xattrsSupportedInTests {
		t.Skip("extended attributes unsupported on this platform")
	}
	home := t.TempDir()
	fx := makeFidelityFixture(t, filepath.Join(home, "orig"))
	want, err := buildManifest(fx.root)
	if err != nil {
		t.Fatalf("buildManifest: %v", err)
	}

	copyRoot := filepath.Join(t.TempDir(), "copy")
	if err := copyPath(context.Background(), fx.root, copyRoot, true, nil); err != nil {
		t.Fatalf("copyPath: %v", err)
	}
	removeTestXattr(t, filepath.Join(copyRoot, "attr.txt"), fx.xattrName)

	got, err := buildManifest(copyRoot)
	if err != nil {
		t.Fatalf("buildManifest: %v", err)
	}
	diffs := compareManifests(want, got)
	if len(diffs) != 1 || !strings.Contains(diffs[0], "attr.txt: extended attributes changed") {
		t.Fatalf("xattr loss not reported as expected: %v", diffs)
	}
}

func TestFidelityErrorBoundedReporting(t *testing.T) {
	want := make(map[string]manifestEntry)
	for i := 0; i < maxReportedDifferences+20; i++ {
		want[filepath.Join("deep", "d"+strconv.Itoa(i%7), "file"+strconv.Itoa(i)+".txt")] =
			manifestEntry{Kind: "file", Mode: 0o644, SHA256: "x", Size: 1}
	}
	diffs := compareManifests(want, map[string]manifestEntry{})
	fe := newFidelityError("move", "/discarded/copy", diffs)

	if len(fe.Details) != maxReportedDifferences {
		t.Fatalf("Details = %d entries, want %d", len(fe.Details), maxReportedDifferences)
	}
	if fe.Truncated != 20 {
		t.Fatalf("Truncated = %d, want 20", fe.Truncated)
	}
	msg := fe.Error()
	if !strings.Contains(msg, "30 difference(s)") || !strings.Contains(msg, "and 20 more") {
		t.Fatalf("message does not summarize truncation: %q", msg)
	}
	if !strings.Contains(msg, "original left intact") {
		t.Fatalf("message does not state the original is retained: %q", msg)
	}
}

// modeOverrideInfo wraps a FileInfo to report different mode bits, so the
// special-bit recording can be tested even on filesystems (like this
// sandbox) that strip setuid/setgid/sticky on chmod.
type modeOverrideInfo struct {
	fs.FileInfo
	mode fs.FileMode
}

func (m modeOverrideInfo) Mode() fs.FileMode { return m.mode }

// TestManifestEntryRecordsSpecialModeBits pins that manifestEntryFor keeps
// the setuid/setgid/sticky bits instead of masking them away with Perm() —
// previously a copy that silently dropped them (or an external copy that
// gained them mid-operation) compared equal at every fidelity, drift, and
// deletion-guard gate. End-to-end verification is impossible in this
// sandbox (the filesystem strips special bits on chmod), so the recording
// is pinned here with a mode-overriding FileInfo.
func TestManifestEntryRecordsSpecialModeBits(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "f")
	if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	info, err := os.Lstat(p)
	if err != nil {
		t.Fatal(err)
	}
	for _, special := range []fs.FileMode{fs.ModeSetuid, fs.ModeSetgid, fs.ModeSticky} {
		e, err := manifestEntryFor(modeOverrideInfo{info, info.Mode() | special}, p)
		if err != nil {
			t.Fatal(err)
		}
		if e.Mode&special == 0 {
			t.Errorf("mode %v: special bit %v not recorded (got %v)", info.Mode(), special, e.Mode)
		}
	}
}

// TestEntryDiffsDetectsSpecialBitChange pins that a special-bit difference
// alone produces a diff (with a readable message) — the failure mode the
// recording fix exists to catch.
func TestEntryDiffsDetectsSpecialBitChange(t *testing.T) {
	want := manifestEntry{Kind: "file", Size: 1, SHA256: "abc", Mode: 0o755 | fs.ModeSetuid}
	got := manifestEntry{Kind: "file", Size: 1, SHA256: "abc", Mode: 0o755}
	diffs := entryDiffs("f", want, got)
	if len(diffs) != 1 {
		t.Fatalf("diffs = %v, want exactly the permission change", diffs)
	}
	if !strings.Contains(diffs[0], "+setuid") {
		t.Errorf("diff %q does not name the setuid bit", diffs[0])
	}
	// And the reverse direction (copy gained the bit) is caught too.
	diffs = entryDiffs("f", got, want)
	if len(diffs) != 1 || !strings.Contains(diffs[0], "+setuid") {
		t.Errorf("reverse diffs = %v, want the permission change", diffs)
	}
}
