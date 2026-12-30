package adb

import (
	"path/filepath"

	"golang.org/x/sys/windows"

	"modavd/internal/guestctl"
	"modavd/internal/root"
)

// keyHome is where adb.exe looks for its key: the profile folder of the user's account. It asks Windows for it and
// reads neither USERPROFILE nor ANDROID_USER_HOME or one of its relatives (the strings and imports of 37.0.1).
var keyHome = func() (string, error) { return windows.KnownFolderPath(windows.FOLDERID_Profile, 0) }

// SigningKey is the public key of the key pair the current user's adb signs with, without the "user@host" after it.
// "" when there is none yet: adb makes the pair when its server first starts. The private half is never read.
func SigningKey() string {
	dir, err := keyHome()
	if err != nil {
		return ""
	}
	b, err := root.ReadFileShared(filepath.Join(dir, ".android", "adbkey.pub"))
	if err != nil {
		return ""
	}
	return guestctl.ADBKey(string(b))
}
