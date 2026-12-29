//go:build !windows || !amd64

package root

import "io/fs"

const hasStorageIdentity = false

func storageVolumeOffline(error) bool { return false }

func fixedVolume(string) bool                { return false }
func checkStorageVolume(string) error        { return fs.ErrInvalid }
func storageLink(fs.FileInfo) bool           { return false }
func storageIdentity(string) (string, error) { return "", fs.ErrInvalid }

func publishStorageRecord(string, string) error { return fs.ErrInvalid }
