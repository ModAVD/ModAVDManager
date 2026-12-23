//go:build darwin && cgo

package root

import (
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/unix"

	"modavd/internal/errs"
	"modavd/internal/macos"
)

// Resolve only the chosen root. Pin each child with openat before creating
// the next one. A pre-existing runtime may be readable, never writable, by
// other users. All Next descendants are private, including QEMU's folders.
func (r *Root) nextDirectory(path string, create bool) (int, error) {
	rel, err := filepath.Rel(r.Dir, path)
	if err != nil || !filepath.IsLocal(rel) {
		return -1, os.ErrInvalid
	}
	root, err := filepath.EvalSymlinks(r.Dir)
	if err != nil {
		return -1, err
	}
	fd, err := unix.Open(root, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return -1, err
	}
	for part := range strings.SplitSeq(rel, "/") {
		if create {
			if err := unix.Mkdirat(fd, part, 0700); err != nil && err != unix.EEXIST {
				unix.Close(fd)
				return -1, err
			}
		}
		next, _, err := macos.OpenPrivateDirAt(fd, part, part == "runtime")
		unix.Close(fd)
		if err != nil {
			return -1, err
		}
		fd = next
	}
	return fd, nil
}

func (r *Root) PrepareNextHome() error {
	for _, path := range []string{r.NextTemp(), filepath.Join(r.NextHome(), ".android"), r.NextDiscovery()} {
		fd, err := r.nextDirectory(path, true)
		if err != nil {
			return errs.New(errs.NotReady, "Android 私有目录不能是链接或与其他用户共享")
		}
		unix.Close(fd)
	}
	return nil
}

// OpenNextDiscovery returns a pinned directory for credential reads only.
func (r *Root) OpenNextDiscovery() (int, error) {
	return r.nextDirectory(r.NextDiscovery(), false)
}
