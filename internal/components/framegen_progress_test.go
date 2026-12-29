package components

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"modavd/internal/errs"
	"modavd/internal/framegen"
	"modavd/internal/root"
	"modavd/internal/testutil"
)

// The user-visible final progress is emitted by the real FetchFrameGen route,
// including a first download that leaves actual cache files on failure.
func TestFrameGenResumeNetworkSpeed(t *testing.T) {
	for _, tc := range []struct {
		name                                        string
		packed, complete, partial, fallback, inCall bool
	}{
		{name: "complete/raw", complete: true},
		{name: "complete/packed", packed: true, complete: true},
		{name: "suffix/raw", partial: true},
		{name: "suffix/packed", packed: true, partial: true},
		{name: "full-200/raw", partial: true, fallback: true},
		{name: "same-run-200/raw", fallback: true, inCall: true},
		{name: "fresh/raw"},
		{name: "fresh/packed", packed: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rt, data := frameGenResumeFixture(t, "", tc.packed)
			data["/first"] = bytes.Repeat([]byte("complete companion fixture\n"), 131072)
			rt.Files[0].Size = int64(len(data["/first"]))
			hash := sha256.Sum256(data["/first"])
			rt.Files[0].SHA256 = hex.EncodeToString(hash[:])
			transfer := rt.Files[1].Size
			if tc.packed {
				transfer = rt.Files[1].Packed
			}
			prefix := 3 * transfer / 4
			var mu sync.Mutex
			retry, cut := !tc.complete && !tc.partial, false
			var sent int64
			var requestStart time.Time
			var requests []string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				path, rg := req.URL.Path, req.Header.Get("Range")
				mu.Lock()
				second := retry
				stop := path == "/big" && ((!second && tc.partial) || (tc.inCall && !cut))
				alreadyCut := cut
				if stop {
					cut = true
				}
				if second {
					requests = append(requests, path+" "+rg)
					if path != "/terms" && requestStart.IsZero() {
						requestStart = time.Now()
					}
				}
				mu.Unlock()
				b, ok := data[path]
				if !ok || path == "/decoded" {
					http.NotFound(w, req)
					return
				}
				if stop && alreadyCut {
					w.WriteHeader(503)
					return
				}
				a, z, status := int64(0), int64(len(b))-1, http.StatusOK
				if rg != "" && !(tc.fallback && second && path == "/big") {
					left, right, ok := strings.Cut(strings.TrimPrefix(rg, "bytes="), "-")
					if !ok {
						w.WriteHeader(416)
						return
					}
					var err error
					a, err = strconv.ParseInt(left, 10, 64)
					if err != nil {
						w.WriteHeader(416)
						return
					}
					if right != "" {
						z, err = strconv.ParseInt(right, 10, 64)
						if err != nil {
							w.WriteHeader(416)
							return
						}
					}
					if a < 0 || z < a || z >= int64(len(b)) {
						w.WriteHeader(416)
						return
					}
					w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", a, z, len(b)))
					status = http.StatusPartialContent
				}
				w.Header().Set("Content-Length", fmt.Sprint(z-a+1))
				// Give the actual meter enough time to sample; known request
				// and final callback timestamps bound its private timer.
				if second && path != "/terms" {
					time.Sleep(1100 * time.Millisecond)
				}
				w.WriteHeader(status)
				body := b[a : z+1]
				if stop {
					body = body[:prefix]
				}
				n, err := w.Write(body)
				if second && path != "/terms" {
					mu.Lock()
					sent += int64(n)
					mu.Unlock()
					if err != nil {
						t.Errorf("fixture transfer: %v", err)
					}
				}
			}))
			defer srv.Close()
			rt.Files[0].URL, rt.Files[1].URL = srv.URL+"/first", srv.URL+"/big"
			rt.Licenses[0].URL = srv.URL + "/terms"
			oldOf, oldSupported, oldPlatform, oldEvery := frameGenRuntimeOf, frameGenSupported, fetchPlatform, progressEvery
			t.Cleanup(func() {
				frameGenRuntimeOf, frameGenSupported, fetchPlatform, progressEvery = oldOf, oldSupported, oldPlatform, oldEvery
			})
			frameGenRuntimeOf = func(id string) (framegen.Runtime, bool) { return rt, id == rt.ID }
			frameGenSupported = func(string) bool { return true }
			fetchPlatform = root.WindowsPlatform()
			progressEvery = 0
			r, err := root.New(testutil.TempDir(t))
			if err != nil {
				t.Fatal(err)
			}
			if tc.complete || tc.partial {
				blocker := filepath.Join(r.Dir, "sdk", framegen.Dir)
				if tc.complete {
					if err := os.MkdirAll(filepath.Dir(blocker), 0o755); err != nil {
						t.Fatal(err)
					}
					if err := os.WriteFile(blocker, []byte("block install"), 0o644); err != nil {
						t.Fatal(err)
					}
				}
				_, err := FetchFrameGen(context.Background(), r, rt.ID, Options{AcceptLicense: true})
				want := errs.ComponentsUnavailable
				if tc.complete {
					want = errs.Internal
				}
				if errs.CodeOf(err) != want {
					t.Fatalf("first download expected failure %s: %v", want, err)
				}
				cache := filepath.Join(r.Dir, "downloads", framegen.Dir, rt.ID)
				retained := transfer
				if tc.partial {
					retained = prefix
				}
				for _, check := range []struct {
					f    framegen.File
					size int64
				}{{rt.Files[0], rt.Files[0].Size}, {rt.Files[1], retained}} {
					fi, err := os.Stat(frameGenCachePath(cache, check.f))
					if err != nil || fi.Size() != check.size {
						t.Fatalf("cache %s did not survive: %v %v", check.f.Name, fi, err)
					}
				}
				if tc.complete {
					if err := os.Remove(blocker); err != nil {
						t.Fatal(err)
					}
				}
				mu.Lock()
				retry = true
				mu.Unlock()
			}
			var reports []Progress
			var finalTime time.Time
			beforeFetch := time.Now()
			res, err := FetchFrameGen(context.Background(), r, rt.ID, Options{AcceptLicense: true, Progress: func(p Progress) {
				if p.Stage == "downloading" {
					reports = append(reports, p)
					if p.Final {
						finalTime = time.Now()
					}
				}
			}})
			if err != nil || res == nil || !res.Runtime.Ready {
				t.Fatalf("second fetch: %v %v", res, err)
			}
			if len(reports) == 0 || finalTime.IsZero() {
				t.Fatal("no final download progress")
			}
			final := reports[len(reports)-1]
			total := rt.DownloadBytes()
			if !final.Final || final.Done != total || final.Total != total {
				t.Fatalf("final progress: %+v", final)
			}
			mu.Lock()
			actual, start, gotRequests := sent, requestStart, append([]string(nil), requests...)
			mu.Unlock()
			expected := total
			if tc.inCall {
				expected += prefix
			}
			if tc.complete {
				expected = 0
			} else if tc.partial {
				expected = transfer
				if !tc.fallback {
					expected -= prefix
				}
			}
			if actual != expected {
				t.Fatalf("actual transferred %d want %d, requests %q", actual, expected, gotRequests)
			}
			t.Logf("actual component bytes=%d total=%d final speed=%.2f message=%s requests=%q", actual, total, final.Speed, final.Message, gotRequests)
			if actual == 0 {
				for _, p := range reports {
					if p.Speed != 0 {
						t.Errorf("fully cached retry reported nonzero speed: %.2f", p.Speed)
						break
					}
				}
			} else {
				for _, p := range reports {
					// Each instantaneous sample spans at least a second; a
					// smoothed sample cannot exceed all actual network bytes.
					if !p.Final && (p.Speed < 0 || p.Speed > float64(actual)) {
						t.Errorf("sample speed includes cache or reverses: %.2f for %d received bytes", p.Speed, actual)
					}
				}
				minBytes := final.Speed * finalTime.Sub(start).Seconds()
				maxBytes := final.Speed * finalTime.Sub(beforeFetch).Seconds()
				if final.Speed <= 0 || minBytes > float64(actual)*1.02 || maxBytes < float64(actual)*0.98 {
					t.Errorf("average implies bytes [%.0f,%.0f], network actually %d", minBytes, maxBytes, actual)
				}
				if tc.partial && reports[0].Done == rt.Files[0].Size && reports[0].Speed != 0 {
					t.Errorf("cache-only completion reported nonzero speed: %.2f", reports[0].Speed)
				}
			}
		})
	}
}
