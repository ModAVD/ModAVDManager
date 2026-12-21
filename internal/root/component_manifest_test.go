package root

import (
	"os"
	"path/filepath"
	"testing"

	"modavd/internal/testutil"
)

func TestLauncherFromPackageManifest(t *testing.T) {
	r := &Root{Dir: t.TempDir()}
	if _, err := r.PackagedLauncher(); err == nil {
		t.Fatal("standalone root without a component manifest admitted a launcher")
	}
	path := testutil.WriteLauncherFixture(t, r.Dir, []byte("game apk"))
	launcher, err := r.PackagedLauncher()
	if err != nil || launcher.Path != path || launcher.VersionCode != testutil.LauncherFixtureCode ||
		launcher.Version != testutil.LauncherFixtureVersion || launcher.Verify() != nil {
		t.Fatalf("manifest-backed launcher: %+v %v", launcher, err)
	}
	if err := os.WriteFile(path, []byte("fake apk"), 0o644); err != nil {
		t.Fatal(err)
	}
	if launcher.Verify() == nil || r.launcherStatus().Installed {
		t.Fatal("same-size corrupt APK was accepted")
	}
	cases := map[string]string{
		"missing size": `"sha256":"` + launcher.SHA256 + `"`,
		"unsafe path":  `"size":8,"sha256":"` + launcher.SHA256 + `"`,
	}
	for name, fields := range cases {
		t.Run(name, func(t *testing.T) {
			rel := "components/" + filepath.Base(path)
			if name == "unsafe path" {
				rel = "../" + rel
			}
			raw := `{"components":{"launcher":{"version":"1.3.0","version_code":4,"files":{"` + rel + `":{` + fields + `}}}}}`
			if err := os.WriteFile(r.ManifestPath(), []byte(raw), 0o644); err != nil {
				t.Fatal(err)
			}
			if _, err := r.PackagedLauncher(); err == nil {
				t.Fatal("invalid declaration was accepted")
			}
		})
	}
}
