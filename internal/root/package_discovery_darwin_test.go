//go:build darwin && arm64

package root

import (
	"os"
	"path/filepath"
	"testing"
)

func TestPackageVersionFromAppAndExplicitRoot(t *testing.T) {
	fixture := func(version string) string {
		t.Helper()
		d := t.TempDir()
		path := filepath.Join(d, "sdk", "emulator")
		if err := os.MkdirAll(path, 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(path, "source.properties"), []byte("Pkg.BuildId=0.55.0\n"), 0644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(d, ManifestFile), []byte(`{"version":"`+version+`","build":"0.55.0"}`), 0644); err != nil {
			t.Fatal(err)
		}
		return d
	}
	appRoot, other := fixture("0.56.1"), fixture("0.56.2")
	app := filepath.Join(appRoot, "ModAVD.app", "Contents", "MacOS", "ModAVD")
	for _, tc := range []struct{ flag, want string }{{"", "0.56.1"}, {other, "0.56.2"}} {
		r, err := resolve(tc.flag, "", app)
		if err != nil {
			t.Fatal(err)
		}
		if got := r.VersionText(); got != tc.want {
			t.Fatalf("root %q: %q, want %q", r.Dir, got, tc.want)
		}
	}
}
