package update

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"modavd/internal/buildinfo"
	"modavd/internal/errs"
	"modavd/internal/logx"
	"modavd/internal/root"
	"modavd/internal/testutil"
)

func TestDownloadStallRetriesAndResumes(t *testing.T) {
	var attempts atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if attempts.Add(1) == 1 {
			w.Header().Set("Content-Length", "6")
			io.WriteString(w, "abc")
			w.(http.Flusher).Flush()
			<-r.Context().Done()
			return
		}
		if r.Header.Get("Range") != "bytes=3-" {
			t.Errorf("resume %v", r.Header)
		}
		w.Header().Set("Content-Range", "bytes 3-5/6")
		w.WriteHeader(206)
		io.WriteString(w, "def")
	}))
	defer srv.Close()
	u := &Updater{l: layout{root: testutil.TempDir(t)}, Log: logx.Nop(), stallTimeout: 50 * time.Millisecond}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	path, err := u.download(ctx, &release{source: SourceGitHub, url: srv.URL, assetName: "test.zip", size: 6, sha256: hashBytes([]byte("abcdef"))})
	if err != nil || attempts.Load() != 2 {
		t.Fatalf("attempts %d: %v", attempts.Load(), err)
	}
	if b, _ := os.ReadFile(path); string(b) != "abcdef" {
		t.Fatalf("%q", b)
	}
}

type sourceTransport func(*http.Request) (*http.Response, error)

func (f sourceTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestMirrorAPIUsesSharedHeadersAndRedaction(t *testing.T) {
	secret := "a b/+?CDK"
	calls := 0
	u := &Updater{Root: &root.Root{Dir: t.TempDir()}, httpClient: &http.Client{Transport: sourceTransport(func(r *http.Request) (*http.Response, error) {
		calls++
		if r.URL.Query().Get("cdk") != secret || r.Header.Get("User-Agent") != "ModAVDManager/"+buildinfo.Version || r.Header.Get("Accept-Encoding") != "identity" {
			t.Errorf("API headers or CDK not forwarded")
		}
		return nil, errors.New("transport echoed " + secret + " a%20b%2F%2B%3FCDK at https://proxy.invalid:7890")
	})}, apiWait: func(context.Context, time.Duration) error { return nil }}
	_, err := u.mirrorLatest(context.Background(), secret, nil)
	if err == nil || err.Error() != apiConnectionMessage || calls != apiAttempts || strings.Contains(err.Error(), secret) {
		t.Fatalf("unsafe API error: %v", err)
	}
}

func TestUpdateMalformedRedirectLogs(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Location", "/invalid%zz?sig=TEST_REDIRECT")
		w.WriteHeader(http.StatusFound)
	}))
	defer srv.Close()
	var logs retryLogCapture
	u := &Updater{l: layout{root: testutil.TempDir(t)}, httpClient: srv.Client(), Log: logx.New(logs.sink)}
	r := &release{source: SourceMirrorChyan, url: srv.URL + "?key=TEST_REQUEST", assetName: "test.zip", size: 6}
	_, err := u.download(t.Context(), r)
	if errs.CodeOf(err) != errs.UpdateUnavailable {
		t.Fatal("expected update download to fail after retries")
	}
	const category = "failed to parse Location header"
	if strings.Count(logs.text(), category) != downloadAttempts || !strings.Contains(errs.OutputOf(err), category) {
		t.Error("missing redirect diagnostic in retry logs or final error")
	}
	for _, secret := range []string{srv.URL, "TEST_REQUEST", "TEST_REDIRECT", "/invalid", "sig="} {
		if strings.Contains(logs.text(), secret) || strings.Contains(errs.LogText(err), secret) {
			t.Fatal("request or redirect data reached update logs or final error")
		}
	}
}

func TestUpdateRejectsWrongContentRange(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Range", "bytes 2-5/6")
		w.WriteHeader(206)
		io.WriteString(w, "cdef")
	}))
	defer srv.Close()
	p := filepath.Join(testutil.TempDir(t), "part")
	os.WriteFile(p, []byte("abc"), 0600)
	u := &Updater{}
	_, err := u.fetch(context.Background(), &release{url: srv.URL, size: 6}, p, "test")
	b, _ := os.ReadFile(p)
	if err == nil || !strings.Contains(errs.OutputOf(err), "Content-Range") || strings.Contains(err.Error(), "Content-Range") || string(b) != "abc" {
		t.Fatalf("%q %v", b, err)
	}
}

func TestMirrorDownloadsAlwaysStartFresh(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Range") != "" {
			t.Errorf("MirrorChyan range %v", r.Header)
		}
		w.Header().Set("Content-Length", "6")
		if hits.Add(1) == 1 {
			io.WriteString(w, "abc")
			return
		}
		io.WriteString(w, "abcdef")
	}))
	defer srv.Close()
	u := &Updater{l: layout{root: testutil.TempDir(t)}, Log: logx.Nop()}
	os.MkdirAll(u.l.download(), 0700)
	os.WriteFile(u.l.downloadAt("test.zip")+".part", []byte("oldold"), 0600)
	p, err := u.download(context.Background(), &release{source: SourceMirrorChyan, url: srv.URL, assetName: "test.zip", size: 6, sha256: hashBytes([]byte("abcdef"))})
	b, _ := os.ReadFile(p)
	if err != nil || string(b) != "abcdef" || hits.Load() != 2 {
		t.Fatal(fmt.Sprint(err), string(b), hits.Load())
	}
}

func TestFullUpdatePartUsesPublishedDigest(t *testing.T) {
	for _, tc := range []struct {
		name, part, digest string
		hits               int32
	}{
		{"bad cache", "badbad", hashBytes([]byte("abcdef")), 1},
		{"complete cache", "abcdef", hashBytes([]byte("abcdef")), 0},
		{"no source digest", "badbad", "", 1},
		{"no source digest even if bytes match", "abcdef", "", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var hits atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				hits.Add(1)
				if r.Header.Get("Range") != "" {
					t.Errorf("complete part must restart: %v", r.Header)
				}
				io.WriteString(w, "abcdef")
			}))
			defer srv.Close()
			u := &Updater{l: layout{root: testutil.TempDir(t)}, Log: logx.Nop()}
			if err := os.MkdirAll(u.l.download(), 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(u.l.downloadAt("test.zip")+".part", []byte(tc.part), 0600); err != nil {
				t.Fatal(err)
			}
			path, err := u.download(context.Background(), &release{source: SourceGitHub, url: srv.URL, assetName: "test.zip", size: 6, sha256: tc.digest})
			if err != nil {
				t.Fatalf("healthy source requested %d times: %v", hits.Load(), err)
			}
			b, err := os.ReadFile(path)
			if err != nil || string(b) != "abcdef" || hits.Load() != tc.hits {
				t.Fatalf("hits=%d want=%d bytes=%q err=%v", hits.Load(), tc.hits, b, err)
			}
			if _, err := os.Stat(path + ".part"); !os.IsNotExist(err) {
				t.Fatalf("finished part still exists: %v", err)
			}
		})
	}
}

func TestCompletePartDoesNotPublishOnCancelOrVerifierError(t *testing.T) {
	for _, action := range []string{"before", "during", "verify-error"} {
		t.Run(action, func(t *testing.T) {
			var hits atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				hits.Add(1)
				io.WriteString(w, "abcdef")
			}))
			defer srv.Close()
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			u := &Updater{l: layout{root: testutil.TempDir(t)}, Log: logx.Nop()}
			final := u.l.downloadAt("test.zip")
			part := final + ".part"
			if err := os.MkdirAll(u.l.download(), 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(part, []byte("abcdef"), 0600); err != nil {
				t.Fatal(err)
			}
			if action == "before" {
				cancel()
			}
			verifyErr := errors.New("injected verification I/O failure")
			path, err := u.downloadChecked(ctx, &release{source: SourceGitHub, url: srv.URL, assetName: "test.zip", size: 6, sha256: hashBytes([]byte("abcdef"))}, func(path string) (bool, error) {
				if action == "verify-error" {
					return false, verifyErr
				}
				if action == "during" {
					cancel()
				}
				return true, nil
			})
			if path != "" || hits.Load() != 0 || (action == "verify-error" && !errors.Is(err, verifyErr)) || (action != "verify-error" && errs.CodeOf(err) != errs.Canceled) {
				t.Fatalf("path=%q hits=%d err=%v", path, hits.Load(), err)
			}
			b, err := os.ReadFile(part)
			if err != nil || string(b) != "abcdef" {
				t.Fatalf("part=%q err=%v", b, err)
			}
			if _, err := os.Stat(final); !os.IsNotExist(err) {
				t.Fatalf("must not publish: %v", err)
			}
		})
	}
}

func TestUpdateStillRejectsBadSourceDigest(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hits.Add(1); io.WriteString(w, "badbad") }))
	defer srv.Close()
	u := &Updater{l: layout{root: testutil.TempDir(t)}, Log: logx.Nop()}
	path, err := u.download(context.Background(), &release{source: SourceGitHub, url: srv.URL, assetName: "test.zip", size: 6, sha256: hashBytes([]byte("abcdef"))})
	if path != "" || errs.CodeOf(err) != errs.UpdateRejected || hits.Load() != 1 {
		t.Fatalf("path=%q hits=%d err=%v", path, hits.Load(), err)
	}
	if _, err := os.Stat(u.l.downloadAt("test.zip") + ".part"); !os.IsNotExist(err) {
		t.Fatalf("bad part remains: %v", err)
	}
}
