package mover

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

// canonicalPath resolves existing ancestors, never the final component.
func canonicalPath(p string) (string, error) {
	if p == "" {
		return "", errors.New("empty operation path")
	}
	p, err := filepath.Abs(p)
	if err != nil {
		return "", err
	}
	parent, err := resolveParent(filepath.Dir(p))
	if err != nil {
		return "", fmt.Errorf("resolve parent of %q: %w", p, err)
	}
	return filepath.Join(parent, filepath.Base(p)), nil
}

func resolveParent(p string) (string, error) {
	resolved, err := filepath.EvalSymlinks(p)
	if err == nil || !errors.Is(err, os.ErrNotExist) {
		return resolved, err
	}
	// Do not treat a broken symlink as a directory waiting to be created.
	if _, lerr := os.Lstat(p); !errors.Is(lerr, os.ErrNotExist) {
		return "", err
	}
	parent := filepath.Dir(p)
	if parent == p {
		return "", err
	}
	resolved, err = resolveParent(parent)
	if err != nil {
		return "", err
	}
	return filepath.Join(resolved, filepath.Base(p)), nil
}

func within(root, path string) bool {
	rel, err := filepath.Rel(root, path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func validatePaths(a, b string) error {
	if a == b || within(a, b) || within(b, a) || ancestorIdentity(a, b) || ancestorIdentity(b, a) {
		return fmt.Errorf("operation paths overlap: %q and %q", a, b)
	}
	for _, p := range []string{a, b} {
		for _, protected := range []string{"/System", "/usr", "/bin", "/sbin", "/dev", "/etc", "/private/etc"} {
			if within(protected, p) {
				return fmt.Errorf("protected location %q: choose a user-owned path", p)
			}
		}
	}
	return nil
}

// Detect case-folding and path aliases even when the textual paths differ.
func ancestorIdentity(root, child string) bool {
	fi, err := os.Lstat(root)
	if err != nil {
		return false
	}
	for {
		if candidate, err := os.Lstat(child); err == nil && os.SameFile(fi, candidate) {
			return true
		}
		next := filepath.Dir(child)
		if next == child {
			return false
		}
		child = next
	}
}

func movePolicy(source string) error {
	home, err := os.UserHomeDir()
	if err == nil {
		for _, name := range []string{"Containers", "Group Containers"} {
			base := filepath.Join(home, "Library", name)
			if within(base, source) || within(source, base) {
				return fmt.Errorf("sandbox container data at %q is not qualified for relocation", source)
			}
		}
	}
	for _, base := range []string{"/Applications", "/Library"} {
		if within(base, source) || within(source, base) {
			return fmt.Errorf("application and system-managed locations are not qualified for new moves: %q", source)
		}
	}
	for _, component := range strings.Split(source, string(filepath.Separator)) {
		if strings.HasSuffix(strings.ToLower(component), ".app") {
			return fmt.Errorf("application bundles are not qualified for new moves: %q", source)
		}
	}
	return nil
}

func absent(path string) error {
	if _, err := os.Lstat(path); err == nil {
		return fmt.Errorf("destination already exists: %q", path)
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("inspect destination: %w", err)
	}
	return nil
}

func sameNode(path string, expected fs.FileInfo) error {
	actual, err := os.Lstat(path)
	if err != nil || !os.SameFile(expected, actual) || actual.Mode() != expected.Mode() ||
		actual.Size() != expected.Size() || !actual.ModTime().Equal(expected.ModTime()) {
		return fmt.Errorf("%q changed before commit; inspect both copies before retrying", path)
	}
	return nil
}

func expectedLink(path, expected string) (fs.FileInfo, error) {
	return expectedLinkAt(path, path, expected)
}

func expectedLinkAt(path, originalLocation, expected string) (fs.FileInfo, error) {
	link, err := os.Lstat(path)
	if err != nil {
		return nil, fmt.Errorf("inspect managed link: %w", err)
	}
	if link.Mode()&fs.ModeSymlink == 0 {
		return nil, fmt.Errorf("%q is no longer a symlink; both copies must be reviewed manually", path)
	}
	target, err := os.Readlink(path)
	if err != nil {
		return nil, fmt.Errorf("read managed link: %w", err)
	}
	if !filepath.IsAbs(target) {
		target = filepath.Join(filepath.Dir(originalLocation), target)
	}
	if filepath.Clean(target) != expected {
		return nil, fmt.Errorf("%q points to %q, not registered target %q; inspect before retrying", path, target, expected)
	}
	return link, nil
}

func checkSpace(path string, bytes int64) error {
	var st syscall.Statfs_t
	if err := syscall.Statfs(path, &st); err != nil {
		return fmt.Errorf("check destination space: %w", err)
	}
	block := uint64(st.Bsize)
	if block == 0 {
		return errors.New("destination reports an invalid filesystem block size")
	}
	if bytes > 0 && (uint64(bytes)-1)/block+1 > uint64(st.Bavail) {
		return fmt.Errorf("not enough available destination space for %d logical bytes", bytes)
	}
	return nil
}
