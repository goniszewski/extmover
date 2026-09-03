package mover

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"

	"extmover/internal/registry"
)

var (
	ErrDiskOffline     = errors.New("external disk is offline")
	ErrExternalMissing = errors.New("external copy not found")
	ErrAlreadySymlink  = errors.New("source is already a symlink")
)

type MoveOptions struct {
	Source      string
	Destination string // full destination path (not parent dir)
	DiskUUID    string
	DiskName    string
	ProgressFn  func(line string)
}

type RestoreOptions struct {
	Entry      *registry.Entry
	KeepCopy   bool
	ProgressFn func(line string)
}

func Move(opts MoveOptions) (*registry.Entry, error) {
	src, err := filepath.Abs(opts.Source)
	if err != nil {
		return nil, fmt.Errorf("resolve source: %w", err)
	}

	fi, err := os.Lstat(src)
	if err != nil {
		return nil, fmt.Errorf("stat source: %w", err)
	}
	if fi.Mode()&os.ModeSymlink != 0 {
		return nil, ErrAlreadySymlink
	}

	dst := opts.Destination
	if _, err := os.Lstat(dst); err == nil {
		return nil, fmt.Errorf("destination already exists: %s", dst)
	}

	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return nil, fmt.Errorf("create destination parent: %w", err)
	}

	// measure source up front so we can pre-flight free space and reuse the
	// value for the post-copy verification
	srcSize, err := dirSize(src)
	if err != nil {
		return nil, fmt.Errorf("measure source: %w", err)
	}
	if free := freeSpace(filepath.Dir(dst)); free > 0 && uint64(srcSize)*105/100 > free {
		return nil, fmt.Errorf(
			"insufficient free space on destination: need ~%d bytes, have %d",
			srcSize, free)
	}

	// copy
	if err := copyPath(src, dst, fi.IsDir(), opts.ProgressFn); err != nil {
		os.RemoveAll(dst)
		return nil, fmt.Errorf("copy: %w", err)
	}

	// verify size
	dstSize, err := dirSize(dst)
	if err != nil {
		os.RemoveAll(dst)
		return nil, fmt.Errorf("measure destination: %w", err)
	}
	if srcSize > 0 && abs64(srcSize-dstSize)*100/srcSize > 1 {
		os.RemoveAll(dst)
		return nil, fmt.Errorf("size mismatch: src=%d dst=%d", srcSize, dstSize)
	}

	backup := src + ".pre-symlink-backup"
	if err := os.Rename(src, backup); err != nil {
		os.RemoveAll(dst)
		return nil, fmt.Errorf("rename source to backup: %w", err)
	}

	if err := os.Symlink(dst, src); err != nil {
		// rollback
		os.Rename(backup, src)
		os.RemoveAll(dst)
		return nil, fmt.Errorf("create symlink: %w", err)
	}

	if err := os.RemoveAll(backup); err != nil {
		// non-fatal: symlink is set up, backup is just disk waste
		fmt.Fprintf(os.Stderr, "warning: could not remove backup %s: %v\n", backup, err)
	}

	return &registry.Entry{
		Source:       src,
		ExternalPath: dst,
		DiskUUID:     opts.DiskUUID,
		DiskName:     opts.DiskName,
		SizeBytes:    dstSize,
	}, nil
}

func Restore(opts RestoreOptions) error {
	e := opts.Entry
	src := e.Source

	fi, err := os.Lstat(src)
	if err != nil {
		return fmt.Errorf("stat source symlink: %w", err)
	}
	if fi.Mode()&os.ModeSymlink == 0 {
		return fmt.Errorf("%s is not a symlink", src)
	}

	if _, err := os.Stat(e.ExternalPath); err != nil {
		return ErrDiskOffline
	}

	extFi, err := os.Stat(e.ExternalPath)
	if err != nil {
		return fmt.Errorf("stat external: %w", err)
	}

	tmp := src + ".restore-tmp"
	if err := copyPath(e.ExternalPath, tmp, extFi.IsDir(), opts.ProgressFn); err != nil {
		os.RemoveAll(tmp)
		return fmt.Errorf("copy back: %w", err)
	}

	// verify
	extSize, _ := dirSize(e.ExternalPath)
	tmpSize, _ := dirSize(tmp)
	if extSize > 0 && abs64(extSize-tmpSize)*100/extSize > 1 {
		os.RemoveAll(tmp)
		return fmt.Errorf("restore size mismatch: ext=%d tmp=%d", extSize, tmpSize)
	}

	if err := os.Remove(src); err != nil {
		os.RemoveAll(tmp)
		return fmt.Errorf("remove symlink: %w", err)
	}

	if err := os.Rename(tmp, src); err != nil {
		// Try to re-create symlink so we don't leave things broken
		if symErr := os.Symlink(e.ExternalPath, src); symErr != nil {
			os.RemoveAll(tmp)
			return fmt.Errorf("rename restored copy: %w (and restoring symlink failed: %v)", err, symErr)
		}
		os.RemoveAll(tmp)
		return fmt.Errorf("rename restored copy: %w", err)
	}

	if !opts.KeepCopy {
		if err := os.RemoveAll(e.ExternalPath); err != nil {
			fmt.Fprintf(os.Stderr, "warning: could not remove external copy %s: %v\n", e.ExternalPath, err)
		}
	}
	return nil
}

func Repair(e *registry.Entry, currentMountPoint string) error {
	// Check if symlink target is accessible
	if _, err := os.Stat(e.ExternalPath); err == nil {
		return nil // already fine
	}

	if currentMountPoint == "" {
		return ErrDiskOffline
	}

	// Disk is mounted but path changed — recompute external path under new mount point
	// ExternalPath was <oldMount>/<rest>; find the relative part after old mount
	oldMount := volumeRoot(e.ExternalPath)
	if oldMount == "" {
		return ErrExternalMissing
	}
	rel := strings.TrimPrefix(e.ExternalPath, oldMount)
	newExternal := filepath.Join(currentMountPoint, rel)

	if _, err := os.Stat(newExternal); err != nil {
		return ErrExternalMissing
	}

	// Fix symlink: remove old, create new
	if err := os.Remove(e.Source); err != nil {
		return fmt.Errorf("remove broken symlink: %w", err)
	}
	if err := os.Symlink(newExternal, e.Source); err != nil {
		return fmt.Errorf("create repaired symlink: %w", err)
	}
	e.ExternalPath = newExternal
	return nil
}

func copyPath(src, dst string, isDir bool, progressFn func(string)) error {
	if isDir {
		return rsyncDir(src, dst, progressFn)
	}
	return dittoFile(src, dst)
}

func rsyncDir(src, dst string, progressFn func(string)) error {
	srcArg := strings.TrimRight(src, "/") + "/"
	cmd := exec.Command("rsync", "-aH", "--progress", srcArg, dst+"/")
	if progressFn != nil {
		pr, pw := io.Pipe()
		cmd.Stdout = pw
		cmd.Stderr = pw
		if err := cmd.Start(); err != nil {
			pw.Close()
			return err
		}
		// Close pw when the process exits so the scanner sees EOF.
		errCh := make(chan error, 1)
		go func() {
			err := cmd.Wait()
			pw.Close()
			errCh <- err
		}()
		scanner := bufio.NewScanner(pr)
		for scanner.Scan() {
			progressFn(scanner.Text())
		}
		return <-errCh
	}
	return cmd.Run()
}

func dittoFile(src, dst string) error {
	return exec.Command("ditto", src, dst).Run()
}

func dirSize(path string) (int64, error) {
	out, err := exec.Command("du", "-sk", path).Output()
	if err != nil {
		return 0, err
	}
	fields := strings.Fields(string(out))
	if len(fields) == 0 {
		return 0, fmt.Errorf("unexpected du output")
	}
	kb, err := strconv.ParseInt(fields[0], 10, 64)
	if err != nil {
		return 0, err
	}
	return kb * 1024, nil
}

// freeSpace returns bytes available to the current user at path, or 0 if the
// filesystem cannot be queried (the caller then skips the free-space check).
func freeSpace(path string) uint64 {
	var st syscall.Statfs_t
	if err := syscall.Statfs(path, &st); err != nil {
		return 0
	}
	return uint64(st.Bavail) * uint64(st.Bsize)
}

func abs64(v int64) int64 {
	if v < 0 {
		return -v
	}
	return v
}

// volumeRoot returns the /Volumes/<name> prefix of a path, or "".
func volumeRoot(path string) string {
	if !strings.HasPrefix(path, "/Volumes/") {
		return ""
	}
	parts := strings.SplitN(path[len("/Volumes/"):], "/", 2)
	return "/Volumes/" + parts[0]
}
