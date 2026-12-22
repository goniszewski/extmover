//go:build darwin

package mover

import (
	"crypto/sha256"
	"encoding/hex"
	"sort"
	"strings"

	"golang.org/x/sys/unix"
)

// xattrMap records the extended attributes of path as name -> hex SHA-256 of
// the value, excluding systemXAttrs. The NOFOLLOW variants are used so a
// path swapped for a symlink mid-walk cannot redirect the read. Symlink
// entries are never passed here (see manifestEntryFor).
func xattrMap(path string) (map[string]string, error) {
	names, err := listXattrNames(path)
	if err != nil {
		return nil, err
	}
	var m map[string]string
	for _, name := range names {
		if systemXAttrs[name] {
			continue
		}
		val, err := xattrValue(path, name)
		if err != nil {
			return nil, err
		}
		sum := sha256.Sum256(val)
		if m == nil {
			m = make(map[string]string)
		}
		m[name] = hex.EncodeToString(sum[:])
	}
	return m, nil
}

func listXattrNames(path string) ([]string, error) {
	sz, err := unix.Llistxattr(path, nil)
	if err != nil {
		return nil, err
	}
	if sz == 0 {
		return nil, nil
	}
	buf := make([]byte, sz)
	sz, err = unix.Llistxattr(path, buf)
	if err != nil {
		return nil, err
	}
	var names []string
	for _, s := range strings.Split(string(buf[:sz]), "\x00") {
		if s != "" {
			names = append(names, s)
		}
	}
	sort.Strings(names)
	return names, nil
}

func xattrValue(path, name string) ([]byte, error) {
	sz, err := unix.Lgetxattr(path, name, nil)
	if err != nil {
		return nil, err
	}
	buf := make([]byte, sz)
	sz, err = unix.Lgetxattr(path, name, buf)
	if err != nil {
		return nil, err
	}
	return buf[:sz], nil
}
