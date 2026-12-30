//go:build !windows

package adb

// SigningKey is only for the Windows package.
func SigningKey() string { return "" }
