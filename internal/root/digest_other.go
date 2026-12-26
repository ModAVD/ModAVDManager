//go:build !darwin

package root

import "os"

// Offline inspection of a Mac SDK on another host.
func matchesProgramFile(path, want string) bool {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() {
		return false
	}
	got, err := fileSHA256(path)
	return err == nil && got == want
}
