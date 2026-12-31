//go:build darwin && cgo

package root

import (
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/unix"

	"modavd/internal/errs"
	"modavd/internal/posix"
)

// Resolve only the chosen workspace. Both startup and credential reads walk
// the same pinned path. Only startup creates directories or narrows access.
func (r *Root) nextDirectory(create, discovery bool) (int, error) {
	root, err := filepath.EvalSymlinks(r.Dir)
	if err != nil {
		return -1, err
	}
	fd, err := unix.Open(root, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return -1, err
	}
	child := func(name string, discovery bool) (int, error) {
		if create {
			if err := unix.Mkdirat(fd, name, 0700); err != nil && err != unix.EEXIST {
				return -1, err
			}
		}
		next, st, err := posix.OpenOwnedDirAt(fd, name)
		if err != nil {
			return -1, err
		}
		if name == "runtime" || st.Mode&0077 == 0 {
			return next, nil
		}
		// Legacy QEMU discovery directories may be 0755. Never repair
		// a shared home, an untrusted writer or a path opened for reading.
		if create && discovery && st.Mode&0700 == 0700 && unix.Fchmod(next, 0700) == nil &&
			unix.Fstat(next, &st) == nil && st.Uid == uint32(os.Geteuid()) && st.Mode&0777 == 0700 {
			return next, nil
		}
		unix.Close(next)
		return -1, os.ErrPermission
	}
	// Keep the common parents open for their other children.
	for _, step := range []struct{ name, extra string }{{"runtime", ""}, {"next", "tmp"}, {"home", ".android"}} {
		next, err := child(step.name, false)
		unix.Close(fd)
		if err != nil {
			return -1, err
		}
		fd = next
		if create && step.extra != "" {
			side, err := child(step.extra, false)
			if err != nil {
				unix.Close(fd)
				return -1, err
			}
			unix.Close(side)
		}
	}
	if !discovery {
		return fd, nil
	}
	for name := range strings.SplitSeq(nextDiscoveryRel, "/") {
		next, err := child(name, true)
		unix.Close(fd)
		if err != nil {
			return -1, err
		}
		fd = next
	}
	return fd, nil
}

func (r *Root) PrepareNextHome() error {
	fd, err := r.nextDirectory(true, true)
	if err != nil {
		return errs.New(errs.NotReady, "Android 私有目录不能是链接或与其他用户共享")
	}
	unix.Close(fd)
	return nil
}

// OpenNextDiscovery returns a pinned directory for credential reads only.
func (r *Root) OpenNextDiscovery() (int, error) {
	return r.nextDirectory(false, true)
}

// OpenNextHome returns the isolated home for private console credential reads.
func (r *Root) OpenNextHome() (int, error) { return r.nextDirectory(false, false) }
