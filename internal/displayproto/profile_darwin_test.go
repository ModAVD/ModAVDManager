//go:build darwin && cgo

package displayproto_test

import (
	"encoding/json"
	"maps"
	"os"
	"testing"

	"modavd/internal/displayproto"
	"modavd/internal/macos"
	"modavd/internal/root"
)

// Core reads the fixture as data. Check it here against the compiled
// signing roles, engine profile and the v1 journal and endpoint rules.
func TestWindowV1Profile(t *testing.T) {
	data, err := os.ReadFile("testdata/window-v1.json")
	if err != nil {
		t.Fatal(err)
	}
	var profile map[string]any
	if err := json.Unmarshal(data, &profile); err != nil {
		t.Fatal(err)
	}
	want := map[string]any{
		"custom_engine_build":    root.DarwinNextBuild,
		"window_protocol":        float64(displayproto.Version),
		"engine_version":         root.StockPreviewVersion,
		"engine_build":           root.StockPreviewBuild,
		"cli_identifier":         macos.CLIIdentifier,
		"manager_cli_identifier": macos.ManagerCLIIdentifier,
		"manager_identifier":     macos.ManagerIdentifier,
		"display_identifier":     macos.DisplayIdentifier,
		"input_lock_prefix":      displayproto.InputLockPrefix,
	}
	if !maps.Equal(profile, want) || root.StockPreviewPackage != "emulators;"+root.StockPreviewBuild {
		t.Fatalf("window v1 profile does not match this build: got %v, want %v", profile, want)
	}
}
