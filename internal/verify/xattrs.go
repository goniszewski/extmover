package verify

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"

	"golang.org/x/sys/unix"
)

// Hash readable attribute names and bytes without following symlinks. This
// includes resource fork/FinderInfo attributes where the filesystem exposes
// them. Treat unreadable or unsupported attributes as failed verification.
func attributes(ctx context.Context, path string) (map[string][sha256.Size]byte, error) {
	out := map[string][sha256.Size]byte{}
	names, err := readAttribute(func(b []byte) (int, error) { return unix.Llistxattr(path, b) })
	if err != nil {
		return nil, fmt.Errorf("list extended attributes: %w", err)
	}
	for _, name := range bytes.Split(names, []byte{0}) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if len(name) == 0 {
			continue
		}
		val, err := readAttribute(func(b []byte) (int, error) { return unix.Lgetxattr(path, string(name), b) })
		if err != nil {
			return nil, fmt.Errorf("read extended attribute %q: %w", name, err)
		}
		out[string(name)] = sha256.Sum256(val)
	}
	return out, nil
}

func readAttribute(read func([]byte) (int, error)) ([]byte, error) {
	const max = 64 << 20 // do not allocate unbounded memory for a metadata value
	n, err := read(nil)
	if err != nil || n == 0 {
		return nil, err
	}
	if n < 0 || n > max {
		return nil, fmt.Errorf("extended attribute size %d exceeds supported bounds", n)
	}
	buf := make([]byte, n)
	actual, err := read(buf)
	if err != nil {
		return nil, err
	}
	if actual != n {
		return nil, fmt.Errorf("extended attributes changed during verification")
	}
	return buf, nil
}
