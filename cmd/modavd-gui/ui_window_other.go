//go:build !windows && !(linux && amd64 && gtk3 && cgo)

package main

func runUIWindow([]string) int { return 2 }
