//go:build !windows || !amd64

package root

import "io/fs"

const hasStorageIdentity = false

func fixedVolume(string) bool                { return false }
func storageLink(fs.FileInfo) bool           { return false }
func storageIdentity(string) (string, error) { return "", fs.ErrInvalid }
