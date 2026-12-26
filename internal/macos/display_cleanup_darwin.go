//go:build darwin && cgo

package macos

import (
	"fmt"
	"os"

	"golang.org/x/sys/unix"

	"modavd/internal/displayproto"
)

// RetireDisplay is best-effort cleanup after an abnormal exit. The caller
// matched the journal to the boot under the window lock. Never scan temp,
// follow links, or reclaim a node just because its recorded PID went away.
func RetireDisplay(p, q Process, key string) {
	if p.PID == 0 || p.Created == 0 || q.PID == 0 || q.Created == 0 || p.Alive() {
		return
	}
	root, err := userTemp()
	if err != nil {
		return
	}
	path, err := displayAddress(root, key)
	if err != nil {
		return
	}
	parent, _, err := openDir(unix.AT_FDCWD, root)
	if err != nil {
		return
	}
	defer unix.Close(parent)
	name := "mv." + key
	fd, dir, err := openDir(parent, name)
	if err == nil {
		defer unix.Close(fd)
		if unix.Flock(fd, unix.LOCK_EX|unix.LOCK_NB) != nil || !checkNode(parent, name, &dir) {
			return
		}
		var node unix.Stat_t
		err = unix.Fstatat(fd, "w", &node, unix.AT_SYMLINK_NOFOLLOW)
		if err == nil {
			if node.Mode != unix.S_IFSOCK|0600 || node.Uid != dir.Uid || node.Nlink != 1 ||
				!refusesConnection(path) || !checkNode(parent, name, &dir) || !checkNode(fd, "w", &node) ||
				unix.Unlinkat(fd, "w", 0) != nil {
				return
			}
		} else if err != unix.ENOENT {
			return
		}
		// APFS includes child entries in a directory's link count. Read it
		// again from the locked descriptor after unlinking the socket.
		var empty unix.Stat_t
		if unix.Fstat(fd, &empty) == nil && empty.Mode == dir.Mode && empty.Uid == dir.Uid && checkNode(parent, name, &empty) {
			_ = unix.Unlinkat(parent, name, unix.AT_REMOVEDIR)
		}
	} else if err != errDisplayPending {
		return
	}

	lock := fmt.Sprintf(displayproto.InputLockPrefix+"%d.%d", q.PID, q.Created)
	f, err := unix.Openat(parent, lock, unix.O_RDWR|unix.O_CLOEXEC|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return
	}
	defer unix.Close(f)
	var st unix.Stat_t
	if unix.Fstat(f, &st) == nil && st.Mode == unix.S_IFREG|0600 && st.Size == 0 &&
		st.Nlink == 1 && st.Uid == uint32(os.Geteuid()) && unix.Flock(f, unix.LOCK_EX|unix.LOCK_NB) == nil &&
		checkNode(parent, lock, &st) {
		_ = unix.Unlinkat(parent, lock, 0)
	}
}

// Also protect v1 listeners predating the directory lock. No bytes or
// descriptors are sent. Anything except a definite refusal leaves it alone.
func refusesConnection(path string) bool {
	fd, err := unix.Socket(unix.AF_UNIX, unix.SOCK_STREAM, 0)
	if err != nil {
		return false
	}
	defer unix.Close(fd)
	unix.CloseOnExec(fd)
	return unix.SetNonblock(fd, true) == nil && unix.Connect(fd, &unix.SockaddrUnix{Name: path}) == unix.ECONNREFUSED
}
