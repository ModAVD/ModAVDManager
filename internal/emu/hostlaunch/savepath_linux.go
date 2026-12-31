package hostlaunch

import (
	"os"
	"path/filepath"
	"strings"
)

// PicturesDir is the desktop's pictures folder, whose name follows the language (user-dirs.dirs), or ~/Pictures without
// one. An existing folder only, never created here.
func PicturesDir() (string, string) { return userDir("XDG_PICTURES_DIR", "Pictures") }

// DownloadsDir is the downloads folder, found the same way: where a browser saves the files the page exports.
func DownloadsDir() (string, string) { return userDir("XDG_DOWNLOAD_DIR", "Downloads") }

// DesktopDir is the desktop's own folder, found the same way.
func DesktopDir() (string, string) { return userDir("XDG_DESKTOP_DIR", "Desktop") }

func userDir(key, name string) (string, string) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err.Error()
	}
	dirs := []string{filepath.Join(home, name)}
	if config, err := os.UserConfigDir(); err == nil {
		b, _ := os.ReadFile(filepath.Join(config, "user-dirs.dirs"))
		if dir := parseUserDir(string(b), key, home); dir != "" {
			dirs = []string{dir, dirs[0]}
		}
	}
	for _, dir := range dirs {
		if st, err := os.Stat(dir); err == nil && st.IsDir() {
			return dir, ""
		}
	}
	return "", dirs[0] + " 不存在"
}

// parseUserDir reads one folder of user-dirs.dirs, a shell fragment that xdg-user-dirs writes and people may edit:
// XDG_PICTURES_DIR="$HOME/Bilder", or an absolute path. "" when it is not set, is something else, or is the home folder
// itself, which is how a folder is turned off there.
func parseUserDir(text, key, home string) string {
	dir := ""
	for line := range strings.Lines(text) {
		name, value, ok := strings.Cut(strings.TrimSpace(line), "=")
		if !ok || name != key {
			continue
		}
		dir = ""
		path, ok := unquoteShell(value)
		if !ok {
			continue
		}
		switch inside, inHome := strings.CutPrefix(path, "$HOME/"); {
		case inHome:
			path = filepath.Join(home, inside)
		case !filepath.IsAbs(path):
			continue
		}
		if path = filepath.Clean(path); path != filepath.Clean(home) {
			dir = path
		}
	}
	return dir
}

// unquoteShell reads a value in double quotes, where a backslash keeps the next character.
func unquoteShell(s string) (string, bool) {
	s, ok := strings.CutPrefix(s, `"`)
	if !ok {
		return "", false
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '"' {
			return b.String(), true
		}
		if s[i] == '\\' && i+1 < len(s) {
			i++
		}
		b.WriteByte(s[i])
	}
	return "", false
}
