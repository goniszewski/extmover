package mover

import "golang.org/x/sys/unix"

func moveExclusive(src, dst string) error {
	return unix.RenamexNp(src, dst, unix.RENAME_EXCL)
}
