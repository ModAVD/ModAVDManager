//go:build linux && amd64

package update

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"modavd/internal/errs"
	"modavd/internal/root"
)

const desktopPayload = "downloaded bytes"

func desktopAsset(tag string) map[string]any {
	name := "ModAVD-" + strings.TrimPrefix(tag, "v") + "-linux-x64.tar.gz"
	return map[string]any{
		"name": name, "browser_download_url": linuxReleases + "download/" + tag + "/" + name,
		"size": len(desktopPayload), "digest": "sha256:" + hashBytes([]byte(desktopPayload)),
	}
}

func desktopRelease(tag string) map[string]any {
	return map[string]any{"tag_name": tag, "assets": []any{desktopAsset(tag)}}
}

// Redirect only the transport to httptest. Keep the real URLs and redirect
// policy under test, and fail any attempt to use a token or another source.
func desktopUpdater(t *testing.T, local string, releases any, asset http.HandlerFunc) *Updater {
	t.Helper()
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	r := &root.Root{Dir: t.TempDir()}
	if local != "" {
		data := fmt.Sprintf(`{"version":%q,"platform":"linux-x64"}`, local)
		if err := os.WriteFile(r.ManifestPath(), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	u := New(r, nil, Options{Source: SourceMirrorChyan})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.Host == "api.github.com" && req.URL.RequestURI() == "/repos/ModAVD/ModAVD/releases?per_page=30" {
			if releases == nil {
				w.WriteHeader(http.StatusTooManyRequests)
				return
			}
			json.NewEncoder(w).Encode(releases)
			return
		}
		if asset == nil {
			t.Errorf("unexpected download: %s%s", req.Host, req.URL)
			w.WriteHeader(404)
			return
		}
		asset(w, req)
	}))
	t.Cleanup(srv.Close)
	base, _ := url.Parse(srv.URL)
	u.httpClient.Transport = sourceTransport(func(req *http.Request) (*http.Response, error) {
		wantEncoding := "identity"
		if req.URL.Host == "api.github.com" {
			wantEncoding = "" // net/http negotiates gzip only for release metadata.
		}
		if req.Method != "GET" || req.URL.Scheme != "https" || req.Header.Get("Authorization") != "" ||
			req.Header.Get("Accept-Encoding") != wantEncoding || req.Header.Get("User-Agent") == "" {
			t.Errorf("unexpected request: %v", req)
		}
		clone := req.Clone(req.Context())
		clone.Host = req.URL.Host
		clone.URL.Scheme, clone.URL.Host = base.Scheme, base.Host
		return http.DefaultTransport.RoundTrip(clone)
	})
	return u
}

func desktopFile(t *testing.T) *os.File {
	t.Helper()
	f, err := os.CreateTemp(t.TempDir(), "download")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.Close() })
	if err := os.Remove(f.Name()); err != nil {
		t.Fatal(err)
	}
	return f
}

func TestLinuxDesktopCheckAndDownload(t *testing.T) {
	draft, preview := desktopRelease("v4.0.0"), desktopRelease("v3.0.0")
	draft["draft"], preview["prerelease"] = true, true
	releases := []any{
		draft, preview, desktopRelease("v2.2.0-rc1"), desktopRelease("v2.01.0"), desktopRelease("2.0.0"),
		map[string]any{"tag_name": "v2.0.0", "assets": []any{
			map[string]any{"name": "ModAVD-2.0.0.zip"}, map[string]any{"name": "ModAVD-2.0.0-linux-x64-sources.tar.gz"},
		}},
		desktopRelease("v1.9.0"), desktopRelease("v1.10.0"), desktopRelease("v1.8.0"),
	}
	u := desktopUpdater(t, "1.9.1", releases, func(w http.ResponseWriter, req *http.Request) {
		switch req.Host + req.URL.RequestURI() {
		case "github.com/ModAVD/ModAVD/releases/download/v1.10.0/ModAVD-1.10.0-linux-x64.tar.gz":
			http.Redirect(w, req, "https://release-assets.githubusercontent.com/asset", http.StatusFound)
		case "release-assets.githubusercontent.com/asset":
			io.WriteString(w, desktopPayload)
		default:
			t.Errorf("wrong asset: %s%s", req.Host, req.URL)
		}
	})
	var progress []Progress
	u.Opt.Progress = func(p Progress) { progress = append(progress, p) }
	st, err := u.CheckLinuxDesktop(t.Context())
	if err != nil || !st.Checked || !st.UpdateAvailable || st.Updatable || st.Source != SourceGitHub ||
		st.CurrentVersion != "v1.9.1" || st.LatestVersion != "v1.10.0" || st.ReleaseURL != linuxReleases+"tag/v1.10.0" {
		t.Fatalf("check: %+v, %v", st, err)
	}
	st.Updatable = true // GUI verified the local helper.
	f := desktopFile(t)
	sum, err := u.DownloadLinuxDesktop(t.Context(), st, f)
	if err != nil || sum != hashBytes([]byte(desktopPayload)) {
		t.Fatalf("download: %s, %v", sum, err)
	}
	buf := make([]byte, len(desktopPayload))
	if _, err := f.ReadAt(buf, 0); err != nil || string(buf) != desktopPayload {
		t.Fatalf("downloaded %q, %v", buf, err)
	}
	if len(progress) != 3 || progress[0].Stage != "checking" || progress[1].Percent != 0 ||
		progress[2].Percent != 100 || progress[2].Done != int64(len(buf)) {
		t.Fatalf("progress: %+v", progress)
	}
}

func TestLinuxDesktopNoRelease(t *testing.T) {
	u := desktopUpdater(t, "", []any{map[string]any{"tag_name": "v1.2.3"}}, nil)
	st, err := u.CheckLinuxDesktop(t.Context())
	if err != nil || !st.Checked || st.CheckError != "" || st.NotUpdatableReason != "" ||
		st.UpdateAvailable || st.Message != "暂无 Linux x64 整包发布" {
		t.Fatalf("status: %+v, %v", st, err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if st, err := u.CheckLinuxDesktop(ctx); errs.CodeOf(err) != errs.Canceled || st.Checked {
		t.Fatalf("canceled: %+v, %v", st, err)
	}
}

func TestLinuxDesktopRejectsInvalidRelease(t *testing.T) {
	for _, tc := range []struct {
		field string
		value any
	}{
		{"digest", nil}, {"digest", "sha256:123"}, {"size", 0}, {"size", 2 << 30},
		{"browser_download_url", "https://github.com/other/other/releases/download/v1.2.3/ModAVD-1.2.3-linux-x64.tar.gz"},
	} {
		a := desktopAsset("v1.2.3")
		a[tc.field] = tc.value
		u := desktopUpdater(t, "1.0.0", []any{map[string]any{"tag_name": "v1.2.3", "assets": []any{a}}, desktopRelease("v1.2.2")}, nil)
		st, err := u.CheckLinuxDesktop(t.Context())
		if errs.CodeOf(err) != errs.UpdateUnavailable || st.Checked || st.CheckError == "" {
			t.Fatalf("accepted %v: %+v, %v", a, st, err)
		}
	}
	u := desktopUpdater(t, "", nil, nil)
	if st, err := u.CheckLinuxDesktop(t.Context()); err == nil || !strings.Contains(st.CheckError, "429") {
		t.Fatalf("rate limit: %+v, %v", st, err)
	}
}

func TestLinuxDesktopRequiresTrustedCheckAndKnownOlderBundle(t *testing.T) {
	for _, local := range []string{"", "1.2.3", "1.3.0", "1.2.2"} {
		u := desktopUpdater(t, local, []any{desktopRelease("v1.2.3")}, nil)
		st, err := u.CheckLinuxDesktop(t.Context())
		if err != nil || !st.Checked || st.UpdateAvailable != (local == "" || local == "1.2.2") {
			t.Fatalf("local %q: %+v, %v", local, st, err)
		}
		reject := func(st *Status) {
			t.Helper()
			if _, err := u.DownloadLinuxDesktop(t.Context(), st, desktopFile(t)); errs.CodeOf(err) != errs.NotReady {
				t.Fatalf("local %q: %+v, %v", local, st, err)
			}
		}
		reject(st)
		st.Updatable = true
		if local != "1.2.2" {
			reject(st)
			continue
		}
		wire, _ := json.Marshal(st)
		var replay Status
		if err := json.Unmarshal(wire, &replay); err != nil {
			t.Fatal(err)
		}
		reject(&replay)
		f := desktopFile(t)
		if _, err := f.WriteString("existing file"); err != nil {
			t.Fatal(err)
		}
		if _, err := u.DownloadLinuxDesktop(t.Context(), st, f); errs.CodeOf(err) != errs.UpdateRejected {
			t.Fatalf("nonempty file: %v", err)
		}
		if err := os.Remove(u.Root.ManifestPath()); err != nil {
			t.Fatal(err)
		}
		reject(st)
	}
}

func TestLinuxDesktopDownloadRejectsBadResponses(t *testing.T) {
	for _, tc := range []struct{ name, code string }{
		{"sha256", errs.UpdateRejected}, {"size", errs.UpdateRejected}, {"stream", errs.UpdateRejected},
		{"interrupted", errs.UpdateUnavailable},
		{"redirect", errs.UpdateUnavailable}, {"encoding", errs.UpdateUnavailable},
		{"cancel", errs.Canceled}, {"stall", errs.Timeout},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			u := desktopUpdater(t, "1.2.2", []any{desktopRelease("v1.2.3")}, func(w http.ResponseWriter, req *http.Request) {
				if req.Host != "github.com" {
					t.Errorf("followed redirect to %q", req.Host)
				}
				switch tc.name {
				case "sha256":
					io.WriteString(w, strings.ToUpper(desktopPayload))
				case "interrupted":
					w.Header().Set("Content-Length", fmt.Sprint(len(desktopPayload)))
					io.WriteString(w, desktopPayload[:4])
				case "size":
					io.WriteString(w, "short")
				case "stream":
					w.(http.Flusher).Flush()
					io.WriteString(w, desktopPayload+"extra")
				case "redirect":
					http.Redirect(w, req, "https://example.org/payload", http.StatusFound)
				case "encoding":
					w.Header().Set("Content-Encoding", "gzip")
					io.WriteString(w, desktopPayload)
				case "cancel", "stall":
					w.(http.Flusher).Flush()
					if tc.name == "cancel" {
						cancel()
					}
					<-req.Context().Done()
				}
			})
			st, err := u.CheckLinuxDesktop(ctx)
			if err != nil {
				t.Fatal(err)
			}
			st.Updatable = true
			if tc.name == "stall" {
				u.stallTimeout = 50 * time.Millisecond
			}
			manifest, err := os.ReadFile(u.Root.ManifestPath())
			if err != nil {
				t.Fatal(err)
			}
			if sum, err := u.DownloadLinuxDesktop(ctx, st, desktopFile(t)); sum != "" || errs.CodeOf(err) != tc.code {
				t.Fatalf("download: %q, %v", sum, err)
			}
			if after, err := os.ReadFile(u.Root.ManifestPath()); err != nil || string(after) != string(manifest) {
				t.Fatalf("installed manifest changed: %s, %v", after, err)
			}
		})
	}
}

func TestLinuxDesktopInstallerExitBeforeReady(t *testing.T) {
	if !linuxPythonReady() || os.Geteuid() == 0 {
		t.Skip("non-root user and Python 3.11+ required")
	}
	updater := desktopUpdater(t, "1.2.2", []any{desktopRelease("v1.2.3")}, func(w http.ResponseWriter, req *http.Request) {
		io.WriteString(w, desktopPayload)
	})
	dir := updater.Root.Dir
	exe := filepath.Join(dir, "modavd-gui")
	helper := []byte("import sys; sys.exit(1)")
	manifest := fmt.Sprintf(`{"format":"modavd-linux-desktop-v1","version":"1.2.2","platform":"linux-x64","files":{"update.py":{"sha256":"%s"}}}`, hashBytes(helper))
	if err := os.WriteFile(updater.Root.ManifestPath(), []byte(manifest), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "update.py"), helper, 0600); err != nil {
		t.Fatal(err)
	}
	checked, err := updater.CheckLinuxDesktop(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	updater.LinuxDesktopStatus(checked, exe)
	if !checked.Updatable {
		t.Fatalf("not ready: %s", checked.NotUpdatableReason)
	}
	pipe, err := updater.PrepareLinuxDesktop(t.Context(), checked, exe, []string{"--root", dir})
	if pipe != nil || errs.CodeOf(err) != errs.NotReady {
		t.Fatalf("unexpected handoff: %v, %v", pipe, err)
	}
	if files, err := filepath.Glob(filepath.Join(dir, ".modavd-download-*")); err != nil || len(files) != 0 {
		t.Fatalf("unfinished download: %v, %v", files, err)
	}
}

func TestLinuxDesktopHelperRequiresCommit(t *testing.T) {
	if !linuxPythonReady() {
		t.Skip("Python 3.11+ required")
	}
	for _, commit := range []bool{true, false} {
		dir := t.TempDir()
		helper := `
import os, sys
assert sys.argv[1:5] == ["--handoff", "1.2.4", "digest", "--root"]
assert os.getcwd() == sys.argv[5]
assert os.read(3, 20) == b"archive"
print("ready", flush=True)
accepted = sys.stdin.readline() == "commit\n"
open("committed" if accepted else "aborted", "x").close()
`
		if err := os.WriteFile(filepath.Join(dir, "update.py"), []byte(helper), 0600); err != nil {
			t.Fatal(err)
		}
		updater := New(&root.Root{Dir: dir}, nil, Options{})
		f, err := os.CreateTemp(t.TempDir(), "download")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.WriteAt([]byte("archive"), 0); err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		pipe, err := updater.prepareLinuxInstall(ctx, f, "digest", "1.2.4", []string{"--root", dir})
		f.Close()
		if err != nil {
			t.Fatal(err)
		}
		want := "aborted"
		if commit {
			if _, err := io.WriteString(pipe, "commit\n"); err != nil {
				t.Fatal(err)
			}
			want = "committed"
		}
		pipe.Close()
		for {
			if _, err := os.Stat(filepath.Join(dir, want)); err == nil {
				break
			}
			if ctx.Err() != nil {
				t.Fatalf("did not see %s", want)
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
}
