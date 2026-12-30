//go:build windows

package update

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"modavd/internal/logx"
	"modavd/internal/root"
)

// The subprocess has only a test-owned root and loopback release server.
func TestRangeResumeProcessChild(t *testing.T) {
	dir, endpoint := os.Getenv("MODAVD_RANGE_TEST_ROOT"), os.Getenv("MODAVD_RANGE_TEST_URL")
	if dir == "" || endpoint == "" {
		t.Skip("subprocess helper")
	}
	withSettings(t, SourceGitHub, "")
	r, err := root.New(dir)
	if err != nil {
		t.Fatal(err)
	}
	u := New(r, logx.Nop(), Options{Source: SourceGitHub, AutoMASVersion: "5.10.0"})
	u.githubAPI = endpoint + "/gh"
	u.httpClient = &http.Client{}
	u.scan = func(bool) ([]processUse, error) { return nil, nil }
	st, err := u.Prepare(t.Context())
	if err != nil || st.Phase != phaseStaged || stagedMode(u) != "range" {
		t.Fatalf("prepare: %+v %v", st, err)
	}
}

func TestRangeResumesAfterProcessExit(t *testing.T) {
	t.Run("published digest", func(t *testing.T) { rangeResumeAfterProcessExit(t, true, false) })
	t.Run("without digest", func(t *testing.T) { rangeResumeAfterProcessExit(t, false, false) })
	t.Run("complete cached range", func(t *testing.T) { rangeResumeAfterProcessExit(t, true, true) })
}

func rangeResumeAfterProcessExit(t *testing.T, publishedDigest, complete bool) {
	const largePath = "sdk/emulator/lib/new-large.dll"
	const prefix = 1 << 20
	unchanged := bigFiles(1, 4, 6<<20)
	large := bigFiles(2, 1, 9<<20)["sdk/emulator/lib/big0.dll"]
	archive := zipOf(t, 37, pkgFiles(37, merged(unchanged, map[string]string{largePath: large})), false)
	digest := ""
	if publishedDigest {
		digest = "sha256:" + hashBytes(archive)
	}
	r := writeRoot(t, 36, unchanged)
	l := layout{root: r.Dir}
	type request struct{ start, end int64 }
	var ranges []request
	var mu sync.Mutex
	var first request
	firstSent := make(chan request, 1)
	var server *httptest.Server
	server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		switch req.URL.Path {
		case "/gh":
			json.NewEncoder(w).Encode([]any{map[string]any{
				"tag_name": "v0.37.0",
				"body":     "<!-- modavd: {\"version\":\"v0.37.0\",\"min_automas\":\"5.8.0\"} -->",
				"assets": []any{map[string]any{
					"name": "ModAVD-0.37.0-win-x64.zip", "browser_download_url": server.URL + "/dl",
					"size": len(archive), "digest": digest,
				}},
			}})
		case "/dl":
			var start, end int64
			_, err := fmt.Sscanf(req.Header.Get("Range"), "bytes=%d-%d", &start, &end)
			if err != nil {
				t.Error("unexpected whole-package request")
				http.ServeContent(w, req, "pkg.zip", zipTime, bytes.NewReader(archive))
				return
			}
			mu.Lock()
			interrupt := len(ranges) == 0 && end-start+1 > rangeMaxGroup
			if interrupt {
				first = request{start, end}
			}
			if first.end != 0 && end == first.end && start >= first.start {
				ranges = append(ranges, request{start, end})
			}
			mu.Unlock()
			if interrupt {
				w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, len(archive)))
				received := int64(prefix)
				if complete {
					// Send the entire range using chunked encoding but do not
					// terminate the response before killing the test subprocess.
					received = end - start + 1
				} else {
					w.Header().Set("Content-Length", fmt.Sprint(end-start+1))
				}
				w.WriteHeader(http.StatusPartialContent)
				if _, err := w.Write(archive[start : start+received]); err != nil {
					t.Error(err)
				}
				w.(http.Flusher).Flush()
				firstSent <- request{start, end}
				<-req.Context().Done()
				return
			}
			http.ServeContent(w, req, "pkg.zip", zipTime, bytes.NewReader(archive))
		default:
			http.NotFound(w, req)
		}
	}))
	defer server.Close()

	child := func(ctx context.Context) *exec.Cmd {
		cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestRangeResumeProcessChild$", "-test.v")
		cmd.Env = append(os.Environ(), "MODAVD_RANGE_TEST_ROOT="+r.Dir, "MODAVD_RANGE_TEST_URL="+server.URL)
		return cmd
	}
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()
	cmd := child(ctx)
	var output bytes.Buffer
	cmd.Stdout, cmd.Stderr = &output, &output
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	waited := false
	defer func() {
		if !waited {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		}
	}()
	var initial request
	select {
	case initial = <-firstSent:
	case <-ctx.Done():
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		waited = true
		t.Fatalf("child did not receive a large range: %s", output.String())
	}

	// Confirm bytes actually reached the child's file before terminating that
	// exact test subprocess. Recognize both the original staging tempfile and
	// the scoped download-cache file used by the candidate.
	deadline := time.Now().Add(10 * time.Second)
	wantSize := int64(prefix)
	if complete {
		wantSize = initial.end - initial.start + 1
	}
	for {
		var sizes []int64
		for _, pattern := range []string{
			filepath.Join(l.pkg(), ".range-*"),
			filepath.Join(l.download(), "range-*", "*.part"),
		} {
			matches, err := filepath.Glob(pattern)
			if err != nil {
				t.Fatal(err)
			}
			for _, path := range matches {
				if st, err := os.Stat(path); err == nil {
					sizes = append(sizes, st.Size())
				}
			}
		}
		completePrefix := false
		for _, size := range sizes {
			if size == wantSize {
				completePrefix = true
			}
		}
		if completePrefix {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("large range prefix not on disk: %v", sizes)
		}
		time.Sleep(20 * time.Millisecond)
	}
	if err := cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	if err := cmd.Wait(); err == nil {
		t.Fatal("expected terminated subprocess")
	}
	waited = true

	if out, err := child(ctx).CombinedOutput(); err != nil {
		t.Fatalf("fresh updater subprocess: %v\n%s", err, out)
	}
	data, err := os.ReadFile(filepath.Join(l.stageEmulator(), "lib", "new-large.dll"))
	if err != nil || !bytes.Equal(data, []byte(large)) {
		t.Fatalf("staged payload differs: %v", err)
	}
	mu.Lock()
	got := append([]request(nil), ranges...)
	mu.Unlock()
	want := initial
	if publishedDigest {
		want.start += prefix
	}
	if complete {
		if len(got) != 1 || got[0] != initial {
			t.Fatalf("fully received range was fetched again: %+v", got)
		}
	} else if len(got) != 2 || got[0] != initial || got[1] != want {
		t.Fatalf("first/second large range requests %+v, want [%+v %+v]", got, initial, want)
	}
	t.Logf("first/second process, published digest=%v, persisted bytes=%d: %+v", publishedDigest, wantSize, got)

	// Installation is still the same atomic update of a synthetic root,
	// and its existing success cleanup removes the download cache.
	withSettings(t, SourceGitHub, "")
	u := New(r, logx.Nop(), Options{Source: SourceGitHub, AutoMASVersion: "5.10.0"})
	u.githubAPI = server.URL + "/gh"
	u.httpClient = &http.Client{}
	u.scan = func(bool) ([]processUse, error) { return nil, nil }
	if st, err := u.Install(t.Context()); err != nil || !st.Updated {
		t.Fatalf("install: %+v %v", st, err)
	}
	if lexists(l.download()) || read(t, r, "avd/mas_6.avd/userdata-qemu.img") != "game data" {
		t.Fatal("successful update must remove download cache and preserve instance data")
	}
}

func TestRangeCacheIdentityAndManifest(t *testing.T) {
	u := &Updater{l: layout{root: writeRoot(t, 36, nil).Dir}}
	r := &release{source: SourceGitHub, sha256: hashBytes([]byte("first release")), size: 30 << 20}
	g := rangeGroup{start: 1 << 20, length: 9 << 20}
	dir, err := u.prepareRangeCache(r, []rangeGroup{g})
	if err != nil || dir == "" {
		t.Fatal(dir, err)
	}
	f, offset, err := openRangeCache(dir, g)
	if err != nil || offset != 0 {
		t.Fatal(offset, err)
	}
	if _, err := f.Write([]byte("partial")); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	same, err := u.prepareRangeCache(r, []rangeGroup{g})
	if err != nil || same != dir {
		t.Fatal(same, err)
	}
	f, offset, err = openRangeCache(same, g)
	if err != nil || offset != 7 {
		t.Fatal(offset, err)
	}
	f.Close()
	ordinary := u.l.downloadAt("other.zip.part")
	if err := os.WriteFile(ordinary, []byte("other asset"), 0o600); err != nil {
		t.Fatal(err)
	}

	// Another published digest or archive size never inherits the prefix.
	for _, changed := range []release{
		{source: SourceGitHub, sha256: hashBytes([]byte("second release")), size: r.size},
		{source: SourceGitHub, sha256: r.sha256, size: r.size + 1},
	} {
		next, err := u.prepareRangeCache(&changed, []rangeGroup{g})
		if err != nil || next == dir || lexists(dir) {
			t.Fatal("cache identity or obsolete cleanup", next, err)
		}
		f, offset, err := openRangeCache(next, g)
		if err != nil || offset != 0 {
			t.Fatal(offset, err)
		}
		f.Close()
		dir = next
	}
	if got, err := os.ReadFile(ordinary); err != nil || string(got) != "other asset" {
		t.Fatal("range cache cleanup removed another archive", err)
	}

	// Never allow the root manifest, even a large one, or an untrusted
	// archive identity into the persistent range cache.
	manifestGroup := rangeGroup{length: g.length, members: []rangeEntry{{zipEntry: zipEntry{rel: strings.ToUpper(manifestName)}}}}
	if got, err := u.prepareRangeCache(r, []rangeGroup{manifestGroup}); got != "" || err != nil {
		t.Fatal("manifest group cannot be cached", got, err)
	}
	for _, untrusted := range []release{
		{source: SourceGitHub, size: r.size},
		{source: SourceGitHub, sha256: "bad", size: r.size},
		{source: SourceMirrorChyan, sha256: r.sha256, size: r.size},
		{source: SourceGitHub, sha256: r.sha256, size: r.size, url: "https://example.invalid/package.zip", githubRoutes: []string{"https://example.invalid/"}},
	} {
		if got, err := u.prepareRangeCache(&untrusted, []rangeGroup{g}); got != "" || err != nil {
			t.Fatal("untrusted archive cannot be cached", got, err)
		}
	}
}

func TestRangeCacheRejectsWrongHeaders(t *testing.T) {
	u := &Updater{l: layout{root: writeRoot(t, 36, nil).Dir}, Log: logx.Nop()}
	g := rangeGroup{start: 1 << 20, length: 9 << 20}
	r := &release{source: SourceGitHub, sha256: hashBytes([]byte("fixture")), size: 30 << 20}
	dir, err := u.prepareRangeCache(r, []rangeGroup{g})
	if err != nil {
		t.Fatal(err)
	}
	f, _, err := openRangeCache(dir, g)
	if err != nil {
		t.Fatal(err)
	}
	prefix := []byte("verified transport prefix")
	if _, err := f.Write(prefix); err != nil {
		t.Fatal(err)
	}
	path := f.Name()
	f.Close()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		want := fmt.Sprintf("bytes=%d-%d", g.start+int64(len(prefix)), g.start+g.length-1)
		if req.Header.Get("Range") != want {
			t.Errorf("got %q, want %q", req.Header.Get("Range"), want)
		}
		w.Header().Set("Content-Range", "bytes 0-2/3")
		w.WriteHeader(http.StatusPartialContent)
		w.Write([]byte("bad"))
	}))
	defer server.Close()
	r.url = server.URL
	var done int64
	err = u.stageRangeGroup(t.Context(), r, g, &remoteZip{}, dir, func(n int64) { done = n })
	if done != int64(len(prefix)) {
		t.Fatalf("progress %d, want only the cached prefix", done)
	}
	var unavailable *rangeUnavailable
	if !errors.As(err, &unavailable) {
		t.Fatal("bad response must be rejected", err)
	}
	got, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(got, prefix) {
		t.Fatal("bad headers wrote to cached prefix", err)
	}
}

func TestRangeCorruptCachedPrefixFallsBackSafely(t *testing.T) {
	const largePath = "sdk/emulator/lib/new-large.dll"
	withSettings(t, SourceGitHub, "")
	unchanged := bigFiles(1, 4, 6<<20)
	large := bigFiles(2, 1, 9<<20)["sdk/emulator/lib/big0.dll"]
	archive := zipOf(t, 37, pkgFiles(37, merged(unchanged, map[string]string{largePath: large})), false)
	r := writeRoot(t, 36, unchanged)
	f := newSources(t, 37, archive)
	u := f.updater(r)
	rel, err := u.githubLatest(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	plan, err := u.planRange(t.Context(), rel)
	if err != nil {
		t.Fatal(err)
	}
	groups := rangeGroups(plan.fetch)
	dir, err := u.prepareRangeCache(rel, groups)
	if err != nil {
		t.Fatal(err)
	}
	var path string
	for _, g := range groups {
		if resumableRangeGroup(g) {
			part, _, err := openRangeCache(dir, g)
			if err != nil {
				t.Fatal(err)
			}
			path = part.Name()
			if _, err := part.Write(bytes.Repeat([]byte("x"), 1<<20)); err != nil {
				t.Fatal(err)
			}
			part.Close()
			break
		}
	}
	if path == "" {
		t.Fatal("fixture did not produce a large cacheable group")
	}
	log := &dlLog{}
	f.dl = log.serve(archive, nil)
	st, err := u.Prepare(t.Context())
	if err != nil || st.Phase != phaseStaged || stagedMode(u) != "full" || log.fullGets() != 1 || lexists(dir) {
		t.Fatalf("corrupt range cache was not safely discarded: %+v %v full GETs=%d", st, err, log.fullGets())
	}
	got, err := os.ReadFile(filepath.Join(u.l.stageEmulator(), "lib", "new-large.dll"))
	if err != nil || !bytes.Equal(got, []byte(large)) {
		t.Fatal("staged payload differs", err)
	}
}
