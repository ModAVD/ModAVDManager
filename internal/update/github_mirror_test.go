// Copyright 2026 qyac

package update

import (
	"context"
	"errors"
	"net/http"
	"os"
	"slices"
	"strings"
	"testing"

	"modavd/internal/download"
	"modavd/internal/errs"
	"modavd/internal/logx"
)

const mirrorAssetURL = "https://github.com/ModAVD/ModAVD/releases/download/v1.0.0/test.zip"

func mirrorTestRelease() *release {
	return &release{source: SourceGitHub, tag: "v1.0.0", assetName: "test.zip",
		url: mirrorAssetURL, size: 6, sha256: hashBytes([]byte("update"))}
}

func TestGitHubMirrorRoutes(t *testing.T) {
	r := mirrorTestRelease()
	auto := []string{"", "https://gh-proxy.org/", "https://ghproxy.net/", "https://gh-proxy.com/"}
	check := func(setting string, want []string) {
		t.Helper()
		if err := r.setGitHubRoutes(setting); err != nil || !slices.Equal(r.githubRoutes, want) {
			t.Fatalf("setting %q: routes %q, want %q: %v", setting, r.githubRoutes, want, err)
		}
	}
	check("", auto)
	check("off", nil)
	check("https://mirror.invalid/cache", append([]string{"https://mirror.invalid/cache/"}, auto...))
	check("https://ghproxy.net", []string{auto[2], "", auto[1], auto[3]})
	check("HTTPS://GHPROXY.NET:443/", []string{auto[2], "", auto[1], auto[3]})
	for _, value := range []string{
		"http://mirror.invalid", "https://", "https://fixture@mirror.invalid/", "https://mirror.invalid:0/",
		"https://mirror.invalid:65536", "https://mirror.invalid//../", "https://mirror.invalid/%2e/",
		"https://mirror.invalid/?token=fixture", "https://mirror.invalid/#fixture", "https://mirror.invalid/https://github.com/",
	} {
		if prefix, err := githubMirrorPrefix(value); prefix != "" || errs.CodeOf(err) != errs.InvalidArgument || strings.Contains(err.Error(), "fixture") {
			t.Errorf("invalid prefix %q returned %q, %v", value, prefix, err)
		}
	}
	r.sha256 = ""
	check("https://mirror.invalid", nil)
	r = mirrorTestRelease()
	r.url += "?signed=private"
	check("", nil)
	r = mirrorTestRelease()
	r.source = SourceMirrorChyan
	check("", nil)
}

func TestGitHubMirrorDownload(t *testing.T) {
	const (
		custom = "https://mirror.invalid/cache/"
		api    = githubReleases + "/assets/42"
		first  = "https://gh-proxy.org/" + mirrorAssetURL
		second = "https://ghproxy.net/" + mirrorAssetURL
		third  = "https://gh-proxy.com/" + mirrorAssetURL
		cdn    = "https://cdn.invalid/file"
	)
	type reply struct {
		url    string
		status int
		body   string // Location for redirects.
	}
	for _, tc := range []struct {
		name, setting string
		replies       []reply
	}{
		{"fallback", "", []reply{
			{mirrorAssetURL, 503, ""}, {first, 200, "<html>error</html>"},
			{second, 200, "broken"}, // Correct length, wrong digest.
			{third, 200, "update"},
		}},
		{"redirect", custom, []reply{
			{custom + mirrorAssetURL, 302, "http://cdn.invalid/unsafe"},
			{api, 502, ""}, {first, 302, cdn}, {cdn, 200, "update"},
		}},
		{"exhausted", "", []reply{{mirrorAssetURL, 503, ""}, {first, 503, ""}, {second, 503, ""}, {third, 503, ""}}},
		{"resume", "", []reply{{mirrorAssetURL, 200, "up"}, {first, 206, "date"}}},
		{"bad prefix", "", []reply{
			{mirrorAssetURL, 503, ""}, {first, 503, ""}, {second, 200, "xx"},
			{third, 206, "date"}, {third, 200, "update"},
		}},
		{"cancel", "", []reply{{mirrorAssetURL, 200, "update"}}},
		{"local write", "", []reply{{mirrorAssetURL, 200, "update"}}},
		{"local write off", "off", []reply{{mirrorAssetURL, 200, "update"}}},
		{"local file changed", "", []reply{{mirrorAssetURL, 200, "update"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := mirrorTestRelease()
			if tc.name == "redirect" {
				r.githubAssetID, r.githubToken = 42, "TEST_TOKEN"
			}
			if err := r.setGitHubRoutes(tc.setting); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			u, logs := newRetryUpdater(t, nil)
			u.l.root = t.TempDir()
			u.networkSettings = &Settings{proxy: "http://proxy.invalid:8080"}
			calls := 0
			u.httpClient.Transport = sourceTransport(func(req *http.Request) (*http.Response, error) {
				if calls >= len(tc.replies) || req.URL.String() != tc.replies[calls].url {
					t.Fatalf("unexpected request %d: %s", calls+1, req.URL)
				}
				step := tc.replies[calls]
				calls++
				auth := req.Header.Get("Authorization")
				if (step.url == api && auth != "Bearer TEST_TOKEN") || (step.url != api && auth != "") ||
					req.Header.Get("Referer") != "" {
					t.Errorf("unexpected credentials or referrer at %s", step.url)
				}
				switch tc.name {
				case "cancel":
					cancel()
					return nil, ctx.Err()
				case "local write", "local write off":
					if err := os.Remove(u.l.download()); err != nil { // Fail opening the part.
						t.Fatal(err)
					}
				}
				resp := retryTextResponse(req, step.status, step.body, "application/octet-stream")
				resp.ContentLength = int64(len(step.body))
				if step.status == 206 {
					if req.Header.Get("Range") != "bytes=2-" {
						t.Fatal("missing resume request")
					}
					resp.Header.Set("Content-Range", "bytes 2-5/6")
				} else if req.Header.Get("Range") != "" {
					t.Fatal("unexpected resume request")
				}
				if step.status == 200 && len(step.body) == 2 {
					resp.ContentLength = r.size // interrupted full download
				}
				if step.status == http.StatusFound {
					resp.Header.Set("Location", step.body)
				} else if strings.HasPrefix(step.body, "<html>") {
					resp.Header.Set("Content-Type", "text/html")
				}
				return resp, nil
			})
			var path string
			var err error
			if tc.name == "local file changed" {
				path, err = u.downloadChecked(ctx, r, func(string) (bool, error) {
					return false, packageError("本地更新归档已改变")
				})
			} else {
				path, err = u.download(ctx, r)
			}
			if logs.count(logx.Warn) != 0 {
				t.Fatalf("unexpected intermediate warning: %s", logs.text())
			}
			if calls != len(tc.replies) || r.url != mirrorAssetURL {
				t.Fatalf("calls %d, expected %d, release URL %s: %v", calls, len(tc.replies), r.url, err)
			}
			if strings.Contains(logs.text()+errs.LogText(err), "TEST_TOKEN") {
				t.Fatal("credentials in logs or error")
			}
			switch tc.name {
			case "exhausted":
				if errs.CodeOf(err) != errs.UpdateUnavailable {
					t.Fatalf("exhausted: %v", err)
				}
			case "cancel":
				if errs.CodeOf(err) != errs.Canceled {
					t.Fatalf("cancel: %v", err)
				}
			case "local file changed":
				if errs.CodeOf(err) != errs.UpdateRejected {
					t.Fatalf("changed local file: %v", err)
				}
			case "local write", "local write off":
				var transfer *download.Error
				if !errors.As(err, &transfer) || transfer.Kind != download.LocalWrite {
					t.Fatalf("write: %v", err)
				}
			default:
				if b, readErr := os.ReadFile(path); err != nil || readErr != nil || string(b) != "update" {
					t.Fatalf("download %q: %v, read: %v", b, err, readErr)
				}
			}
		})
	}
}
