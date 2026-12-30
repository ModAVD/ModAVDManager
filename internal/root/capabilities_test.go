package root

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"modavd/internal/testutil"
)

func TestHostCapabilities(t *testing.T) {
	dir := testutil.TempDir(t)
	for _, name := range []string{"xdg-open", "xdg-open.bat"} { // the second is what Windows finds
		if err := os.WriteFile(filepath.Join(dir, name), nil, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	all := HostCapabilities{Reports: true, ComponentsFetch: true, Update: true, UpdateCredentials: true, OpenFolders: true, WindowsFeatures: true, FrameGeneration: true}
	for _, tc := range []struct {
		name                   string
		platform               Platform
		native                 bool
		display, wayland, path string
		want                   HostCapabilities
	}{
		{"windows", WindowsPlatform(), false, "", "", "", all},
		{"linux desktop", LinuxPlatform(), false, ":1", "", dir, HostCapabilities{Reports: true, Update: true, OpenFolders: true}},
		{"linux wayland", LinuxPlatform(), false, "", "wayland-0", dir, HostCapabilities{Reports: true, Update: true, OpenFolders: true}},
		{"linux without xdg-open", LinuxPlatform(), false, ":1", "", "", HostCapabilities{Reports: true, Update: true}},
		{"linux without display", LinuxPlatform(), false, "", "", dir, HostCapabilities{Reports: true, Update: true}},
		{"linux is not a native Mac", LinuxPlatform(), true, ":1", "", dir, HostCapabilities{Reports: true, Update: true, OpenFolders: true}},
		{"macos", DarwinPlatform(), true, "", "", "", HostCapabilities{Reports: true, ComponentsFetch: true, Update: true, UpdateCredentials: true, OpenFolders: true}},
		{"macos without cgo", DarwinPlatform(), false, "", "", "", HostCapabilities{OpenFolders: true}},
		{"unknown host", Platform{}, true, ":1", "wayland-0", dir, HostCapabilities{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("DISPLAY", tc.display)
			t.Setenv("WAYLAND_DISPLAY", tc.wayland)
			t.Setenv("PATH", tc.path)
			if got := tc.platform.capabilities(tc.native); got != tc.want {
				t.Fatalf("got %+v, want %+v", got, tc.want)
			}
		})
	}
	// Windows has every one of them: a new field forgotten in the table shows here. A missing field means an older
	// manager, so none may be left out of the JSON when false.
	v := reflect.ValueOf(all)
	for i := range v.NumField() {
		f := v.Type().Field(i)
		if !v.Field(i).Bool() || strings.Contains(f.Tag.Get("json"), ",") {
			t.Errorf("%s is not covered by the table or can be left out of the JSON", f.Name)
		}
	}
}
