//go:build !windows

package ui

const desktopShortcuts = false

func writeShortcut(string, shortcut) error { return errNoShortcuts() }

func readShortcut(string) (shortcut, error) { return shortcut{}, errNoShortcuts() }
