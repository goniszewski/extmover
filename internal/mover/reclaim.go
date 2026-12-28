package mover

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"

	"extmover/internal/disks"
	"extmover/internal/registry"
)

// MoveBackupSuffix marks a pending original retained beside a source.
const MoveBackupSuffix = ".pre-symlink-backup"

// Keep a seam for an injected registry write/flush failure.
var moveRegister = registry.MutateAfterSave

// Seam for the pre-publish registry-growth projection, so tests can
// drive the refusal without building a 64 MiB registry.
var checkRegisterSize = registry.CheckRegisterSize

// The link seam lets the subprocess test stop after the original rename.
var installMoveLink = os.Symlink

func stillSame(path string, expected fs.FileInfo) error {
	fi, err := os.Lstat(path)
	if err != nil {
		return fmt.Errorf("recheck %q: %w", path, err)
	}
	if !os.SameFile(fi, expected) || fi.Mode().Type() != expected.Mode().Type() {
		return fmt.Errorf("%q was replaced during the move", path)
	}
	return nil
}

func removeEmptyMoveMarker(path string, expected fs.FileInfo) {
	if stillSame(path, expected) == nil {
		_ = unix.Rmdir(path) // Never unlinks a file, symlink, or nonempty recovery directory.
	}
}

// restoreParkedLink puts a parked symlink back at src after a failed
// promotion, refusing to overwrite a foreign node that appeared at the
// source in the meantime — the rollback must not destroy what it was
// trying to protect. Callers report the retained locations on failure.
func restoreParkedLink(parked, src string) error {
	if _, err := os.Lstat(src); err == nil {
		return fmt.Errorf("source path %s is occupied by a foreign node; parked link retained at %q", src, parked)
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("stat source during rollback: %w", err)
	}
	return os.Rename(parked, src)
}

// checkMoveNodes re-validates that the source, recovery marker, and
// staging directory are still the same nodes the move started with. The
// destination-volume check is deliberately NOT part of this function:
// Move checks the volume separately so it can distinguish "volume gone"
// (keep the pending record as the recovery handle — the staging copy may
// still be on the disk when it remounts) from "node substituted" (clean
// refusal — retire the record and remove the persisted manifest).
func checkMoveNodes(src, marker, stage string, srcInfo, markerInfo, stageInfo fs.FileInfo) error {
	for _, path := range []struct {
		name string
		info fs.FileInfo
	}{{src, srcInfo}, {marker, markerInfo}, {stage, stageInfo}} {
		if err := stillSame(path.name, path.info); err != nil {
			return err
		}
	}
	return nil
}

// sameDestinationVolumePath is a package-level seam so tests can inject
// volume-presence classification without requiring real mounted volumes.
var sameDestinationVolumePath = sameDestinationVolume

func sameDestinationVolume(dst, uuid string) error {
	root := volumeRoot(dst)
	if root == "" {
		return nil // Synthetic non-/Volumes fixtures; normal CLI/TUI paths are under /Volumes.
	}
	v, err := disks.FindByUUID(uuid)
	if err != nil || filepath.Clean(v.MountPoint) != root {
		return fmt.Errorf("expected external volume %q no longer mounted at %q", uuid, root)
	}
	return nil
}

func reclaimMovedOriginal(e *registry.Entry, backup string, original, external, marker fs.FileInfo, verified map[string]manifestEntry) error {
	check := func() error {
		if err := sameDestinationVolumePath(e.ExternalPath, e.DiskUUID); err != nil {
			return err
		}
		if err := stillSame(e.ExternalPath, external); err != nil {
			return err
		}
		if err := stillSame(filepath.Dir(backup), marker); err != nil {
			return err
		}
		if err := stillSame(backup, original); err != nil {
			return err
		}
		if target, err := os.Readlink(e.Source); err != nil || target != e.ExternalPath {
			return fmt.Errorf("managed link %q changed before cleanup", e.Source)
		}
		return nil
	}
	if err := check(); err != nil {
		return err
	}
	for _, path := range []string{backup, e.ExternalPath} {
		got, err := buildManifest(path)
		if err != nil {
			return fmt.Errorf("recheck data before reclaiming: %w", err)
		}
		if diffs := compareManifests(verified, got); len(diffs) > 0 {
			return newFidelityError("reclaim", path, diffs)
		}
	}
	if err := check(); err != nil {
		return err
	}
	if err := os.RemoveAll(backup); err != nil {
		return fmt.Errorf("remove verified original: %w", err)
	}
	return nil
}

func syncMoveTree(root string) error {
	var dirs []string
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		switch {
		case d.IsDir():
			dirs = append(dirs, path)
		case d.Type().IsRegular():
			f, err := os.OpenFile(path, os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
			if err != nil {
				return err
			}
			defer f.Close()
			return f.Sync()
		case d.Type()&os.ModeSymlink != 0:
		default:
			return fmt.Errorf("cannot safely sync special file %q", path)
		}
		return nil
	})
	if err != nil {
		return err
	}
	for i := len(dirs) - 1; i >= 0; i-- {
		if err := syncManifestDir(dirs[i]); err != nil {
			return err
		}
	}
	return syncManifestDir(filepath.Dir(root))
}
