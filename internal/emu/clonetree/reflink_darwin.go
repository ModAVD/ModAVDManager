package clonetree

import "golang.org/x/sys/unix"

func reflink(from, to string) error {
	return unix.Clonefile(from, to, unix.CLONE_NOFOLLOW)
}
