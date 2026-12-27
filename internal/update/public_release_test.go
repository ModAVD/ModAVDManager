// Copyright 2026 qyac

package update

import (
	"fmt"
	"net/http"
	"os"
	"strings"
	"testing"

	"modavd/internal/logx"
)

func TestAnonymousGitHubRelease(t *testing.T) {
	const latest = "https://github.com/ModAVD/ModAVD/releases/latest"
	const page = "https://github.com/ModAVD/ModAVD/releases/tag/v1.2.3"
	const base = "https://raw.githubusercontent.com/ModAVD/ModAVD/v1.2.3/release/1.2.3"
	const note = `<!-- modavd: {"version":"v1.2.3","min_updater":"1.1.0","min_automas":"5.9.0-beta.1","next_only":true} -->`
	name := "ModAVD-1.2.3-" + platform + ".zip"
	digest := strings.Repeat("b", 64)
	record := fmt.Sprintf(`{%q:{"bytes":105,"platform":%q,"full":false,"sha256":%q}}`, name, platform, digest)
	for _, tc := range []struct {
		name                    string
		status                  int
		location, assets, notes string
		requests                int
		ok                      bool
	}{
		{"quota", 403, page, record, note, 4, true},
		{"limited", 429, page, record, note, 4, true},
		{"stricter saved minimum", 403, page, record, note, 4, true},
		{"older saved minimum", 403, page, record, note, 4, true},
		{"different saved version", 429, page, record, note, 4, true},
		{"other host", 403, "https://other.invalid/v1.2.3", record, note, 2, false},
		{"mismatched tag", 429, page, record, strings.Replace(note, "1.2.3", "1.2.2", 1), 4, false},
		{"missing requirements", 429, page, record, "not a release note", 4, false},
		{"invalid minimum", 429, page, record, strings.Replace(note, "1.1.0", "?", 1), 4, false},
		{"invalid automas", 403, page, record, strings.Replace(note, "5.9.0-beta.1", " ", 1), 4, false},
		{"other platform", 429, page, strings.ReplaceAll(record, platform, "unknown"), note, 3, false},
		{"no digest", 403, page, strings.ReplaceAll(record, digest, ""), note, 3, false},
		{"not a rate limit", 404, page, record, note, 1, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			u, logs := newRetryUpdater(t, sourceTransport(func(req *http.Request) (*http.Response, error) {
				calls++
				if req.Header.Get("Authorization") != "" || req.URL.Query().Has("cdk") {
					t.Fatal("unexpected credentials")
				}
				switch req.URL.String() {
				case githubAPI:
					return retryTextResponse(req, tc.status, "{}", "application/json"), nil
				case latest:
					if req.Method != http.MethodHead {
						t.Fatal("expected a HEAD request")
					}
					resp := retryTextResponse(req, 302, "", "text/html")
					resp.Header.Set("Location", tc.location)
					return resp, nil
				case base + ".assets.json":
					return retryTextResponse(req, 200, tc.assets, "application/json"), nil
				case base + ".md":
					return retryTextResponse(req, 200, tc.notes, "text/plain"), nil
				}
				t.Fatalf("unexpected request: %s", req.URL.Host)
				return nil, nil
			}))
			u.githubAPI = ""
			u.l.root = t.TempDir()
			wantMin := "1.1.0"
			if strings.Contains(tc.name, "saved") {
				if err := os.MkdirAll(u.l.dir(), 0o755); err != nil {
					t.Fatal(err)
				}
				saved := &release{version: Version{1, 2, 3}, minUpdater: "1.2.0"}
				switch tc.name {
				case "stricter saved minimum":
					wantMin = saved.minUpdater
				case "older saved minimum":
					saved.minUpdater = "1.0.0"
				case "different saved version":
					saved.version.Patch++
				}
				u.saveLatestNotes(saved)
			}
			r, err := u.githubLatest(t.Context())
			if calls != tc.requests || (err == nil) != tc.ok {
				t.Fatalf("calls %d, error %v", calls, err)
			}
			if !tc.ok {
				return
			}
			if r.tag != "v1.2.3" || r.url != "https://github.com/ModAVD/ModAVD/releases/download/v1.2.3/"+name ||
				r.sha256 != digest || r.size != 105 || r.minUpdater != wantMin || r.minAutoMAS != "5.9.0-beta.1" ||
				!r.nextOnly || r.githubToken != "" || logs.count(logx.Warn) != 0 {
				t.Fatal("incomplete or noisy anonymous update metadata")
			}
		})
	}
}
