//go:build !windows

package ui

const desktopShortcuts = false

func newShortcutTemp(string) (string, error) { return "", errNoShortcuts() }

func publishShortcut(string, string, bool) error { return errNoShortcuts() }

func writeShortcut(string, shortcut) error { return errNoShortcuts() }

func readShortcut(string) (shortcut, error) { return shortcut{}, errNoShortcuts() }
