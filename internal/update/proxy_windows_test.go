// Copyright 2026 qyac

package update

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"modavd/internal/errs"
	"modavd/internal/logx"
)

// An empty profile can stage the update even if the API is rate limited,
// GitHub cannot serve ranges or the full archive, and two mirrors fail.
func TestAnonymousGitHubPrepare(t *testing.T) {
	withSettings(t, SourceGitHub, "")
	archive := zipOf(t, 37, pkgFiles(37, nil), false)
	const asset = "ModAVD-0.37.0-win-x64.zip"
	const official = "https://github.com/ModAVD/ModAVD/releases/download/v0.37.0/" + asset
	const raw = "https://raw.githubusercontent.com/ModAVD/ModAVD/v0.37.0/release/0.37.0"
	const note = `<!-- modavd: {"version":"v0.37.0","min_updater":"0.36.0","min_automas":"5.9.0-beta.1","next_only":false} -->`
	logs := &retryLogCapture{}
	u := New(writeRoot(t, 36, nil), logx.New(logs.sink), Options{Source: SourceGitHub})
	var order []string
	u.httpClient = &http.Client{Transport: sourceTransport(func(req *http.Request) (*http.Response, error) {
		if req.Header.Get("Authorization") != "" || req.URL.Query().Has("cdk") {
			t.Fatal("unexpected credentials")
		}
		bundle := func(body string) *http.Response {
			resp := retryTextResponse(req, 200, body, "application/octet-stream")
			resp.ContentLength = int64(len(body))
			return resp
		}
		switch req.URL.String() {
		case githubAPI:
			return retryTextResponse(req, 429, "{}", "application/json"), nil
		case "https://github.com/ModAVD/ModAVD/releases/latest":
			resp := retryTextResponse(req, 302, "", "text/html")
			resp.Header.Set("Location", "/ModAVD/ModAVD/releases/tag/v0.37.0")
			return resp, nil
		case raw + ".assets.json":
			record := fmt.Sprintf(`{%q:{"bytes":%d,"platform":"win-x64","full":false,"sha256":%q}}`, asset, len(archive), hashBytes(archive))
			return retryTextResponse(req, 200, record, "application/json"), nil
		case raw + ".md":
			return retryTextResponse(req, 200, note, "text/plain"), nil
		case official:
			if req.Header.Get("Range") != "" {
				order = append(order, "range")
			} else {
				order = append(order, "official")
			}
		case "https://gh-proxy.org/" + official:
			order = append(order, "first")
		case "https://ghproxy.net/" + official:
			order = append(order, "second")
			return bundle(strings.Repeat("x", len(archive))), nil
		case "https://gh-proxy.com/" + official:
			order = append(order, "third")
			return bundle(string(archive)), nil
		default:
			t.Fatalf("unexpected endpoint: %s", req.URL)
		}
		return retryTextResponse(req, 503, "", "text/plain"), nil
	})}
	st, err := u.Prepare(t.Context())
	if err != nil || st.PreparedVersion != "v0.37.0" || len(st.Notices) != 0 || logs.count(logx.Warn) != 0 ||
		!slices.Equal(order, []string{"range", "official", "first", "second", "third"}) {
		t.Fatalf("prepare: %s, notices %v, err %v, order %v, logs %s", st.PreparedVersion, st.Notices, err, order, logs.text())
	}
}

func TestGitHubMirrorLockedBadPart(t *testing.T) {
	r := mirrorTestRelease()
	name := filepath.Join(t.TempDir(), "update.zip.part")
	if err := os.WriteFile(name, []byte("broken"), 0o600); err != nil {
		t.Fatal(err)
	}
	// An open file on Windows can still be read and checked but not removed.
	reader, err := os.Open(name)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	retry, err := checkDownloadedPart(name, r, func(p string) (bool, error) {
		sum, err := hashFile(p)
		return sum == r.sha256, err
	})
	if retry || errs.CodeOf(err) != errs.UpdateRejected || strings.Contains(err.Error(), name) {
		t.Fatalf("locked bad part: retry=%t, err=%v", retry, err)
	}
	if data, err := os.ReadFile(name); err != nil || string(data) != "broken" {
		t.Fatalf("locked file changed: %q, %v", data, err)
	}
}

// All names below are synthetic. The local proxy itself supplies the replies.
func TestUpdateProxyCheckAndPrepare(t *testing.T) {
	withSettings(t, SourceGitHub, "")
	t.Setenv("NO_PROXY", "*")
	archive := zipOf(t, 37, pkgFiles(37, nil), false)
	const asset = "ModAVD-0.37.0-win-x64.zip"
	var github, mirror, redirect, resumed, next atomic.Int32
	second := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		next.Add(1)
		fmt.Fprint(w, retryGitHubOKBody())
	}))
	defer second.Close()
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Hostname() {
		case "github.invalid":
			github.Add(1)
			fmt.Fprintf(w, `[{"tag_name":"v0.37.0","assets":[{"name":%q,"size":%d,"browser_download_url":"http://asset.invalid/bundle","digest":"sha256:%s"}]}]`, asset, len(archive), hashBytes(archive))
		case "mirror.invalid":
			mirror.Add(1)
			fmt.Fprint(w, retryMirrorOKBody)
		case "asset.invalid":
			redirect.Add(1)
			// A change from another window must wait for the next operation.
			if _, err := SaveCredentials(SettingsChange{Proxy: &second.URL}); err != nil {
				t.Error(err)
			}
			http.Redirect(w, r, "http://cdn.invalid/bundle", http.StatusFound)
		case "cdn.invalid":
			if r.Header.Get("Range") != "bytes=17-" {
				t.Errorf("lost resume header: %q", r.Header.Get("Range"))
			}
			resumed.Add(1)
			http.ServeContent(w, r, asset, zipTime, bytes.NewReader(archive))
		default:
			t.Error("unexpected proxy request")
			w.WriteHeader(http.StatusBadGateway)
		}
	}))
	defer proxy.Close()
	address := proxy.Listener.Addr().String()
	if s, err := SaveCredentials(SettingsChange{Proxy: &address}); err != nil || !s.HasProxy() || s.proxy != proxy.URL {
		t.Fatalf("save proxy: %v", err)
	}
	logger, _, logs := collect()
	u := New(writeRoot(t, 36, nil), logger, Options{})
	u.githubAPI, u.mirrorAPI = "http://github.invalid/releases", "http://mirror.invalid/api"
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if st, err := u.Check(ctx); err != nil || !st.UpdateAvailable || github.Load() != 1 || mirror.Load() != 1 {
		t.Fatalf("check through proxy: %v, GitHub %d, MirrorChyan %d", err, github.Load(), mirror.Load())
	}
	part := u.l.downloadAt(asset) + ".part"
	if err := os.MkdirAll(filepath.Dir(part), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(part, archive[:17], 0600); err != nil {
		t.Fatal(err)
	}
	if st, err := u.Prepare(ctx); err != nil || st.PreparedVersion != "v0.37.0" {
		t.Fatalf("prepare through proxy: %v, version %q", err, st.PreparedVersion)
	}
	if github.Load() != 2 || redirect.Load() != 1 || resumed.Load() != 1 || next.Load() != 0 {
		t.Fatalf("requests: %d API, %d redirects, %d resumes, %d on second proxy", github.Load(), redirect.Load(), resumed.Load(), next.Load())
	}
	if strings.Contains(logs(), address) || !strings.Contains(logs(), "更新代理") {
		t.Error("the log should report only the proxy mode")
	}
	u.Opt.Source = SourceGitHub
	if _, err := u.Check(ctx); err != nil || next.Load() != 1 {
		t.Fatalf("next operation did not reload proxy: %v", err)
	}
}

func TestUpdateProxyConnectFailure(t *testing.T) {
	withSettings(t, SourceGitHub, "")
	var connects atomic.Int32
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodConnect || r.Host != "source.invalid:443" {
			t.Error("expected an HTTPS tunnel")
		}
		connects.Add(1)
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer proxy.Close()
	if _, err := SaveCredentials(SettingsChange{Proxy: &proxy.URL}); err != nil {
		t.Fatal(err)
	}
	logger, _, logs := collect()
	u := New(writeRoot(t, 36, nil), logger, Options{Source: SourceGitHub})
	u.githubAPI = "https://source.invalid/releases"
	u.apiWait = func(context.Context, time.Duration) error { return nil }
	_, err := u.Check(context.Background())
	if err == nil || connects.Load() != apiAttempts || !strings.Contains(errs.As(err).Advice, "更新代理") {
		t.Fatalf("CONNECT attempts %d, error %v", connects.Load(), err)
	}
	run, err := u.forNetwork()
	if err != nil {
		t.Fatal(err)
	}
	address := proxy.Listener.Addr().String()
	proxy.Close()
	_, err = run.fetch(context.Background(), &release{source: SourceGitHub, url: "https://source.invalid/asset", size: 10}, filepath.Join(t.TempDir(), "download.part"), "test")
	if err == nil || strings.Contains(logs()+errs.LogText(err), address) {
		t.Fatal("expected a download failure without the private proxy address")
	}
}
