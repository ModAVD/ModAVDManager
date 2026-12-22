package ui

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"modavd/internal/adb"
	"modavd/internal/buildinfo"
	"modavd/internal/emu"
	"modavd/internal/root"
)

// Exercise both HTTP handlers with the real manager and an empty disposable root.
// List has no instances to scan; there is no emulator, server or network to start.
func TestInfoAndListDistinguishPackageFromManager(t *testing.T) {
	if !root.CurrentPlatform().Supported() || !adb.OwnershipSupported {
		t.Skip("requires a supported lifecycle")
	}
	r := &root.Root{Dir: t.TempDir()}
	write := func(name, content string) {
		t.Helper()
		p := filepath.Join(r.Dir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0644); err != nil {
			t.Fatal(err)
		}
	}
	write("sdk/emulator/source.properties", "Pkg.Revision=37.2.10\nPkg.BuildId=0.55.0\n")
	write(root.ManifestFile, `{"schema":1,"version":"0.56.1","build":"0.55.0","components":{"manager":{"version":"0.99.0"}}}`)
	write("modavd-manager.json", `{"version":"9.9.9"}`)
	saved := buildinfo.Version
	t.Cleanup(func() { buildinfo.Version = saved })
	buildinfo.Version = "1.0.0"
	s := &server{mgr: managerBackend{emu.New(r, nil)}, hub: newHub()}
	get := func(route string, handler http.HandlerFunc, dst any) {
		t.Helper()
		w := httptest.NewRecorder()
		handler(w, httptest.NewRequest("GET", route, nil))
		if w.Code != http.StatusOK {
			t.Fatalf("%s: %d %s", route, w.Code, w.Body.String())
		}
		if err := json.Unmarshal(w.Body.Bytes(), dst); err != nil {
			t.Fatal(err)
		}
	}
	check := func(want, wantBuild string) {
		t.Helper()
		var list emu.ListResult
		if root.CurrentPlatform().AppleSilicon() {
			w := httptest.NewRecorder()
			s.handleList(w, httptest.NewRequest("GET", "/api/instances", nil))
			if w.Code != http.StatusUnprocessableEntity {
				t.Fatalf("instance management enabled without Mac lifecycle: %d", w.Code)
			}
		} else {
			get("/api/instances", s.handleList, &list)
			if list.Version != want || list.BuildID != wantBuild {
				t.Fatalf("list=%+v", list)
			}
		}
		var info struct {
			Version  string
			Protocol int
			Root     emu.RootInfo
		}
		get("/api/info", s.handleInfo, &info)
		if info.Version != "1.0.0" || info.Protocol != buildinfo.Protocol ||
			info.Root.Version != want || info.Root.BuildID != wantBuild {
			t.Fatalf("list=%+v info=%+v", list, info)
		}
	}
	check("0.56.1", "0.55.0")
	if root.CurrentPlatform().Linux() {
		write(root.ManifestFile, `{"version":"0.56.1","build":"0.55.0","platform":"win-x64"}`)
		check("", "0.55.0")
		write(root.ManifestFile, `{"version":"0.56.1","build":"0.55.0","platform":"linux-x64"}`)
		check("0.56.1", "0.55.0")
	}
	if err := os.Remove(r.ManifestPath()); err != nil {
		t.Fatal(err)
	}
	if root.CurrentPlatform().Linux() {
		check("", "0.55.0") // manually installed SDK, not a Linux distribution
	}
	if err := os.Remove(filepath.Join(r.SDK(), "emulator", "source.properties")); err != nil {
		t.Fatal(err)
	}
	check("", "") // neither standalone metadata nor M can fill in a missing B
}
