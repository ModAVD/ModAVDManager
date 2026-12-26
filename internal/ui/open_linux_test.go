//go:build linux && amd64

package ui

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"modavd/internal/emu"
	"modavd/internal/root"
	"modavd/internal/testutil"
)

func openLinuxTestServer(t *testing.T) (*server, string) {
	t.Helper()
	base := testutil.TempDir(t)
	dir := filepath.Join(base, "ModAVD #1 & $test")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	r, err := root.New(dir)
	if err != nil {
		t.Fatal(err)
	}
	log := filepath.Join(base, "opened")
	opener := `#!/bin/sh
[ "$#" = 1 ] || exit 5
printf '%s\n' "$1" >> "$OPENED"
`
	if err := os.WriteFile(filepath.Join(base, "xdg-open"), []byte(opener), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", base)
	t.Setenv("OPENED", log)
	t.Setenv("DISPLAY", "")
	t.Setenv("WAYLAND_DISPLAY", "wayland-0")
	return &server{root: r, mgr: managerBackend{emu.New(r, nil)}, openPath: shellOpen}, log
}

func openLinuxRequest(t *testing.T, s *server, body string, status int) {
	t.Helper()
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/open", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	s.handleOpen(w, req)
	if w.Code != status {
		t.Fatalf("POST %s: got %d %s, want %d", body, w.Code, w.Body.String(), status)
	}
}

func TestOpenLinuxDesktop(t *testing.T) {
	s, log := openLinuxTestServer(t)
	inst := filepath.Join(s.root.AvdHome(), root.AvdName(3)+".avd")
	zip := filepath.Join(s.root.Dir, "reports", "report.zip")
	for _, dir := range []string{inst, filepath.Dir(zip)} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(zip, nil, 0600); err != nil {
		t.Fatal(err)
	}
	s.jobs.list = []*job{{view: jobView{ID: "j1", Kind: kindCollect, State: stateDone, Result: &DiagCollectResult{ZipPath: zip}}}}
	openLinuxRequest(t, s, `{"what":"root"}`, 200)
	openLinuxRequest(t, s, `{"what":"logs"}`, 200)
	openLinuxRequest(t, s, `{"what":"instance","index":3}`, 200)
	openLinuxRequest(t, s, `{"what":"collect-info","job":"j1"}`, 200)
	openLinuxRequest(t, s, `{"what":"homepage"}`, 200)
	openLinuxRequest(t, s, `{"what":"homepage","url":"https://example.invalid"}`, 400)
	openLinuxRequest(t, s, `{"what":"root","path":"/tmp"}`, 400)
	openLinuxRequest(t, s, `{"what":"instance","index":5}`, 400)
	openLinuxRequest(t, s, `{"what":"instance","index":4}`, 404)
	openLinuxRequest(t, s, `{"what":"collect-info","job":"j2"}`, 404)
	for _, target := range []string{zip, "--help", "https://example.invalid"} {
		if shellOpen(target) == nil {
			t.Errorf("accepted unexpected target %q", target)
		}
	}
	want := strings.Join([]string{s.root.Dir, s.root.LogsDir(), inst, filepath.Dir(zip), "https://github.com/ModAVD/ModAVD"}, "\n") + "\n"
	if got, err := os.ReadFile(log); err != nil || string(got) != want {
		t.Fatalf("xdg-open: got %q, %v, want %q", got, err, want)
	}
}

func TestOpenLinuxCapabilities(t *testing.T) {
	s, _ := openLinuxTestServer(t)
	for _, tc := range []struct {
		name, x11, wayland string
		supported          bool
	}{
		{"X11", ":1", "", true},
		{"Wayland", "", "wayland-1", true},
		{"headless", "", "", false},
		{"missing helper", ":1", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("DISPLAY", tc.x11)
			t.Setenv("WAYLAND_DISPLAY", tc.wayland)
			if tc.name == "missing helper" {
				t.Setenv("PATH", testutil.TempDir(t))
			}
			w := httptest.NewRecorder()
			s.handleInfo(w, httptest.NewRequest(http.MethodGet, "/api/info", nil))
			var response struct{ Root emu.RootInfo }
			if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &response) != nil || response.Root.HomepageSupported != tc.supported {
				t.Fatalf("unexpected info: %d %s", w.Code, w.Body.String())
			}
			if tc.supported {
				openLinuxRequest(t, s, `{"what":"homepage"}`, 200)
				return
			}
			openLinuxRequest(t, s, `{"what":"homepage"}`, 422)
			openLinuxRequest(t, s, `{"what":"logs"}`, 422)
			if _, err := os.Stat(s.root.LogsDir()); !os.IsNotExist(err) {
				t.Errorf("created logs without a desktop opener: %v", err)
			}
		})
	}
}

func TestOpenLinuxReportsFailure(t *testing.T) {
	s, _ := openLinuxTestServer(t)
	if err := os.WriteFile(filepath.Join(os.Getenv("PATH"), "xdg-open"), []byte("#!/bin/sh\nexit 4\n"), 0700); err != nil {
		t.Fatal(err)
	}
	openLinuxRequest(t, s, `{"what":"root"}`, 500)
}
