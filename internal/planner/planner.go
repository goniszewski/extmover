// Package planner implements the reclaimable-space planner: a read-only,
// cancellable scan of user-selected roots that feeds the existing move
// dry-run planner (internal/mover). Scan never writes — no files, no
// registry, journal, or manifest changes — and never leaves the selected
// roots: it lstats its way through the given trees, follows no symlinks,
// and refuses to cross onto another device than the scanned root's.
//
// The scan is strictly a read model. Nothing that scans can start a move;
// the only consumer of a candidate is the mover's plan (PlanMove), which is
// itself side-effect-free.
package planner

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"extmover/internal/disks"
	"extmover/internal/mover"
	"extmover/internal/registry"
)

// Exclusion reasons (machine-readable, part of the plan --json payload).
const (
	// ReasonDenylist marks a structural denylist path: a system namespace
	// or the macOS container plumbing that must never be offered as a
	// reclaimable candidate.
	ReasonDenylist = "denylist"
	// ReasonRegistryManaged marks a path already tracked in the registry.
	ReasonRegistryManaged = "registry-managed"
	// ReasonExternalLink marks a symlink whose target lives on a known
	// external volume: moving the link itself would strand the tracked copy.
	ReasonExternalLink = "external-link"
	// ReasonOtherVolume marks a path on another device than the scanned
	// root; the walk never crosses onto it.
	ReasonOtherVolume = "other-volume"
)

// Root-refusal reasons (machine-readable, part of the plan --json payload).
const (
	RefuseMissing = "missing"
	RefuseSymlink = "symlink"
	RefuseNotDir  = "not-a-directory"
)

// systemDenylist is the structural denylist (rule R1 of the menubar-preset
// research): absolute system namespaces that are never candidate material.
// A path matches when it is the entry itself or lies beneath it.
var systemDenylist = []string{
	"/System",
	"/usr",
	"/bin",
	"/sbin",
	"/private",
	"/Library",
	"/opt",
	"/Volumes",
}

// homeDenylist resolves the home-relative denylist entries against the live
// HOME. ~/Library itself matches exactly — the rest of its children are
// legitimate scan targets — while the container plumbing beneath it also
// covers everything inside.
func homeDenylist() (exact []string, prefixed []string) {
	home, _ := os.UserHomeDir()
	library := filepath.Join(home, "Library")
	exact = []string{library}
	prefixed = []string{
		filepath.Join(library, "Containers"),
		filepath.Join(library, "Group Containers"),
		filepath.Join(library, "Mobile Documents"),
	}
	return exact, prefixed
}

// DenyReason reports which denylist entry matches path, or "" when none
// does. System namespaces and the container plumbing match by exact path or
// prefix; ~/Library itself only by exact path. Comparisons ignore letter
// case: the default macOS volume resolves /system to the real /System, so
// a case-spelled path must not slip past the denylist, and the canonical
// entry spelling is what gets reported. On a case-sensitive volume the
// fold can over-deny a genuine sibling that differs only by case — the
// accepted conservative trade-off.
func DenyReason(path string) string {
	clean := filepath.Clean(path)
	libraryExact, libraryPrefixed := homeDenylist()
	for _, entry := range libraryExact {
		if strings.EqualFold(clean, entry) {
			return entry
		}
	}
	for _, entry := range append([]string{}, systemDenylist...) {
		if matchesDenyEntry(clean, entry) {
			return entry
		}
	}
	for _, entry := range libraryPrefixed {
		if matchesDenyEntry(clean, entry) {
			return entry
		}
	}
	return ""
}

// matchesDenyEntry reports whether path is the denylist entry itself or
// lies beneath it, compared without letter case.
func matchesDenyEntry(path, entry string) bool {
	if strings.EqualFold(path, entry) {
		return true
	}
	return len(path) > len(entry) &&
		path[len(entry)] == filepath.Separator &&
		strings.EqualFold(path[:len(entry)], entry)
}

// Exclusion is a path the scan refused to offer as a candidate.
type Exclusion struct {
	Path   string `json:"path"`
	Reason string `json:"reason"`
	Detail string `json:"detail,omitempty"`
}

// RefusedRoot is a root argument the scan could not scan at all.
type RefusedRoot struct {
	Path   string `json:"path"`
	Reason string `json:"reason"`
	Detail string `json:"detail,omitempty"`
}

// Unreadable is a path that could not be traversed during the walk. Its
// bytes are missing from the totals, which is why the scan marks them
// incomplete.
type Unreadable struct {
	Path  string `json:"path"`
	Error string `json:"error"`
}

// Candidate is one immediate child of a scanned root, with its recursive
// totals and (when a destination is known) its move dry-run verdict.
// Counts use the same accounting as move --dry-run: the candidate folder
// itself counts as a directory, symlinks are never followed and add no
// content bytes, and physical bytes are the allocated blocks of regular
// files with each hard-linked inode counted once — so a sparse file
// honestly reports physical < logical.
type Candidate struct {
	Path           string      `json:"path"`
	Kind           string      `json:"kind"` // file|directory|symlink|other
	LogicalBytes   int64       `json:"logical_bytes"`
	PhysicalBytes  int64       `json:"physical_bytes"`
	ReclaimedBytes int64       `json:"reclaimed_bytes"` // expected reclaimed internal bytes (physical)
	FileCount      int64       `json:"file_count"`
	DirCount       int64       `json:"dir_count"`
	SymlinkCount   int64       `json:"symlink_count"`
	OtherCount     int64       `json:"other_count"`
	Incomplete     bool        `json:"incomplete,omitempty"`
	Plan           *mover.Plan `json:"plan,omitempty"`
}

// Totals aggregates the selected candidate set.
type Totals struct {
	SelectedCount  int   `json:"selected_count"`
	LogicalBytes   int64 `json:"logical_bytes"`
	ReclaimedBytes int64 `json:"reclaimed_bytes"`
	FileCount      int64 `json:"file_count"`
	DirCount       int64 `json:"dir_count"`
	SymlinkCount   int64 `json:"symlink_count"`
	OtherCount     int64 `json:"other_count"`
}

// Result is the read model produced by one scan.
type Result struct {
	// Complete is false when any path was unreadable or the scan was
	// interrupted — the totals then undercount what is on disk.
	Complete   bool
	Roots      []string
	Refused    []RefusedRoot
	Excluded   []Exclusion
	Unreadable []Unreadable
	Candidates []Candidate
	Totals     Totals
}

// Options configures a scan. Registry and Volumes drive the exclusion
// checks; Destination (the volume selected exactly the way move selects
// one) enables the per-candidate move dry-run verdicts. A zero Destination
// scans without plans.
type Options struct {
	Registry    *registry.Registry
	Volumes     []disks.Volume
	Destination disks.Volume
}

// seamDeviceOf reports the device id of a walked node from its lstat data.
// Tests replace it to simulate other-device subtrees without a real
// nested mount.
var seamDeviceOf = func(path string, info fs.FileInfo) uint64 {
	if st, ok := info.Sys().(*syscall.Stat_t); ok {
		return uint64(st.Dev)
	}
	return 0
}

// seamStatOf extracts the allocated blocks and inode number from a node's
// lstat data. Tests replace it to simulate sparse accounting on
// filesystems that materialize holes instead of reporting them.
var seamStatOf = func(info fs.FileInfo) (blocks, ino int64, ok bool) {
	if st, ok := info.Sys().(*syscall.Stat_t); ok {
		return int64(st.Blocks), int64(st.Ino), true
	}
	return 0, 0, false
}

type devIno struct {
	dev uint64
	ino uint64
}

// Scan walks the given roots and returns the read model. The returned error
// is non-nil only when ctx was cancelled mid-scan; the Result is then
// partial and Complete is false. Roots are processed independently: a root
// that is refused or excluded never stops the others.
func Scan(ctx context.Context, roots []string, opts Options) (Result, error) {
	res := Result{
		Complete:   true,
		Candidates: []Candidate{},
		Roots:      []string{},
	}

	managed := map[string]bool{}
	if opts.Registry != nil {
		for _, e := range opts.Registry.Entries {
			managed[filepath.Clean(e.Source)] = true
		}
	}

	// Deduplicate root arguments so the same path is never reported twice.
	// Blank and whitespace-only roots are refused first: they would resolve
	// to the working directory and scan an unintended tree (the plan verb
	// passes argv roots through verbatim), and an explicit "." stays
	// honored.
	seen := map[string]bool{}
	cleaned := make([]string, 0, len(roots))
	for _, r := range roots {
		if strings.TrimSpace(r) == "" {
			continue // blank root: Abs("") would silently scan the working directory
		}
		abs, err := filepath.Abs(r)
		if err != nil {
			abs = filepath.Clean(r)
		}
		if !seen[abs] {
			seen[abs] = true
			cleaned = append(cleaned, abs)
		}
	}

	for _, root := range cleaned {
		if err := ctx.Err(); err != nil {
			res.Complete = false
			return res, err
		}
		if entry := DenyReason(root); entry != "" {
			res.Excluded = append(res.Excluded, Exclusion{Path: root, Reason: ReasonDenylist, Detail: entry})
			continue
		}
		if managed[root] {
			res.Excluded = append(res.Excluded, Exclusion{Path: root, Reason: ReasonRegistryManaged})
			continue
		}
		fi, err := os.Lstat(root)
		if err != nil {
			res.Refused = append(res.Refused, RefusedRoot{Path: root, Reason: RefuseMissing, Detail: err.Error()})
			continue
		}
		switch {
		case fi.Mode()&os.ModeSymlink != 0:
			res.Refused = append(res.Refused, RefusedRoot{Path: root, Reason: RefuseSymlink})
			continue
		case !fi.IsDir():
			res.Refused = append(res.Refused, RefusedRoot{Path: root, Reason: RefuseNotDir})
			continue
		}

		rootDev := seamDeviceOf(root, fi)
		res.Roots = append(res.Roots, root)

		entries, err := os.ReadDir(root)
		if err != nil {
			res.Unreadable = append(res.Unreadable, Unreadable{Path: root, Error: err.Error()})
			res.Complete = false
			continue
		}

		for _, e := range entries {
			if err := ctx.Err(); err != nil {
				res.Complete = false
				return res, err
			}
			child := filepath.Join(root, e.Name())

			if entry := DenyReason(child); entry != "" {
				res.Excluded = append(res.Excluded, Exclusion{Path: child, Reason: ReasonDenylist, Detail: entry})
				continue
			}
			if managed[child] {
				res.Excluded = append(res.Excluded, Exclusion{Path: child, Reason: ReasonRegistryManaged})
				continue
			}
			info, err := e.Info()
			if err != nil {
				res.Unreadable = append(res.Unreadable, Unreadable{Path: child, Error: err.Error()})
				res.Complete = false
				continue
			}
			if info.Mode()&os.ModeSymlink != 0 {
				if linksExternal(child, opts.Volumes) {
					res.Excluded = append(res.Excluded, Exclusion{Path: child, Reason: ReasonExternalLink})
					continue
				}
			} else if seamDeviceOf(child, info) != rootDev {
				res.Excluded = append(res.Excluded, Exclusion{Path: child, Reason: ReasonOtherVolume})
				continue
			}

			cand, unreadable, excluded, canceled := walkCandidate(ctx, child, rootDev)
			res.Unreadable = append(res.Unreadable, unreadable...)
			res.Excluded = append(res.Excluded, excluded...)
			if cand.Incomplete || len(unreadable) > 0 {
				res.Complete = false
			}
			if canceled {
				res.Candidates = append(res.Candidates, cand)
				res.Complete = false
				res.retotal()
				return res, ctx.Err()
			}
			if opts.Destination.MountPoint != "" {
				dst := filepath.Join(opts.Destination.MountPoint, "extmover", filepath.Base(child))
				plan := mover.PlanMove(mover.PlanOptions{
					Source:      child,
					Destination: dst,
					Volume:      opts.Destination,
				})
				cand.Plan = &plan
			}
			res.Candidates = append(res.Candidates, cand)
		}
	}
	res.retotal()
	return res, nil
}

// retotal recomputes the totals over the selected candidate set.
func (r *Result) retotal() {
	var t Totals
	for _, c := range r.Candidates {
		t.SelectedCount++
		t.LogicalBytes += c.LogicalBytes
		t.ReclaimedBytes += c.ReclaimedBytes
		t.FileCount += c.FileCount
		t.DirCount += c.DirCount
		t.SymlinkCount += c.SymlinkCount
		t.OtherCount += c.OtherCount
	}
	r.Totals = t
}

// linksExternal reports whether path is a symlink whose target resolves
// under a known external volume — the same shape of link the scanner
// imports into the registry.
func linksExternal(path string, vols []disks.Volume) bool {
	target, err := os.Readlink(path)
	if err != nil {
		return false
	}
	if !filepath.IsAbs(target) {
		target = filepath.Join(filepath.Dir(path), target)
	}
	return disks.IsUnderVolume(filepath.Clean(target), vols) != nil
}

// walkCandidate lstats its way through path without following symlinks and
// without crossing onto another device than rootDev's. Node kinds are
// counted, logical bytes are the sum of regular-file sizes, and physical
// bytes are the allocated blocks of regular files with each hard-linked
// inode counted once per candidate. Unreadable paths and other-device
// subtrees are itemized, not fatal. The boolean reports whether ctx was
// cancelled mid-walk (the candidate is then partial and marked incomplete).
func walkCandidate(ctx context.Context, path string, rootDev uint64) (cand Candidate, unreadable []Unreadable, excluded []Exclusion, canceled bool) {
	cand = Candidate{Path: path, Kind: "other"}
	seen := map[devIno]bool{}

	err := filepath.WalkDir(path, func(p string, d fs.DirEntry, err error) error {
		if cerr := ctx.Err(); cerr != nil {
			return cerr
		}
		if err != nil {
			unreadable = append(unreadable, Unreadable{Path: p, Error: err.Error()})
			cand.Incomplete = true
			if d != nil && d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		info, ierr := d.Info()
		if ierr != nil {
			unreadable = append(unreadable, Unreadable{Path: p, Error: ierr.Error()})
			cand.Incomplete = true
			return nil
		}
		dev := seamDeviceOf(p, info)
		if dev != rootDev && p != path {
			excluded = append(excluded, Exclusion{Path: p, Reason: ReasonOtherVolume})
			if info.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		switch {
		case p == path:
			switch {
			case info.IsDir():
				cand.Kind = "directory"
			case info.Mode().IsRegular():
				cand.Kind = "file"
			case info.Mode()&os.ModeSymlink != 0:
				cand.Kind = "symlink"
			}
		}
		switch {
		case info.Mode().IsRegular():
			cand.FileCount++
			cand.LogicalBytes += info.Size()
			blocks, ino, ok := seamStatOf(info)
			if ok {
				key := devIno{dev: dev, ino: uint64(ino)}
				if !seen[key] {
					seen[key] = true
					cand.PhysicalBytes += blocks * 512
				}
			} else {
				cand.PhysicalBytes += info.Size()
			}
		case info.IsDir():
			cand.DirCount++
		case info.Mode()&os.ModeSymlink != 0:
			cand.SymlinkCount++
		default:
			cand.OtherCount++
		}
		return nil
	})
	switch {
	case errors.Is(err, context.Canceled):
		cand.Incomplete = true
		canceled = true
	case err != nil:
		unreadable = append(unreadable, Unreadable{Path: path, Error: err.Error()})
		cand.Incomplete = true
	}
	cand.ReclaimedBytes = cand.PhysicalBytes
	return cand, unreadable, excluded, canceled
}
