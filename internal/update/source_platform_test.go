package update

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"modavd/internal/errs"
	"modavd/internal/root"
)

func listedRelease(tag string, more map[string]any, assets ...string) map[string]any {
	r := map[string]any{"tag_name": tag, "html_url": "https://github.com/ModAVD/ModAVD/releases/tag/" + tag}
	list := []any{}
	for i, name := range assets {
		list = append(list, map[string]any{"id": i + 1, "name": name, "size": 10,
			"browser_download_url": "https://example.invalid/" + tag + "/" + name})
	}
	r["assets"] = list
	for k, v := range more {
		r[k] = v
	}
	return r
}

// platformSources answers for both sources and counts the requests to each. GitHub's reply is gzipped, as the real
// one is when asked.
type platformSources struct {
	releases            []any
	mirror              string
	github, mirrorAsked atomic.Int32
}

func (s *platformSources) updater(t *testing.T) *Updater {
	t.Helper()
	u := New(&root.Root{Dir: t.TempDir()}, nil, Options{})
	u.httpClient = &http.Client{Transport: sourceTransport(func(req *http.Request) (*http.Response, error) {
		resp := &http.Response{StatusCode: 200, Header: make(http.Header), Request: req}
		if req.URL.Hostname() == "mirrorchyan.com" {
			s.mirrorAsked.Add(1)
			if req.URL.Query().Has("cdk") {
				t.Error("the version check sent the CDK")
			}
			resp.Body = io.NopCloser(strings.NewReader(s.mirror))
			return resp, nil
		}
		s.github.Add(1)
		if req.URL.String() != githubAPI || req.Header.Get("Accept-Encoding") != "gzip" {
			t.Errorf("unexpected GitHub request %s (%s)", req.URL, req.Header.Get("Accept-Encoding"))
		}
		var buf bytes.Buffer
		zw := gzip.NewWriter(&buf)
		if err := json.NewEncoder(zw).Encode(s.releases); err != nil {
			t.Error(err)
		}
		zw.Close()
		resp.Header.Set("Content-Encoding", "gzip")
		resp.Body = io.NopCloser(&buf)
		return resp, nil
	})}
	return u
}

// ModAVD/ModAVD#169: even with a usable patch base, the macOS updater needs a full package.
func TestMirrorDownloadPackageForPlatform(t *testing.T) {
	if err := unsupportedUpdatePlatform(); err != nil {
		t.Skip(err)
	}
	if root.CurrentPlatform().Linux() {
		t.Skip("Linux packages do not come from MirrorChyan")
	}
	isolateRetrySettings(t)
	r := &root.Root{Dir: t.TempDir()}
	manifest := `{"version":"0.60.0","files":{"README.md":{"size":0,"sha256":"` + strings.Repeat("0", 64) + `"}}}`
	if err := os.WriteFile(filepath.Join(r.Dir, manifestName), []byte(manifest), 0600); err != nil {
		t.Fatal(err)
	}
	local, ok := LocalVersion(r)
	if !ok || !patchBaseOK(r, local) {
		t.Fatal("fixture must qualify for an incremental update")
	}
	cdk := "fixture-cdk"
	u := New(r, nil, Options{Source: SourceMirrorChyan, CDK: &cdk})
	u.httpClient = &http.Client{Transport: sourceTransport(func(req *http.Request) (*http.Response, error) {
		q := req.URL.Query()
		if req.URL.Hostname() != "mirrorchyan.com" || q.Get("cdk") != cdk {
			t.Fatal("expected a MirrorChyan download request")
		}
		if root.CurrentPlatform().Windows() {
			if q.Get("current_version") != local.String() {
				t.Error("Windows download omitted the patch base")
			}
		} else if q.Has("current_version") {
			t.Error("full-package download requested a patch")
		}
		return retryTextResponse(req, http.StatusOK, `{"code":0,"data":{"version_name":"v0.61.0","url":"https://example.invalid/full.zip","filesize":10}}`, "application/json"), nil
	})}
	got, err := u.pick(t.Context(), u.status())
	if err != nil || got == nil || got.incremental || got.source != SourceMirrorChyan {
		t.Fatalf("expected a full MirrorChyan package, got %v", err)
	}
}

// A release may carry only some platforms' packages. The highest version with this platform's one is chosen,
// wherever it is in the list; drafts, pre-releases and legacy packages never are.
func TestGitHubLatestLooksBackForThisPlatform(t *testing.T) {
	isolateRetrySettings(t)
	mine := func(version string) string { return "ModAVD-" + version + "-" + platform + ".zip" }
	s := &platformSources{releases: []any{
		listedRelease("v0.63.0", map[string]any{"draft": true}, mine("0.63.0")),
		listedRelease("v0.62.0", map[string]any{"prerelease": true}, mine("0.62.0")),
		listedRelease("v0.61.0", nil, "ModAVD-0.61.0-other-arch.zip", "ModAVD-0.61.0-sources.zip", "SHA256SUMS.txt"),
		listedRelease("nightly", nil, "ModAVD-nightly-"+platform+".zip"),
		listedRelease("v0.59.2", nil, mine("0.59.2")),
		listedRelease("v0.60.0", nil, "ModAVD-0.60.0-sources.zip", mine("0.60.0")),
		listedRelease("v0.58.1", nil, mine("0.58.1")),
		listedRelease("v37.2.10-mas70", nil, "ModAVD-37.2.10-mas70.zip"),
	}}
	r, err := s.updater(t).githubLatest(t.Context())
	if err != nil || r.tag != "v0.60.0" || r.assetName != mine("0.60.0") || r.githubAssetID != 2 ||
		r.url != "https://example.invalid/v0.60.0/"+mine("0.60.0") || !strings.HasSuffix(r.pageURL, "/v0.60.0") {
		t.Fatalf("release = %+v, err = %v", r, err)
	}

	s.releases = s.releases[2:4]
	if _, err := s.updater(t).githubLatest(t.Context()); errs.CodeOf(err) != errs.UpdateUnavailable ||
		!strings.Contains(err.Error(), "没有本机（"+platform+"）能用的整包") {
		t.Fatalf("no package for this platform: %v", err)
	}
}

// Whatever source is saved, a check asks both sources, without the CDK. MirrorChyan's answer counts, GitHub's when it
// has none; a higher version on GitHub comes back separately.
func TestLatestAsksBothSources(t *testing.T) {
	isolateRetrySettings(t)
	cdk := "cdk-secret-1"
	for _, tc := range []struct{ name, saved, mirror, github, want, ahead string }{
		{"same", SourceGitHub, retryMirrorOKBody, "0.37.0", SourceMirrorChyan, ""},
		{"GitHub is ahead", SourceGitHub, retryMirrorOKBody, "0.38.0", SourceMirrorChyan, "v0.38.0"},
		{"GitHub is ahead, MirrorChyan saved", SourceMirrorChyan, retryMirrorOKBody, "0.38.0", SourceMirrorChyan, "v0.38.0"},
		{"GitHub is behind", SourceGitHub, retryMirrorOKBody, "0.36.0", SourceMirrorChyan, ""},
		{"GitHub has nothing", SourceGitHub, retryMirrorOKBody, "", SourceMirrorChyan, ""},
		{"no package on MirrorChyan", SourceGitHub, `{"code":8001,"msg":"resource not found"}`, "0.37.0", SourceGitHub, ""},
		{"unusable MirrorChyan reply", SourceMirrorChyan, `oops`, "0.37.0", SourceGitHub, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := &platformSources{mirror: tc.mirror}
			if tc.github != "" {
				s.releases = []any{listedRelease("v"+tc.github, nil, "ModAVD-"+tc.github+"-"+platform+".zip")}
			}
			u := s.updater(t)
			u.Opt.CDK = &cdk
			r, ahead, err := u.latest(t.Context(), &Status{Source: tc.saved})
			if err != nil || r.source != tc.want || r.tag != "v0.37.0" || s.mirrorAsked.Load() != 1 || s.github.Load() != 1 {
				t.Fatalf("release = %+v, err = %v, MirrorChyan %d, GitHub %d", r, err, s.mirrorAsked.Load(), s.github.Load())
			}
			if got := ahead; (got == nil) != (tc.ahead == "") || got != nil && got.tag != tc.ahead {
				t.Fatalf("ahead = %+v, want %q", got, tc.ahead)
			}
		})
	}
	// --source github asks only GitHub.
	only := &platformSources{mirror: retryMirrorOKBody, releases: []any{listedRelease("v0.38.0", nil, "ModAVD-0.38.0-"+platform+".zip")}}
	u := only.updater(t)
	u.Opt.Source = SourceGitHub
	if r, ahead, err := u.latest(t.Context(), &Status{Source: SourceGitHub}); err != nil || r.tag != "v0.38.0" || ahead != nil ||
		only.mirrorAsked.Load() != 0 || only.github.Load() != 1 {
		t.Fatalf("--source github: %+v, %+v, %v", r, ahead, err)
	}
	// Both fail: the message leads with the saved source's error.
	s := &platformSources{mirror: `oops`}
	if _, _, err := s.updater(t).latest(t.Context(), &Status{Source: SourceGitHub}); err == nil || strings.Contains(err.Error(), "mirrorchyan") {
		t.Fatalf("GitHub saved: %v", err)
	}
	if _, _, err := s.updater(t).latest(t.Context(), &Status{Source: SourceMirrorChyan}); err == nil || !strings.HasPrefix(errs.As(err).Message, "mirrorchyan: ") {
		t.Fatalf("MirrorChyan saved: %v", err)
	}
}

// Someone who cannot reach GitHub gets MirrorChyan's answer after a short wait, and the GitHub request ends.
func TestLatestDoesNotWaitLongForGitHub(t *testing.T) {
	isolateRetrySettings(t)
	saved := githubGrace
	githubGrace = 20 * time.Millisecond
	t.Cleanup(func() { githubGrace = saved })
	ended := make(chan struct{})
	u := New(&root.Root{Dir: t.TempDir()}, nil, Options{})
	u.httpClient = &http.Client{Transport: sourceTransport(func(req *http.Request) (*http.Response, error) {
		if req.URL.Hostname() == "mirrorchyan.com" {
			return retryTextResponse(req, 200, retryMirrorOKBody, "application/json"), nil
		}
		<-req.Context().Done()
		close(ended)
		return nil, req.Context().Err()
	})}
	begun := time.Now()
	r, ahead, err := u.latest(t.Context(), &Status{Source: SourceGitHub})
	if err != nil || r.source != SourceMirrorChyan || ahead != nil || time.Since(begun) > 5*time.Second {
		t.Fatalf("release = %+v, %+v, err = %v after %v", r, ahead, err, time.Since(begun))
	}
	<-ended
}

// The size limit counts the unpacked reply, and a package without an address or size is never offered.
func TestGitHubListRejectsHugeAndIncompleteReplies(t *testing.T) {
	isolateRetrySettings(t)
	name := "ModAVD-0.60.0-" + platform + ".zip"
	huge := &platformSources{releases: []any{listedRelease("v0.60.0", map[string]any{"body": strings.Repeat(" ", maxAPIBytes)}, name)}}
	if _, err := huge.updater(t).githubLatest(t.Context()); err == nil || !strings.Contains(err.Error(), "GitHub 的响应超过") || huge.github.Load() != 1 {
		t.Fatalf("huge reply: %v after %d requests", err, huge.github.Load())
	}
	for _, broken := range []map[string]any{
		{"name": name, "size": 0, "browser_download_url": "https://example.invalid/a.zip"},
		{"name": name, "size": 10, "browser_download_url": ""},
	} {
		s := &platformSources{releases: []any{
			listedRelease("v0.60.0", map[string]any{"assets": []any{broken}}),
			listedRelease("v0.59.0", nil, "ModAVD-0.59.0-"+platform+".zip"),
		}}
		if r, err := s.updater(t).githubLatest(t.Context()); err == nil || !strings.Contains(err.Error(), "附件信息不完整") {
			t.Fatalf("incomplete asset: %+v, %v", r, err)
		}
	}
}
