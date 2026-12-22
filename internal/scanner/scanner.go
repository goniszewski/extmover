package scanner

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"extmover/internal/disks"
	"extmover/internal/registry"
)

type Candidate struct {
	Source       string
	ExternalPath string
	DiskName     string
	DiskUUID     string
}

// Scan walks roots and returns symlinks whose targets live on known external
// volumes. Already-registered entries (by source path) are skipped.
//
// Roots are expanded (a leading ~ the shell did not expand) and made
// absolute before walking, so sources are recorded — and deduplicated
// against the registry — as absolute paths no matter the caller's working
// directory. A symlink whose target is a volume's mount point itself is
// never a candidate: only strict descendants of a mount point are
// importable, so a convenience link to a whole disk cannot become a
// restorable entry.
func Scan(roots []string, vols []disks.Volume, reg *registry.Registry) ([]Candidate, error) {
	seen := make(map[string]bool)
	for _, e := range reg.Entries {
		seen[e.Source] = true
	}

	var candidates []Candidate
	for _, root := range roots {
		absRoot := absoluteRoot(root)
		if absRoot == "" {
			continue // unresolvable root: skip, as today for a missing root
		}
		err := filepath.WalkDir(absRoot, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return nil // skip unreadable dirs
			}
			if seen[path] {
				if d.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}
			if d.Type()&fs.ModeSymlink == 0 {
				return nil
			}
			target, err := os.Readlink(path)
			if err != nil {
				return nil
			}
			if !filepath.IsAbs(target) {
				target = filepath.Join(filepath.Dir(path), target)
			}
			target = filepath.Clean(target)
			v := disks.IsUnderVolume(target, vols)
			if v == nil || target == filepath.Clean(v.MountPoint) {
				return nil
			}
			candidates = append(candidates, Candidate{
				Source:       path,
				ExternalPath: target,
				DiskName:     v.Name,
				DiskUUID:     v.UUID,
			})
			return nil
		})
		if err != nil {
			continue
		}
	}
	return candidates, nil
}

// absoluteRoot expands a leading ~ (as an unexpanded shell argument would
// carry) and resolves root to an absolute, cleaned path; "" means the root
// cannot be resolved and is skipped.
func absoluteRoot(root string) string {
	if root == "~" || strings.HasPrefix(root, "~/") {
		home, err := os.UserHomeDir()
		if err != nil {
			return ""
		}
		root = filepath.Join(home, strings.TrimPrefix(root, "~"))
	}
	abs, err := filepath.Abs(root)
	if err != nil {
		return ""
	}
	return abs
}

func DefaultRoots() []string {
	home, _ := os.UserHomeDir()
	return []string{home, "/Applications"}
}
