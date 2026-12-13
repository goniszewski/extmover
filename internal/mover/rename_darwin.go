package mover

import "golang.org/x/sys/unix"

func renameExclusive(src, dst string) error {
	return unix.RenamexNp(src, dst, unix.RENAME_EXCL)
}

func exchange(src, dst string) error {
	return unix.RenamexNp(src, dst, unix.RENAME_SWAP)
}
