//go:build !windows

package root

func RetainedFileIdentity(string) string { return "" }
