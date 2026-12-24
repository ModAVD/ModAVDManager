package ui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"modavd/internal/testutil"
)

// No test here touches the real per-user directories (component download source, update settings, running emulators).
func TestMain(m *testing.M) {
	// The folder picker test copies this binary to a temporary vendor layout.
	if filepath.Base(os.Args[0]) == "MuMuManager.exe" {
		if strings.Join(os.Args[1:], " ") != "info -v all" {
			os.Exit(2)
		}
		os.Stdout.WriteString(`{"0":{"index":0,"name":"Manual","adb_port":16384,"is_android_started":true,"is_process_started":true}}`)
		os.Exit(0)
	}
	os.Exit(testutil.RunWithTempUserDirs(m))
}
