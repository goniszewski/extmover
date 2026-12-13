// Package verify checks the contents and basic stat metadata of a copy.
// It does not assert ACL or sparse-block fidelity on macOS.
package verify

import (
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

type record struct {
	Mode            fs.FileMode
	Size            int64
	Modified        time.Time
	UID, GID, Flags uint32
	Digest          [sha256.Size]byte
	Target          string
	LinkGroup       string
	Attributes      map[string][sha256.Size]byte
}

type Manifest struct {
	entries map[string]record
	order   []string
	infos   map[string]fs.FileInfo
	Bytes   int64 // logical regular-file bytes, counted once per hard-link group
}

type inode struct{ device, number uint64 }
type links struct {
	first string
	want  uint64
	seen  uint64
}

func Read(ctx context.Context, root string, progress func(string)) (*Manifest, error) {
	m := &Manifest{entries: map[string]record{}, infos: map[string]fs.FileInfo{}}
	groups := map[inode]links{}
	err := filepath.WalkDir(root, func(path string, _ fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		fi, err := os.Lstat(path)
		if err != nil {
			return err
		}
		st, ok := fi.Sys().(*syscall.Stat_t)
		if !ok {
			return fmt.Errorf("%q: platform stat unavailable", rel)
		}
		rec := record{Mode: fi.Mode(), Modified: fi.ModTime().UTC(), UID: st.Uid, GID: st.Gid, Flags: flags(st)}
		switch {
		case fi.Mode().IsRegular():
			rec.Size = fi.Size()
			key := inode{uint64(st.Dev), uint64(st.Ino)}
			g, exists := groups[key]
			if !exists {
				g = links{first: rel, want: uint64(st.Nlink)}
				rec.Digest, err = digest(ctx, path, fi)
				m.Bytes += rec.Size
			} else {
				rec.Digest = m.entries[g.first].Digest
			}
			g.seen++
			groups[key] = g
			rec.LinkGroup = g.first
		case fi.IsDir():
		case fi.Mode()&fs.ModeSymlink != 0:
			rec.Target, err = os.Readlink(path)
		default:
			return fmt.Errorf("%q: unsupported file type %v", rel, fi.Mode().Type())
		}
		if err != nil {
			return fmt.Errorf("%q: %w", rel, err)
		}
		rec.Attributes, err = attributes(ctx, path)
		if err != nil {
			return fmt.Errorf("%q: %w", rel, err)
		}
		if after, err := os.Lstat(path); err != nil || !sameInfo(fi, after) {
			return fmt.Errorf("%q: changed during verification", rel)
		}
		m.entries[rel], m.infos[rel] = rec, fi
		m.order = append(m.order, rel)
		if progress != nil {
			progress(fmt.Sprintf("Checked %q", rel))
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	for _, g := range groups {
		if g.seen != g.want {
			return nil, fmt.Errorf("%q: hard link leaves the tree or changed during verification", g.first)
		}
	}
	return m, ctx.Err()
}

func Compare(want, got *Manifest, sameTree bool) error {
	for _, path := range want.order {
		a := want.entries[path]
		b, ok := got.entries[path]
		switch {
		case !ok:
			return fmt.Errorf("missing path %q", path)
		case a.Mode != b.Mode || a.UID != b.UID || a.GID != b.GID || a.Flags != b.Flags || !a.Modified.Equal(b.Modified):
			return fmt.Errorf("mode, ownership, file flags or modification time differs at %q", path)
		case a.Size != b.Size || a.Digest != b.Digest:
			return fmt.Errorf("size or SHA-256 differs at %q", path)
		case a.Target != b.Target:
			return fmt.Errorf("symlink target differs at %q", path)
		case !maps.Equal(a.Attributes, b.Attributes):
			return fmt.Errorf("extended attributes differ at %q", path)
		case a.LinkGroup != b.LinkGroup:
			return fmt.Errorf("hard-link topology differs at %q", path)
		case sameTree && !sameInfo(want.infos[path], got.infos[path]):
			return fmt.Errorf("filesystem identity or stat changed at %q", path)
		}
	}
	for _, path := range got.order {
		if _, ok := want.entries[path]; !ok {
			return fmt.Errorf("unexpected path %q", path)
		}
	}
	return nil
}

func sameInfo(a, b fs.FileInfo) bool {
	return b != nil && os.SameFile(a, b) && a.Mode() == b.Mode() &&
		a.Size() == b.Size() && a.ModTime().Equal(b.ModTime()) &&
		changed(a.Sys().(*syscall.Stat_t)).Equal(changed(b.Sys().(*syscall.Stat_t)))
}

func digest(ctx context.Context, path string, expected fs.FileInfo) ([sha256.Size]byte, error) {
	var sum [sha256.Size]byte
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return sum, err
	}
	defer f.Close()
	if fi, err := f.Stat(); err != nil || !sameInfo(expected, fi) {
		return sum, fmt.Errorf("file changed before hashing")
	}
	h := sha256.New()
	n, err := io.Copy(h, contextReader{ctx, f})
	if err != nil {
		return sum, err
	}
	if fi, err := f.Stat(); err != nil || !sameInfo(expected, fi) || n != expected.Size() {
		return sum, fmt.Errorf("file changed while hashing")
	}
	copy(sum[:], h.Sum(nil))
	return sum, nil
}

type contextReader struct {
	ctx context.Context
	r   io.Reader
}

func (r contextReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.r.Read(p)
}

// ValidateLinks checks relative links in a tree without accessing external
// files. Relative links that escape the relocation root would acquire a
// new meaning on another volume. A 40-link cap also rejects in-tree cycles.
func (m *Manifest) ValidateLinks() error {
	for _, path := range m.order {
		if m.entries[path].Mode&fs.ModeSymlink == 0 {
			continue
		}
		var stack []string
		pending := splitRelative(path)
		follows := 0
		for len(pending) > 0 {
			part := pending[0]
			pending = pending[1:]
			switch part {
			case "", ".":
				continue
			case "..":
				if len(stack) == 0 {
					return fmt.Errorf("%q: relative symlink escapes the relocation tree", path)
				}
				stack = stack[:len(stack)-1]
			default:
				stack = append(stack, part)
				r, ok := m.entries[strings.Join(stack, string(filepath.Separator))]
				if !ok || r.Mode&fs.ModeSymlink == 0 {
					continue
				}
				if filepath.IsAbs(r.Target) {
					// Absolute link semantics are unchanged by relocation.
					pending = nil
					continue
				}
				follows++
				if follows > 40 {
					return fmt.Errorf("%q: symlink cycle or chain exceeds 40 hops", path)
				}
				stack = stack[:len(stack)-1]
				pending = append(splitRelative(r.Target), pending...)
			}
		}
	}
	return nil
}

func splitRelative(s string) []string { return strings.Split(s, string(filepath.Separator)) }
