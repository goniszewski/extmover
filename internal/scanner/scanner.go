package scanner

import (
	"io/fs"
	"os"
	"path/filepath"

	"extmover/internal/disks"
	"extmover/internal/registry"
)

type Candidate struct {
	Source       string
	ExternalPath string
	DiskName     string
	DiskUUID     string
}

// Scan walks roots and returns symlinks whose targets live on known external volumes.
// Already-registered entries (by source path) are skipped.
func Scan(roots []string, vols []disks.Volume, reg *registry.Registry) ([]Candidate, error) {
	seen := make(map[string]bool)
	for _, e := range reg.Entries {
		seen[e.Source] = true
	}

	var candidates []Candidate
	for _, root := range roots {
		root, err := filepath.Abs(root)
		if err != nil {
			continue
		}
		err = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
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
			v := disks.IsUnderVolume(target, vols)
			if v == nil {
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

func DefaultRoots() []string {
	home, _ := os.UserHomeDir()
	return []string{home, "/Applications"}
}
