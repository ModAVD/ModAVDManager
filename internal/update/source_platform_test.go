package update

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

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
	github, mirrorAsked int
}

func (s *platformSources) updater(t *testing.T) *Updater {
	t.Helper()
	u := New(&root.Root{Dir: t.TempDir()}, nil, Options{})
	u.httpClient = &http.Client{Transport: sourceTransport(func(req *http.Request) (*http.Response, error) {
		resp := &http.Response{StatusCode: 200, Header: make(http.Header), Request: req}
		if req.URL.Hostname() == "mirrorchyan.com" {
			s.mirrorAsked++
			if req.URL.Query().Has("cdk") {
				t.Error("the version check sent the CDK")
			}
			resp.Body = io.NopCloser(strings.NewReader(s.mirror))
			return resp, nil
		}
		s.github++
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

// Whatever source is saved, a check asks MirrorChyan first, without the CDK, and GitHub only when that fails.
func TestLatestAsksMirrorFirst(t *testing.T) {
	isolateRetrySettings(t)
	cdk := "cdk-secret-1"
	for _, tc := range []struct {
		name, saved, mirror, want string
		github                    int
	}{
		{"GitHub saved", SourceGitHub, retryMirrorOKBody, SourceMirrorChyan, 0},
		{"MirrorChyan saved", SourceMirrorChyan, retryMirrorOKBody, SourceMirrorChyan, 0},
		{"no package there", SourceGitHub, `{"code":8001,"msg":"resource not found"}`, SourceGitHub, 1},
		{"unusable reply", SourceGitHub, `oops`, SourceGitHub, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := &platformSources{mirror: tc.mirror, releases: []any{listedRelease("v0.37.0", nil, "ModAVD-0.37.0-"+platform+".zip")}}
			u := s.updater(t)
			u.Opt.CDK = &cdk
			r, err := u.latest(t.Context(), &Status{Source: tc.saved})
			if err != nil || r.source != tc.want || r.tag != "v0.37.0" || s.mirrorAsked != 1 || s.github != tc.github {
				t.Fatalf("release = %+v, err = %v, MirrorChyan %d, GitHub %d", r, err, s.mirrorAsked, s.github)
			}
		})
	}
	// --source github asks only GitHub.
	only := &platformSources{mirror: retryMirrorOKBody, releases: []any{listedRelease("v0.37.0", nil, "ModAVD-0.37.0-"+platform+".zip")}}
	u := only.updater(t)
	u.Opt.Source = SourceGitHub
	if r, err := u.latest(t.Context(), &Status{Source: SourceGitHub}); err != nil || r.source != SourceGitHub || only.mirrorAsked != 0 || only.github != 1 {
		t.Fatalf("--source github: %+v, %v, MirrorChyan %d, GitHub %d", r, err, only.mirrorAsked, only.github)
	}
	// Both fail: the message leads with the saved source's error.
	s := &platformSources{mirror: `oops`}
	if _, err := s.updater(t).latest(t.Context(), &Status{Source: SourceGitHub}); err == nil || strings.Contains(err.Error(), "mirrorchyan") {
		t.Fatalf("GitHub saved: %v", err)
	}
	if _, err := s.updater(t).latest(t.Context(), &Status{Source: SourceMirrorChyan}); err == nil || !strings.HasPrefix(errs.As(err).Message, "mirrorchyan: ") {
		t.Fatalf("MirrorChyan saved: %v", err)
	}
}

// The size limit counts the unpacked reply, and a package without an address or size is never offered.
func TestGitHubListRejectsHugeAndIncompleteReplies(t *testing.T) {
	isolateRetrySettings(t)
	name := "ModAVD-0.60.0-" + platform + ".zip"
	huge := &platformSources{releases: []any{listedRelease("v0.60.0", map[string]any{"body": strings.Repeat(" ", maxAPIBytes)}, name)}}
	if _, err := huge.updater(t).githubLatest(t.Context()); err == nil || !strings.Contains(err.Error(), "GitHub 的响应超过") || huge.github != 1 {
		t.Fatalf("huge reply: %v after %d requests", err, huge.github)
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
