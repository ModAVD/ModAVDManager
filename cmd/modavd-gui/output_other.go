//go:build !windows

package main

import (
	"fmt"
	"os"
)

// Linux has no native message boxes. Keep terminal diagnostics visible.
func writeText(msg string, isErr bool) bool {
	if !browserFile {
		return false
	}
	dst := os.Stdout
	if isErr {
		dst = os.Stderr
	}
	fmt.Fprintln(dst, msg)
	return true
}
