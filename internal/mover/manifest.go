package mover

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// maxReportedDifferences bounds how many path-level differences a
// FidelityError lists inline; the rest are summarized as a count.
const maxReportedDifferences = 10

// systemXAttrs are macOS-managed attributes that appear or change
// independently of the user data being copied, so they are excluded from
// fidelity comparison on both sides:
//   - com.apple.provenance: maintained by the system's provenance tracking
//     when a file or directory is created or modified;
//   - com.apple.decmpfs: transparent-compression state whose decompressed
//     content is already covered by the SHA-256 comparison.
var systemXAttrs = map[string]bool{
	"com.apple.provenance": true,
	"com.apple.decmpfs":    true,
}

// FidelityError reports that a finished copy does not match a manifest of
// the original. The copy has been discarded and the authoritative original
// left intact. Details lists up to maxReportedDifferences path-level
// differences; Truncated counts the rest. Differences never include file
// content.
type FidelityError struct {
	Phase     string // operation that failed, e.g. "move"
	CopyRoot  string // root of the discarded copy
	Details   []string
	Truncated int
}

func (e *FidelityError) Error() string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s verification failed: copy at %s does not match the original (%d difference(s)), original left intact",
		e.Phase, e.CopyRoot, len(e.Details)+e.Truncated)
	for i, d := range e.Details {
		if i == 0 {
			b.WriteString(": ")
		} else {
			b.WriteString("; ")
		}
		b.WriteString(d)
	}
	if e.Truncated > 0 {
		fmt.Fprintf(&b, "; and %d more", e.Truncated)
	}
	return b.String()
}

// manifestEntry describes one node of a tree: its kind, logical size and
// SHA-256 (regular files), permission bits (all kinds), symlink target
// (symlinks), and extended attributes (files and directories, where the
// platform supports them). XAttrs values are stored as hex SHA-256 digests
// so manifests never carry attribute payloads.
type manifestEntry struct {
	Kind   string            // "file", "dir", "symlink", "other"
	Size   int64             // logical size, regular files only
	SHA256 string            // hex digest, regular files only
	Mode   fs.FileMode       // permission bits
	Link   string            // symlink target, symlinks only
	XAttrs map[string]string // name -> hex digest of value
}

// buildManifest walks root (symlinks are not followed) and records a
// manifestEntry for every node, keyed by slash-separated path relative to
// root, with the root itself keyed as ".".
//
// It is a package-level variable so tests can wrap it (e.g. to count how
// many times an operation hashes a tree — the remount repair must hash
// once, not twice, while holding the registry lock), matching the seam
// pattern used for copyPath and seamCommit.
var buildManifest = func(root string) (map[string]manifestEntry, error) {
	m := make(map[string]manifestEntry)
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		// ReadDir entries carry lstat semantics, so symlinked directories
		// are recorded as symlinks rather than descended into.
		info, err := d.Info()
		if err != nil {
			return err
		}
		entry, err := manifestEntryFor(info, path)
		if err != nil {
			return err
		}
		m[filepath.ToSlash(rel)] = entry
		return nil
	})
	if err != nil {
		return nil, err
	}
	return m, nil
}

func manifestEntryFor(info fs.FileInfo, path string) (manifestEntry, error) {
	mode := info.Mode()
	// Perm() masks to 0777; keep the setuid/setgid/sticky bits as well so
	// a copy that silently drops them — or an external copy that gains
	// them mid-operation — is caught by every fidelity, drift, and
	// deletion-guard comparison instead of comparing equal.
	e := manifestEntry{Mode: mode.Perm() | mode&(fs.ModeSetuid|fs.ModeSetgid|fs.ModeSticky)}
	switch {
	case mode.IsRegular():
		e.Kind = "file"
		e.Size = info.Size()
		sum, err := fileSHA256(path)
		if err != nil {
			return e, err
		}
		e.SHA256 = sum
		xa, err := xattrMap(path)
		if err != nil {
			return e, err
		}
		e.XAttrs = xa
	case mode.IsDir():
		e.Kind = "dir"
		xa, err := xattrMap(path)
		if err != nil {
			return e, err
		}
		e.XAttrs = xa
	case mode&fs.ModeSymlink != 0:
		// Extended attributes are not recorded for symlinks: macOS xattr
		// semantics on links differ from files, and the copy tools do not
		// reliably preserve them. The target string is what is verified.
		e.Kind = "symlink"
		target, err := os.Readlink(path)
		if err != nil {
			return e, err
		}
		e.Link = target
	default:
		// Devices, FIFOs, and sockets: recorded so that a copy which drops
		// or alters them is detected rather than silently accepted.
		e.Kind = "other"
	}
	return e, nil
}

// firstSpecialNode returns the lexicographically first relative path whose
// manifest kind is "other" — a device, FIFO, or socket that syncMoveTree
// cannot durably sync — or "" when the tree has none. Restore and Undo use
// it to refuse such trees before the copy starts instead of failing at the
// post-copy sync (fresh-review finding F18).
func firstSpecialNode(m map[string]manifestEntry) string {
	var bad []string
	for rel, e := range m {
		if e.Kind == "other" {
			bad = append(bad, rel)
		}
	}
	if len(bad) == 0 {
		return ""
	}
	sort.Strings(bad)
	return bad[0]
}

func fileSHA256(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// compareManifests returns the path-level differences between the original
// (want) and the copy (got), sorted for stable reporting.
func compareManifests(want, got map[string]manifestEntry) []string {
	var diffs []string
	for p, w := range want {
		g, ok := got[p]
		if !ok {
			diffs = append(diffs, fmt.Sprintf("%s: missing from copy", displayPath(p)))
			continue
		}
		diffs = append(diffs, entryDiffs(p, w, g)...)
	}
	for p := range got {
		if _, ok := want[p]; !ok {
			diffs = append(diffs, fmt.Sprintf("%s: unexpected in copy", displayPath(p)))
		}
	}
	sort.Strings(diffs)
	return diffs
}

func entryDiffs(p string, w, g manifestEntry) []string {
	if w.Kind != g.Kind {
		return []string{fmt.Sprintf("%s: kind changed %s -> %s", displayPath(p), w.Kind, g.Kind)}
	}
	var diffs []string
	switch w.Kind {
	case "file":
		if w.Size != g.Size {
			diffs = append(diffs, fmt.Sprintf("%s: size changed %d -> %d bytes", displayPath(p), w.Size, g.Size))
		}
		if w.SHA256 != g.SHA256 {
			diffs = append(diffs, fmt.Sprintf("%s: content changed", displayPath(p)))
		}
	case "symlink":
		if w.Link != g.Link {
			diffs = append(diffs, fmt.Sprintf("%s: symlink target changed %q -> %q", displayPath(p), w.Link, g.Link))
		}
	}
	if w.Mode != g.Mode {
		diffs = append(diffs, fmt.Sprintf("%s: permission changed %s -> %s", displayPath(p), formatMode(w.Mode), formatMode(g.Mode)))
	}
	if !xattrsEqual(w.XAttrs, g.XAttrs) {
		diffs = append(diffs, fmt.Sprintf("%s: extended attributes changed", displayPath(p)))
	}
	return diffs
}

// formatMode renders permission bits plus the special bits for diff
// messages (the raw fs.FileMode octal would be unreadable for setuid etc).
func formatMode(m fs.FileMode) string {
	s := fmt.Sprintf("%04o", m.Perm())
	if m&fs.ModeSetuid != 0 {
		s += "+setuid"
	}
	if m&fs.ModeSetgid != 0 {
		s += "+setgid"
	}
	if m&fs.ModeSticky != 0 {
		s += "+sticky"
	}
	return s
}

func xattrsEqual(a, b map[string]string) bool {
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

func displayPath(rel string) string {
	if rel == "." {
		return "item root"
	}
	return rel
}

func newFidelityError(phase, copyRoot string, diffs []string) *FidelityError {
	e := &FidelityError{Phase: phase, CopyRoot: copyRoot}
	if len(diffs) > maxReportedDifferences {
		e.Details = diffs[:maxReportedDifferences]
		e.Truncated = len(diffs) - maxReportedDifferences
	} else {
		e.Details = diffs
	}
	return e
}
