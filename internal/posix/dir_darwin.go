package posix

import (
	"os"

	"golang.org/x/sys/unix"
)

// OpenOwnedDirAt pins the directory itself before checking its owner and
// writers. Callers decide whether to allow reads by other users.
func OpenOwnedDirAt(parent int, name string) (int, unix.Stat_t, error) {
	var st unix.Stat_t
	fd, err := unix.Openat(parent, name, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0)
	if err != nil {
		return -1, st, err
	}
	if unix.Fstat(fd, &st) != nil || st.Uid != uint32(os.Geteuid()) || st.Mode&0022 != 0 {
		unix.Close(fd)
		return -1, st, os.ErrPermission
	}
	return fd, st, nil
}
