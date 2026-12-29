//go:build linux && amd64

package linux

import (
	"fmt"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
)

// UnlinkRetained removes a log chosen earlier: a regular file, or a directory
// that holds only regular files. What has been replaced, written to or opened
// since stays, and no link is followed. os.ErrNotExist means path is gone.
func UnlinkRetained(path string, expected os.FileInfo, directory bool) error {
	if err := unchangedRetained(path, expected, directory); err != nil {
		return err
	}
	var children []string
	infos := make(map[string]os.FileInfo)
	if directory {
		entries, err := os.ReadDir(path)
		if err != nil {
			return err
		}
		for _, entry := range entries {
			child := filepath.Join(path, entry.Name())
			info, err := os.Lstat(child)
			if err != nil || !info.Mode().IsRegular() {
				return fmt.Errorf("not a folder of regular files: %s", path)
			}
			children = append(children, child)
			infos[child] = info
		}
	}
	// Check everything before the first removal.
	open := ReadOpenFiles()
	for _, p := range append([]string{path}, children...) {
		if busy, _ := open.InUse(p); busy {
			return fmt.Errorf("still open: %s", p)
		}
	}
	for _, child := range children {
		if err := unchangedRetained(child, infos[child], false); err != nil {
			return fmt.Errorf("%s changed: %v", path, err)
		}
		if err := unix.Unlink(child); err != nil {
			return fmt.Errorf("%s changed: %v", path, err)
		}
	}
	if directory {
		return unix.Rmdir(path) // refuses a link and a folder with a new file in it
	}
	if err := unchangedRetained(path, expected, false); err != nil {
		return err
	}
	return unix.Unlink(path)
}

func unchangedRetained(path string, expected os.FileInfo, directory bool) error {
	actual, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !os.SameFile(expected, actual) || actual.IsDir() != directory || !actual.ModTime().Equal(expected.ModTime()) ||
		!directory && (!actual.Mode().IsRegular() || actual.Size() != expected.Size()) {
		return fmt.Errorf("replaced or written to: %s", path)
	}
	return nil
}
