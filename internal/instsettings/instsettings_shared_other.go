//go:build !windows

package instsettings

import (
	"io/fs"
	"os"
	"syscall"
)

// sharedFile reports whether path is a link to the settings file (a symbolic link) or the file has another name (a
// hard link): replacing path would leave the other name on the old content. A path that cannot be told apart from
// one is left alone too.
func sharedFile(path string, info fs.FileInfo) bool {
	st, err := os.Lstat(path)
	if err != nil || st.Mode()&fs.ModeSymlink != 0 {
		return true
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	return !ok || stat.Nlink > 1
}
