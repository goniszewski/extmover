package mover

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/oklog/ulid/v2"
	"golang.org/x/sys/unix"

	"extmover/internal/disks"
	"extmover/internal/registry"
)

const pendingMoveVersion = 1
const maxPendingMoveBytes = 64 * 1024

// PendingMove is an intent, not proof that any rename or registry commit
// happened. Neither the record nor a path from it authorizes cleanup.
type PendingMove struct {
	Version      int    `json:"version"`
	ID           string `json:"id"` // Same ID as the integrity manifest.
	Source       string `json:"source"`
	Original     string `json:"original_path"`
	ExternalPath string `json:"external_path"`
	StagedPath   string `json:"staged_path"`
	DiskUUID     string `json:"disk_uuid"`
}

type PendingMoveInspection struct {
	PendingMove
	VolumeState      string `json:"volume_state"`
	CurrentMount     string `json:"current_mount,omitempty"`
	OriginalState    string `json:"original_state"`
	DestinationState string `json:"destination_state"`
}

func pendingMovesDir() string { return filepath.Join(registry.Dir(), "pending-moves") }

func pendingRecordOK(p PendingMove, name string) bool {
	_, err := ulid.ParseStrict(p.ID)
	validPath := func(path string) bool { return filepath.IsAbs(path) && filepath.Clean(path) == path }
	return err == nil && p.Version == pendingMoveVersion && name == p.ID+".json" &&
		validPath(p.Source) && validPath(p.ExternalPath) && validPath(p.StagedPath) &&
		p.Source != p.ExternalPath && p.Original == filepath.Join(p.Source+MoveBackupSuffix, "original") &&
		filepath.Base(p.StagedPath) == "copy" &&
		strings.HasPrefix(filepath.Base(filepath.Dir(p.StagedPath)), ".extmover-copy-") &&
		filepath.Dir(filepath.Dir(p.StagedPath)) == filepath.Dir(p.ExternalPath)
}

func persistPendingMove(p PendingMove) error {
	dir, name := pendingMovesDir(), p.ID+".json"
	if !pendingRecordOK(p, name) {
		return errors.New("invalid pending-move identity or paths")
	}
	home, err := os.UserHomeDir()
	if err != nil || !filepath.IsAbs(home) {
		return errors.New("cannot resolve absolute home directory for recovery records")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	// The first operation may also create the application support hierarchy.
	// Sync its directory entries before any user data is renamed.
	if err := syncStateHierarchy(dir, home); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".pending-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	defer f.Close()
	data, err := json.Marshal(p)
	if err != nil {
		return err
	}
	if len(data) > maxPendingMoveBytes {
		return errors.New("pending-move record too large")
	}
	if _, err := f.Write(data); err != nil {
		return err
	}
	if err := f.Sync(); err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := moveExclusive(f.Name(), filepath.Join(dir, name)); err != nil {
		return err
	}
	return syncManifestDir(dir)
}

// syncStateHierarchy fsyncs every directory entry on the walk from dir up
// to home: each ancestor of dir, home included, is synced so the state
// hierarchy created by the first operation is durable before any user data
// is renamed. Every path on the walk must be a real directory.
//
// The walk terminates at home — the state hierarchy's anchor — or at the
// filesystem root when home is not an ancestor of dir: filepath.Dir("/")
// is "/", so a walk that only stopped at home would never terminate in
// that case. (Today dir derives from the same os.UserHomeDir value as
// home via registry.Dir, so home is always an ancestor; the root
// termination guards the invariant rather than a currently reachable
// input, e.g. against the two derivations ever diverging.)
func syncStateHierarchy(dir, home string) error {
	anchor := filepath.Clean(home)
	for path := dir; ; {
		info, err := os.Lstat(path)
		if err != nil {
			return err
		}
		if !info.IsDir() {
			return fmt.Errorf("recovery state path %q is not a real directory", path)
		}
		if path == anchor {
			break // The user's home is the state hierarchy's anchor.
		}
		parent := filepath.Dir(path)
		if parent == path {
			break // Filesystem root; home is not an ancestor. Stop, don't loop.
		}
		if err := syncManifestDir(parent); err != nil {
			return err
		}
		path = parent
	}
	return nil
}

func retirePendingMove(id string) error {
	dir := pendingMovesDir()
	if err := os.Remove(filepath.Join(dir, id+".json")); err != nil {
		return err
	}
	return syncManifestDir(dir)
}

func readPendingMove(dir *os.File, name string) (PendingMove, error) {
	var p PendingMove
	fd, err := unix.Openat(int(dir.Fd()), name, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		return p, err
	}
	f := os.NewFile(uintptr(fd), name)
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return p, err
	}
	if !fi.Mode().IsRegular() {
		return p, errors.New("not a regular record")
	}
	b, err := io.ReadAll(io.LimitReader(f, maxPendingMoveBytes+1))
	if err != nil {
		return p, err
	}
	if len(b) > maxPendingMoveBytes || json.Unmarshal(b, &p) != nil || !pendingRecordOK(p, name) {
		return p, errors.New("invalid, oversized or unsupported record")
	}
	return p, nil
}

func pendingPathState(path string) string {
	switch fi, err := os.Lstat(path); {
	case errors.Is(err, os.ErrNotExist):
		return "missing"
	case err != nil:
		return "unreadable"
	case fi.Mode()&os.ModeSymlink != 0:
		return "symlink_unverified"
	default:
		return "present_unverified"
	}
}

// InspectPendingMoves lists records without creating state or touching the
// contents of any copy. A bad record is reported without hiding good records.
func InspectPendingMoves(vols []disks.Volume) (moves []PendingMoveInspection, warnings []string) {
	path := pendingMovesDir()
	fd, err := unix.Open(path, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, []string{fmt.Sprintf("cannot inspect pending moves at %q: %v", path, err)}
	}
	dir := os.NewFile(uintptr(fd), path)
	defer dir.Close()
	names, err := dir.Readdirnames(-1)
	if err != nil {
		return nil, []string{fmt.Sprintf("cannot list pending moves at %q: %v", path, err)}
	}
	slices.Sort(names)
	for _, name := range names {
		if !strings.HasSuffix(name, ".json") {
			continue
		}
		p, err := readPendingMove(dir, name)
		if errors.Is(err, os.ErrNotExist) {
			continue // A concurrent successful move retired it.
		}
		if err != nil {
			warnings = append(warnings, fmt.Sprintf("cannot inspect pending move %q: %v", filepath.Join(path, name), err))
			continue
		}
		m := PendingMoveInspection{PendingMove: p, VolumeState: "unknown",
			OriginalState: pendingPathState(p.Original), DestinationState: "not_checked"}
		if p.DiskUUID != "" {
			m.VolumeState = "not_observed"
			for _, vol := range vols {
				if vol.UUID != p.DiskUUID {
					continue
				}
				m.CurrentMount = vol.MountPoint
				if filepath.Clean(vol.MountPoint) == volumeRoot(p.ExternalPath) {
					m.VolumeState = "mounted_at_expected_path"
					m.DestinationState = pendingPathState(p.ExternalPath)
				} else {
					m.VolumeState = "mounted_elsewhere"
				}
				break
			}
		}
		moves = append(moves, m)
	}
	return moves, warnings
}
