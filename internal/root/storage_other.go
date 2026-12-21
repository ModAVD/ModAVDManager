//go:build !windows

package root

import "io/fs"

func fixedVolume(string) bool                { return false }
func storageLink(fs.FileInfo) bool           { return false }
func storageIdentity(string) (string, error) { return "", fs.ErrInvalid }
