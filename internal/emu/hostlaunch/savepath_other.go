//go:build !windows

package hostlaunch

import (
	"os"
	"path/filepath"
)

// PicturesDir is ~/Pictures (macOS keeps the user's pictures there; Linux desktops too unless XDG says
// otherwise, which this does not read). An existing folder only, never created here.
func PicturesDir() (string, string) { return homeDir("Pictures") }

// DownloadsDir is ~/Downloads, found the same way: where a browser saves the files the page exports.
func DownloadsDir() (string, string) { return homeDir("Downloads") }

func homeDir(name string) (string, string) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err.Error()
	}
	dir := filepath.Join(home, name)
	if st, err := os.Stat(dir); err != nil || !st.IsDir() {
		return "", dir + " 不存在"
	}
	return dir, ""
}
