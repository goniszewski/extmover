package mover

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"extmover/internal/disks"
	"extmover/internal/registry"
	"extmover/internal/state"
	"extmover/internal/verify"
)

var (
	ErrDiskOffline     = errors.New("external disk is offline or mounted at a different path")
	ErrExternalMissing = errors.New("external copy not found")
	ErrAlreadySymlink  = errors.New("source is already a symlink")
)

type checkpoint func(phase string, entry *registry.Entry, staged string, original fs.FileInfo) error

type copier func(context.Context, string, string, bool, func(string)) error

type MoveOptions struct {
	Source      string
	Destination string
	DiskUUID    string
	DiskName    string
	ProgressFn  func(line string)
	Context     context.Context
	copy        copier
	checkpoint  checkpoint
}

type RestoreOptions struct {
	Entry      *registry.Entry
	KeepCopy   bool // Currently always retained, pending native metadata qualification.
	ProgressFn func(line string)
	Context    context.Context
	copy       copier
	checkpoint checkpoint
}

func Move(o MoveOptions) (*registry.Entry, error) {
	ctx := operationContext(o.Context)
	src, err := canonicalPath(o.Source)
	if err != nil {
		return nil, err
	}
	dst, err := canonicalPath(o.Destination)
	if err != nil {
		return nil, err
	}
	if err := validatePaths(src, dst); err != nil {
		return nil, err
	}
	if err := movePolicy(src); err != nil {
		return nil, err
	}
	fi, err := os.Lstat(src)
	if err != nil {
		return nil, fmt.Errorf("inspect source: %w", err)
	}
	if fi.Mode()&os.ModeSymlink != 0 {
		return nil, ErrAlreadySymlink
	}
	if err := absent(dst); err != nil {
		return nil, err
	}
	if err := verifyVolume(o.DiskUUID, dst); err != nil {
		return nil, err
	}
	if err := prepareDestination(o.DiskUUID, dst); err != nil {
		return nil, err
	}
	stage, err := os.MkdirTemp(filepath.Dir(dst), ".extmover-stage-")
	if err != nil {
		return nil, fmt.Errorf("create destination staging directory: %w", err)
	}
	// Once a copy may contain user bytes, leave it on errors rather than
	// run recursive cleanup on a path whose volume may have changed.
	staged := filepath.Join(stage, "data")
	entry := &registry.Entry{Source: src, ExternalPath: dst, DiskUUID: o.DiskUUID, DiskName: o.DiskName}
	if err := record(o.checkpoint, "copying", entry, staged, fi); err != nil {
		return nil, err
	}
	manifest, err := verifiedCopy(ctx, src, staged, fi.IsDir(), o.copy, o.ProgressFn, func() error {
		return record(o.checkpoint, "verifying", entry, staged, fi)
	})
	if err != nil {
		return nil, fmt.Errorf("%w; original left in place, inspect staging at %q", err, stage)
	}
	backupDir, err := os.MkdirTemp(filepath.Dir(src), ".extmover-original-")
	if err != nil {
		return nil, fmt.Errorf("reserve original backup: %w; verified copy at %q", err, staged)
	}
	backup := filepath.Join(backupDir, "data")
	entry.RecoveryPath, entry.SizeBytes = backup, manifest.Bytes
	if err := os.Symlink(dst, backup); err != nil {
		return nil, fmt.Errorf("prepare replacement link: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := verifyVolume(o.DiskUUID, dst); err != nil {
		return nil, err
	}
	if err := sameNode(src, fi); err != nil {
		return nil, err
	}
	if err := record(o.checkpoint, "committing", entry, staged, fi); err != nil {
		return nil, err
	}
	if err := renameExclusive(staged, dst); err != nil {
		return nil, fmt.Errorf("publish verified copy without overwriting: %w; staging at %q", err, stage)
	}
	if err := exchange(src, backup); err != nil {
		return nil, fmt.Errorf("original and destination retained; replace source with link: %w", err)
	}
	_ = os.Remove(stage) // only removes an empty directory
	return entry, nil
}

func Restore(o RestoreOptions) error {
	ctx := operationContext(o.Context)
	if o.Entry == nil {
		return errors.New("no registry entry selected")
	}
	e := o.Entry
	src, err := canonicalPath(e.Source)
	if err != nil {
		return err
	}
	dst, err := canonicalPath(e.ExternalPath)
	if err != nil {
		return err
	}
	if err = validatePaths(src, dst); err != nil {
		return err
	}
	link, err := expectedLink(src, dst)
	if err != nil {
		return err
	}
	if err := verifyVolume(e.DiskUUID, dst); err != nil {
		return err
	}
	ext, err := os.Lstat(dst)
	if errors.Is(err, os.ErrNotExist) {
		return ErrExternalMissing
	}
	if err != nil {
		return fmt.Errorf("inspect external copy: %w", err)
	}
	if ext.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("external path %q is now a symlink; inspect both paths manually", dst)
	}
	stage, err := os.MkdirTemp(filepath.Dir(src), ".extmover-restore-")
	if err != nil {
		return fmt.Errorf("create restore staging directory: %w", err)
	}
	staged := filepath.Join(stage, "data")
	if err := record(o.checkpoint, "copying", e, staged, link); err != nil {
		return err
	}
	if _, err := verifiedCopy(ctx, dst, staged, ext.IsDir(), o.copy, o.ProgressFn, func() error {
		return record(o.checkpoint, "verifying", e, staged, link)
	}); err != nil {
		return fmt.Errorf("%w; external copy and source link unchanged, inspect staging at %q", err, stage)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := verifyVolume(e.DiskUUID, dst); err != nil {
		return err
	}
	if err := sameNode(src, link); err != nil {
		return err
	}
	if err := record(o.checkpoint, "committing", e, staged, link); err != nil {
		return err
	}
	if err := exchange(staged, src); err != nil {
		return fmt.Errorf("restore commit failed: %w; verified copy at %q", err, staged)
	}
	// Leave the old link in staging for journal/recovery work. Never remove
	// the external copy here: macOS metadata and durable cleanup are not qualified.
	return nil
}

func Repair(e *registry.Entry, currentMountPoint string) error {
	if e == nil {
		return errors.New("no registry entry selected")
	}
	if currentMountPoint == "" {
		return ErrDiskOffline
	}
	src, err := canonicalPath(e.Source)
	if err != nil {
		return err
	}
	oldRoot := volumeRoot(e.ExternalPath)
	if oldRoot == "" {
		return ErrExternalMissing
	}
	rel, err := filepath.Rel(oldRoot, e.ExternalPath)
	if err != nil || rel == "." || !within(oldRoot, e.ExternalPath) {
		return ErrExternalMissing
	}
	next, err := canonicalPath(filepath.Join(currentMountPoint, rel))
	if err != nil {
		return err
	}
	fi, err := os.Lstat(next)
	if errors.Is(err, os.ErrNotExist) {
		return ErrExternalMissing
	}
	if err != nil {
		return fmt.Errorf("inspect repair target: %w", err)
	}
	if fi.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("repair target %q is a symlink; inspect it first", next)
	}
	if err := verifyVolume(e.DiskUUID, next); err != nil {
		return err
	}
	link, err := expectedLink(src, e.ExternalPath)
	if err != nil {
		return err
	}
	if next == e.ExternalPath {
		return nil
	}
	stage, err := os.MkdirTemp(filepath.Dir(src), ".extmover-repair-")
	if err != nil {
		return err
	}
	newLink := filepath.Join(stage, "link")
	if err := os.Symlink(next, newLink); err != nil {
		return err
	}
	if err := sameNode(src, link); err != nil {
		return err
	}
	if err := exchange(newLink, src); err != nil {
		return fmt.Errorf("replace managed link: %w", err)
	}
	e.ExternalPath = next
	return nil
}

func verifiedCopy(ctx context.Context, src, dst string, dir bool, copy copier, progress func(string), checking func() error) (*verify.Manifest, error) {
	if copy == nil {
		copy = copyPath
	}
	before, err := verify.Read(ctx, src, progress)
	if err != nil {
		return nil, fmt.Errorf("read source manifest: %w", err)
	}
	if err := before.ValidateLinks(); err != nil {
		return nil, err
	}
	if err := checkSpace(filepath.Dir(dst), before.Bytes); err != nil {
		return nil, err
	}
	if progress != nil {
		progress("Copying to private staging")
	}
	if err := copy(ctx, src, dst, dir, progress); err != nil {
		return nil, fmt.Errorf("copy failed: %w", err)
	}
	if err := checking(); err != nil {
		return nil, err
	}
	if err := state.SyncTree(ctx, dst); err != nil {
		return nil, fmt.Errorf("sync staged data: %w", err)
	}
	afterCopy, err := verify.Read(ctx, dst, progress)
	if err != nil {
		return nil, fmt.Errorf("read destination manifest: %w", err)
	}
	if err := verify.Compare(before, afterCopy, false); err != nil {
		return nil, fmt.Errorf("copy verification failed: %w", err)
	}
	afterSource, err := verify.Read(ctx, src, progress)
	if err != nil {
		return nil, fmt.Errorf("recheck source: %w", err)
	}
	if err := verify.Compare(before, afterSource, true); err != nil {
		return nil, fmt.Errorf("source changed during transfer; close applications and retry: %w", err)
	}
	return afterCopy, ctx.Err()
}

func record(hook checkpoint, phase string, entry *registry.Entry, staged string, original fs.FileInfo) error {
	if hook == nil {
		return nil
	}
	return hook(phase, entry, staged, original)
}

func operationContext(ctx context.Context) context.Context {
	if ctx == nil {
		return context.Background()
	}
	return ctx
}

func copyPath(ctx context.Context, src, dst string, isDir bool, progress func(string)) error {
	var cmd *exec.Cmd
	if runtime.GOOS == "darwin" {
		cmd = exec.CommandContext(ctx, "/usr/bin/ditto", "--rsrc", "--extattr", "--acl", "--qtn", "-V", src, dst)
	} else if isDir {
		cmd = exec.CommandContext(ctx, "rsync", "-aH", "--progress", src+"/", dst+"/")
	} else {
		cmd = exec.CommandContext(ctx, "ditto", src, dst)
	}
	if progress == nil {
		cmd.Stderr = os.Stderr
		return cmd.Run()
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	cmd.Stderr = cmd.Stdout
	if err := cmd.Start(); err != nil {
		return err
	}
	r := bufio.NewReader(out)
	for {
		line, readErr := r.ReadString('\n')
		if len(line) > 0 {
			progress(strings.TrimRight(line, "\r\n"))
		}
		if readErr != nil {
			break
		}
	}
	err = cmd.Wait()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return err
}

func verifyVolume(uuid, dst string) error {
	if uuid == "" {
		return nil // interface callers supply UUID; direct tests use disposable local paths
	}
	v, err := disks.FindByUUID(uuid)
	if err != nil || v.MountPoint == dst || !within(v.MountPoint, dst) {
		return fmt.Errorf("%w: expected %q at %q; reconnect the drive or run repair", ErrDiskOffline, uuid, dst)
	}
	return nil
}

func prepareDestination(uuid, dst string) error {
	parent := filepath.Dir(dst)
	if uuid == "" {
		return os.MkdirAll(parent, 0o755)
	}
	v, err := disks.FindByUUID(uuid)
	if err != nil {
		return ErrDiskOffline
	}
	if v.Filesystem != "apfs" {
		return fmt.Errorf("filesystem %q is not qualified for new moves; choose an APFS volume", v.Filesystem)
	}
	if parent == v.MountPoint {
		return nil
	}
	if !within(v.MountPoint, parent) {
		return ErrDiskOffline
	}
	// Deliberately do not mkdir -p on a volume path: after a disconnect
	// that could recreate a missing mount directory on the internal disk.
	if err := os.Mkdir(parent, 0o755); err != nil && !errors.Is(err, os.ErrExist) {
		return fmt.Errorf("create destination directory: %w", err)
	}
	return verifyVolume(uuid, dst)
}

// volumeRoot returns the /Volumes/<name> prefix of a path, or "".
func volumeRoot(path string) string {
	if !strings.HasPrefix(path, "/Volumes/") {
		return ""
	}
	parts := strings.SplitN(path[len("/Volumes/"):], "/", 2)
	return "/Volumes/" + parts[0]
}
