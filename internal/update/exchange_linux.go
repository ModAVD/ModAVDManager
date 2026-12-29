package update

import (
	"errors"
	"fmt"
	"io/fs"
	"os"

	"golang.org/x/sys/unix"
)

// The calls of linux_swap.go that only Linux has. Variables, because the tests have their own on other computers.
var (
	// exchangePaths swaps two existing files or folders in one step.
	exchangePaths = func(a, b string) error {
		return unix.Renameat2(unix.AT_FDCWD, a, unix.AT_FDCWD, b, unix.RENAME_EXCHANGE)
	}
	// movePath renames from to a name that must be free.
	movePath = func(from, to string) error {
		return unix.Renameat2(unix.AT_FDCWD, from, unix.AT_FDCWD, to, unix.RENAME_NOREPLACE)
	}
	// pathID is the inode of a file or folder, which it keeps when it is renamed; 0 when there is none.
	pathID = func(p string) (uint64, error) {
		var st unix.Stat_t
		if err := unix.Lstat(p, &st); err != nil {
			if errors.Is(err, unix.ENOENT) {
				return 0, nil
			}
			return 0, &os.PathError{Op: "lstat", Path: p, Err: err}
		}
		if kind := st.Mode & unix.S_IFMT; kind != unix.S_IFREG && kind != unix.S_IFDIR {
			return 0, fmt.Errorf("%s is a link or a special file", p)
		}
		return st.Ino, nil
	}
	syncFileSystem = func(p string) error {
		f, err := os.Open(p)
		if err != nil {
			return err
		}
		defer f.Close()
		return unix.Syncfs(int(f.Fd()))
	}
)

func executable(info fs.FileInfo) bool { return info.Mode()&0o100 != 0 }
