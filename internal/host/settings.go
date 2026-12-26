package host

import (
	"os"
	"path/filepath"
	"runtime"
)

// UserSettingsDir is shared by update and component source settings. Windows
// retains its LOCALAPPDATA convention; macOS uses Application Support in the
// current user's home directory, independently of any ModAVD installation.
func UserSettingsDir() string {
	var base string
	if runtime.GOOS == "windows" {
		base = os.Getenv("LOCALAPPDATA")
		if base == "" {
			base = filepath.Join(os.Getenv("USERPROFILE"), "AppData", "Local")
		}
	} else {
		base, _ = os.UserConfigDir()
		if base == "" {
			return ""
		}
	}
	return filepath.Join(base, "ModAVD")
}

// ManagerPortDir contains only empty files named after the manager's TCP
// ports. A running engine checks the lock, never the GUI's login state.
func ManagerPortDir(rootDir string) string {
	base := UserSettingsDir()
	if !filepath.IsAbs(base) {
		base = filepath.Join(rootDir, "runtime")
	}
	return filepath.Join(base, "manager-ports")
}
