//go:build darwin && cgo

package macos

import (
	"io"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
)

// ReadPrivateAt reads only one current-user, single-link, private file in a
// pinned directory. Refuse replacement, growth and in-place changes. Never
// return the pathname in an error. Callers erase sensitive data after use.
func ReadPrivateAt(parent int, name string, limit int64) ([]byte, error) {
	if !filepath.IsLocal(name) || filepath.Base(name) != name || name == "." {
		return nil, ErrDisplayPath
	}
	fd, err := unix.Openat(parent, name, unix.O_RDONLY|unix.O_CLOEXEC|unix.O_NONBLOCK|unix.O_NOFOLLOW, 0)
	if err != nil {
		return nil, ErrDisplayPath
	}
	f := os.NewFile(uintptr(fd), "private")
	defer f.Close()
	var before, after unix.Stat_t
	if unix.Fstat(fd, &before) != nil || before.Uid != uint32(os.Geteuid()) || before.Nlink != 1 ||
		before.Mode != unix.S_IFREG|0600 || before.Size <= 0 || before.Size > limit {
		return nil, ErrDisplayPath
	}
	data := make([]byte, before.Size)
	if _, err := io.ReadFull(f, data); err != nil ||
		unix.Fstatat(parent, name, &after, unix.AT_SYMLINK_NOFOLLOW) != nil ||
		after.Dev != before.Dev || after.Ino != before.Ino || after.Uid != before.Uid || after.Mode != before.Mode ||
		after.Nlink != 1 || after.Size != before.Size || after.Mtim != before.Mtim || after.Ctim != before.Ctim {
		clear(data)
		return nil, ErrDisplayPath
	}
	return data, nil
}

// ReadWindowRecord opens the selected avd directory without following
// a link. Its permissions may differ from the per-user system temp root.
func ReadWindowRecord(path string) ([]byte, error) {
	fd, err := unix.Open(filepath.Dir(path), unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, ErrDisplayPath
	}
	defer unix.Close(fd)
	return ReadPrivateAt(fd, filepath.Base(path), 1024)
}

// OpenPrivateDirAt checks ownership and permissions on the opened inode.
// Only the workspace's outer runtime directory permits shared reads.
func OpenPrivateDirAt(parent int, name string, sharedRead bool) (int, unix.Stat_t, error) {
	var st unix.Stat_t
	fd, err := unix.Openat(parent, name, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0)
	if err != nil {
		return -1, st, err
	}
	if unix.Fstat(fd, &st) != nil || st.Uid != uint32(os.Geteuid()) || st.Mode&0022 != 0 ||
		(!sharedRead && st.Mode != unix.S_IFDIR|0700) {
		unix.Close(fd)
		return -1, st, ErrDisplayPath
	}
	return fd, st, nil
}
