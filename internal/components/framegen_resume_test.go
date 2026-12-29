package components

import (
	"bytes"
	"compress/flate"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"modavd/internal/errs"
	"modavd/internal/framegen"
	"modavd/internal/root"
	"modavd/internal/testutil"
)

const frameGenResumePrefix = 128 << 10

func frameGenResumeFixture(t *testing.T, url string, packed bool) (framegen.Runtime, map[string][]byte) {
	t.Helper()
	terms := []byte("synthetic fixture terms only\n")
	plain := bytes.Repeat([]byte("fixture-first-dll\n"), 16384)
	big := bytes.Repeat([]byte("synthetic-large-dll\n"), 131072)
	hash := func(data []byte) string { s := sha256.Sum256(data); return hex.EncodeToString(s[:]) }
	rt := framegen.Runtime{ID: framegen.DLSS, Name: "Fixture", Version: "resume-test",
		Licenses: []framegen.File{{Name: "terms.txt", Size: int64(len(terms)), SHA256: hash(terms), URL: url + "/terms"}},
		Files: []framegen.File{
			{Name: "first.dll", Size: int64(len(plain)), SHA256: hash(plain), URL: url + "/first"},
			{Name: "big.dll", Size: int64(len(big)), SHA256: hash(big), URL: url + "/big"},
		},
	}
	raw := big
	if packed {
		var b bytes.Buffer
		w, err := flate.NewWriter(&b, flate.NoCompression)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write(big); err != nil {
			t.Fatal(err)
		}
		if err := w.Close(); err != nil {
			t.Fatal(err)
		}
		raw = append(append(make([]byte, 777), b.Bytes()...), make([]byte, 333)...)
		rt.Files[1].Offset, rt.Files[1].Packed, rt.Files[1].Total = 777, int64(b.Len()), int64(len(raw))
	}
	return rt, map[string][]byte{"/terms": terms, "/first": plain, "/big": raw, "/decoded": big}
}

func TestFetchFrameGenResumeChild(t *testing.T) {
	url := os.Getenv("MODAVD_TEST_FRAMEGEN_URL")
	if url == "" {
		t.Skip("subprocess fixture")
	}
	rt, data := frameGenResumeFixture(t, url, os.Getenv("MODAVD_TEST_FRAMEGEN_PACKED") == "1")
	oldOf, oldSupported, oldPlatform := frameGenRuntimeOf, frameGenSupported, fetchPlatform
	t.Cleanup(func() { frameGenRuntimeOf, frameGenSupported, fetchPlatform = oldOf, oldSupported, oldPlatform })
	frameGenRuntimeOf = func(id string) (framegen.Runtime, bool) { return rt, id == rt.ID }
	frameGenSupported = func(string) bool { return true }
	fetchPlatform = root.WindowsPlatform()
	r, err := root.New(os.Getenv("MODAVD_TEST_FRAMEGEN_ROOT"))
	if err != nil {
		t.Fatal(err)
	}
	res, err := FetchFrameGen(context.Background(), r, rt.ID, Options{AcceptLicense: true})
	switch os.Getenv("MODAVD_TEST_FRAMEGEN_FAIL") {
	case "1":
		if errs.CodeOf(err) != errs.ComponentsUnavailable || rt.Ready(rt.Path(r.SDK())) {
			t.Fatalf("expected interrupted fixture: %v %v", res, err)
		}
		return
	case "2":
		if errs.CodeOf(err) != errs.ComponentsRejected || rt.Ready(rt.Path(r.SDK())) {
			t.Fatalf("expected corrupt prefix rejection: %v %v", res, err)
		}
		return
	case "3":
		if errs.CodeOf(err) != errs.Internal || rt.Ready(rt.Path(r.SDK())) {
			t.Fatalf("expected install failure: %v %v", res, err)
		}
		return
	}
	if err != nil || res == nil || res.Skipped || !res.Runtime.Ready {
		t.Fatalf("fetch: %v %v", res, err)
	}
	for name, want := range map[string][]byte{"first.dll": data["/first"], "big.dll": data["/decoded"], "terms.txt": data["/terms"]} {
		got, err := os.ReadFile(filepath.Join(rt.Path(r.SDK()), name))
		if err != nil || !bytes.Equal(got, want) {
			t.Fatalf("wrong installed %s: %v", name, err)
		}
	}
}

func TestFetchFrameGenResumesAcrossProcesses(t *testing.T) {
	for _, packed := range []bool{false, true} {
		for _, corrupt := range []bool{false, true} {
			t.Run(fmt.Sprintf("packed=%v/corrupt=%v", packed, corrupt), func(t *testing.T) {
				rt, data := frameGenResumeFixture(t, "", packed)
				var mu sync.Mutex
				var requests []string
				failing, cutOnce := true, false
				var bytesServed int64
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					path, rg := r.URL.Path, r.Header.Get("Range")
					mu.Lock()
					requests = append(requests, path+" "+rg)
					fail := failing && path == "/big"
					cut := fail && !cutOnce
					if cut {
						cutOnce = true
					}
					mu.Unlock()
					b, ok := data[path]
					if !ok || path == "/decoded" {
						http.NotFound(w, r)
						return
					}
					if fail {
						if !cut {
							w.WriteHeader(http.StatusServiceUnavailable)
							return
						}
						if packed {
							start, end := rt.Files[1].Offset, rt.Files[1].Offset+rt.Files[1].Packed-1
							if rg != fmt.Sprintf("bytes=%d-%d", start, end) {
								t.Errorf("unexpected initial range %q", rg)
								w.WriteHeader(416)
								return
							}
							w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, len(b)))
							w.Header().Set("Content-Length", fmt.Sprint(rt.Files[1].Packed))
							w.WriteHeader(206)
							b = b[start:]
						} else {
							if rg != "" {
								t.Errorf("unexpected initial range %q", rg)
								w.WriteHeader(416)
								return
							}
							w.Header().Set("Content-Length", fmt.Sprint(len(b)))
						}
						n, _ := w.Write(b[:frameGenResumePrefix])
						mu.Lock()
						bytesServed += int64(n)
						mu.Unlock()
						return
					}
					http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(b))
				}))
				defer srv.Close()
				dir := testutil.TempDir(t)
				rt, _ = frameGenResumeFixture(t, srv.URL, packed)
				cache := filepath.Join(dir, "downloads", framegen.Dir, rt.ID)
				firstPin := frameGenCachePath(cache, rt.Files[0])
				largePin := frameGenCachePath(cache, rt.Files[1])
				other := rt.Files[1]
				other.URL += "?different-source"
				otherPin := frameGenCachePath(cache, other)
				if otherPin == largePin {
					t.Fatal("other source reuses the prefix")
				}
				if err := os.MkdirAll(cache, 0o755); err != nil {
					t.Fatal(err)
				}
				for _, p := range []string{otherPin, filepath.Join(cache, "unrelated.txt")} {
					if err := os.WriteFile(p, []byte("keep"), 0o644); err != nil {
						t.Fatal(err)
					}
				}
				pack := "0"
				if packed {
					pack = "1"
				}
				child := func(fail string) {
					t.Helper()
					cmd := exec.Command(os.Args[0], "-test.run=^TestFetchFrameGenResumeChild$", "-test.v")
					cmd.Env = append(os.Environ(), "MODAVD_TEST_FRAMEGEN_URL="+srv.URL, "MODAVD_TEST_FRAMEGEN_ROOT="+dir, "MODAVD_TEST_FRAMEGEN_PACKED="+pack, "MODAVD_TEST_FRAMEGEN_FAIL="+fail)
					if out, err := cmd.CombinedOutput(); err != nil {
						t.Fatalf("child %s: %v\n%s", fail, err, out)
					}
				}
				child("1")
				if b, err := os.ReadFile(firstPin); err != nil || !bytes.Equal(b, data["/first"]) {
					t.Fatalf("completed first asset not retained: %d bytes %v", len(b), err)
				}
				b, err := os.ReadFile(largePin)
				start := rt.Files[1].Offset
				if err != nil || !bytes.Equal(b, data["/big"][start:start+frameGenResumePrefix]) {
					t.Fatalf("partial asset not retained: %d bytes %v", len(b), err)
				}
				if corrupt {
					b[0] ^= 0xff
					if err := os.WriteFile(largePin, b, 0o644); err != nil {
						t.Fatal(err)
					}
				}
				mu.Lock()
				first := append([]string(nil), requests...)
				n := bytesServed
				requests = nil
				failing = false
				mu.Unlock()
				if n != frameGenResumePrefix {
					t.Fatalf("provided prefix=%d", n)
				}
				// One real local install failure: leave a file in place of
				// sdk/framegen. Both pinned transfers must survive it.
				blocker := filepath.Join(dir, "sdk", framegen.Dir)
				installFailure := !packed && !corrupt
				if corrupt {
					child("2")
				} else if installFailure {
					if err := os.WriteFile(blocker, []byte("fixture install path blocked"), 0o644); err != nil {
						t.Fatal(err)
					}
					child("3")
				} else {
					child("0")
				}
				mu.Lock()
				second := append([]string(nil), requests...)
				requests = nil
				mu.Unlock()
				t.Logf("first process %q; second process %q; interrupted prefix %dB", first, second, n)
				rg := fmt.Sprintf("bytes=%d-", frameGenResumePrefix)
				if packed {
					rg = fmt.Sprintf("bytes=%d-%d", rt.Files[1].Offset+frameGenResumePrefix, rt.Files[1].Offset+rt.Files[1].Packed-1)
				}
				if len(second) != 2 || second[0] != "/terms " || second[1] != "/big "+rg {
					t.Fatalf("expected current license and exact suffix only; actual %q; first process %q", second, first)
				}
				if corrupt {
					if _, err := os.Stat(largePin); !os.IsNotExist(err) {
						t.Fatalf("rejected prefix retained: %v", err)
					}
					if _, err := os.Stat(firstPin); err != nil {
						t.Fatalf("completed good asset lost: %v", err)
					}
					child("0")
					mu.Lock()
					third := append([]string(nil), requests...)
					mu.Unlock()
					want := ""
					if packed {
						want = fmt.Sprintf("bytes=%d-%d", rt.Files[1].Offset, rt.Files[1].Offset+rt.Files[1].Packed-1)
					}
					if len(third) != 2 || third[0] != "/terms " || third[1] != "/big "+want {
						t.Fatalf("retry after bad pin: %q", third)
					}
					t.Logf("corrupt prefix rejected, next process fetched %q", third)
				}
				if installFailure {
					if b, err := os.ReadFile(largePin); err != nil || !bytes.Equal(b, data["/big"]) {
						t.Fatalf("verified download lost after install failure: %d %v", len(b), err)
					}
					if err := os.Remove(blocker); err != nil {
						t.Fatal(err)
					}
					child("0")
					mu.Lock()
					third := append([]string(nil), requests...)
					mu.Unlock()
					if len(third) != 1 || third[0] != "/terms " {
						t.Fatalf("retry after install failure downloaded again: %q", third)
					}
					t.Log("install failure retained both verified assets; retry only asks for terms")
				}
				for _, path := range []string{largePin, firstPin} {
					if _, err := os.Stat(path); !os.IsNotExist(err) {
						t.Fatalf("installed cache left: %v", err)
					}
				}
				for _, path := range []string{otherPin, filepath.Join(cache, "unrelated.txt")} {
					if b, err := os.ReadFile(path); err != nil || string(b) != "keep" {
						t.Fatalf("other cache changed: %v", err)
					}
				}
				if _, err := os.Stat(filepath.Join(dir, "sdk", ".staging")); !os.IsNotExist(err) {
					t.Fatalf("staging left: %v", err)
				}

			})
		}
	}
}

// A refused range must not change the saved bytes. After an actual cancellation,
// the next request should start from the new prefix, and still verify the output.
func TestFrameGenCachedRangeCancelAndBadResponse(t *testing.T) {
	for _, packed := range []bool{false, true} {
		t.Run(fmt.Sprintf("packed=%v", packed), func(t *testing.T) {
			rt, data := frameGenResumeFixture(t, "", packed)
			f := rt.Files[1]
			var mode atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				b := data["/big"]
				start := int64(0)
				if n, _ := fmt.Sscanf(r.Header.Get("Range"), "bytes=%d-", &start); n != 1 {
					t.Errorf("resume request %q", r.Header.Get("Range"))
					w.WriteHeader(416)
					return
				}
				end := int64(len(b) - 1)
				if packed {
					end = f.Offset + f.Packed - 1
				}
				switch mode.Load() {
				case 1: // invalid range headers
					w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start+1, end, len(b)))
					w.WriteHeader(206)
				case 2: // valid range, then cancellation after actual bytes
					w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, len(b)))
					w.Header().Set("Content-Length", fmt.Sprint(end-start+1))
					w.WriteHeader(206)
					_, _ = w.Write(b[start : start+64<<10])
					w.(http.Flusher).Flush()
					select {
					case <-r.Context().Done():
					case <-time.After(5 * time.Second):
						t.Error("fixture cancellation did not close HTTP")
					}
				default:
					http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(b))
				}
			}))
			defer srv.Close()
			f.URL = srv.URL + "/big"
			dir := testutil.TempDir(t)
			out := filepath.Join(dir, "out")
			if err := os.Mkdir(out, 0o755); err != nil {
				t.Fatal(err)
			}
			cache := frameGenCachePath(dir, f)
			expected := data["/big"][f.Offset:]
			if packed {
				expected = expected[:f.Packed]
			}
			if err := os.WriteFile(cache, expected[:frameGenResumePrefix], 0o644); err != nil {
				t.Fatal(err)
			}
			fetcher := &fetcher{}
			mode.Store(1)
			if err := fetcher.frameGenFile(context.Background(), f, out, cache, func(int64, int64) {}); err == nil {
				t.Fatal("bad range accepted")
			}
			if b, err := os.ReadFile(cache); err != nil || !bytes.Equal(b, expected[:frameGenResumePrefix]) {
				t.Fatalf("bad response changed prefix: %d %v", len(b), err)
			}
			mode.Store(2)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			err := fetcher.frameGenFile(ctx, f, out, cache, func(n, _ int64) {
				if n > frameGenResumePrefix {
					cancel()
				}
			})
			if ctx.Err() == nil || err == nil {
				t.Fatalf("expected cancellation: %v", err)
			}
			b, err := os.ReadFile(cache)
			if err != nil || len(b) <= frameGenResumePrefix || len(b) >= len(expected) || !bytes.Equal(b, expected[:len(b)]) {
				t.Fatalf("canceled prefix invalid: %d %v", len(b), err)
			}
			t.Logf("canceled prefix retained %d bytes after starting at %d", len(b), frameGenResumePrefix)
			mode.Store(3)
			if err := fetcher.frameGenFile(context.Background(), f, out, cache, func(int64, int64) {}); err != nil {
				t.Fatal(err)
			}
			if b, err := os.ReadFile(filepath.Join(out, f.Name)); err != nil || !bytes.Equal(b, data["/decoded"]) {
				t.Fatalf("resumed %d bytes: %v", len(b), err)
			}
		})
	}
}
