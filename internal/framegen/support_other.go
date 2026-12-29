//go:build !windows

package framegen

func Supported(string) bool { return false }

func HasTransport(string) bool { return false }
