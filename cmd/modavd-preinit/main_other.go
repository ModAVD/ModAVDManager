//go:build !linux

package main

import "os"

// Only the guest runs this program.
func main() { os.Exit(1) }
