//go:build !windows

package main

const commandUsage = ""

// runCommand: only ModAVD.exe runs the command line's commands; elsewhere modavd does.
func runCommand([]string) (code int, ok bool) { return 0, false }
