//go:build !linux || !amd64

package main

// Other platforms use ui.Run's normal window launcher.
const browserFile = false

func prepareBrowserDir() error                           { return nil }
func writeBrowserFile(string, string, string, int) error { return nil }
func showBrowserFile(string, bool)                       {}
