package components

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"modavd/internal/errs"
	"modavd/internal/framegen"
	"modavd/internal/root"
	"modavd/internal/testutil"
)

func TestFrameGenResumeDiskBudget(t *testing.T) {
	for _, packed := range []bool{false, true} {
		t.Run(fmt.Sprint("packed=", packed), func(t *testing.T) {
			rt, data := frameGenResumeFixture(t, "", packed)
			var mu sync.Mutex
			var requests []string
			firstRun, cutOnce := true, false
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				path := req.URL.Path
				mu.Lock()
				requests = append(requests, path+" "+req.Header.Get("Range"))
				failing := firstRun && path == "/big"
				cut := failing && !cutOnce
				if cut {
					cutOnce = true
				}
				mu.Unlock()
				b, ok := data[path]
				if !ok || path == "/decoded" {
					http.NotFound(w, req)
					return
				}
				if failing {
					if !cut {
						w.WriteHeader(503)
						return
					}
					if packed {
						start, end := rt.Files[1].Offset, rt.Files[1].Offset+rt.Files[1].Packed-1
						if req.Header.Get("Range") != fmt.Sprintf("bytes=%d-%d", start, end) {
							t.Errorf("bad initial range: %s", req.Header.Get("Range"))
							w.WriteHeader(416)
							return
						}
						w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, len(b)))
						w.Header().Set("Content-Length", fmt.Sprint(rt.Files[1].Packed))
						w.WriteHeader(206)
						b = b[start:]
					} else {
						w.Header().Set("Content-Length", fmt.Sprint(len(b)))
					}
					_, _ = w.Write(b[:frameGenResumePrefix])
					return
				}
				http.ServeContent(w, req, "", time.Time{}, bytes.NewReader(b))
			}))
			defer srv.Close()
			rt, _ = frameGenResumeFixture(t, srv.URL, packed)
			oldOf, oldSupported, oldPlatform, oldDisk := frameGenRuntimeOf, frameGenSupported, fetchPlatform, diskFree
			defer func() {
				frameGenRuntimeOf, frameGenSupported, fetchPlatform, diskFree = oldOf, oldSupported, oldPlatform, oldDisk
			}()
			frameGenRuntimeOf = func(id string) (framegen.Runtime, bool) { return rt, id == rt.ID }
			frameGenSupported = func(string) bool { return true }
			fetchPlatform = root.WindowsPlatform()
			r, err := root.New(testutil.TempDir(t))
			if err != nil {
				t.Fatal(err)
			}
			need := rt.DownloadBytes() + 100<<20
			for _, f := range rt.Files {
				need += f.Size
			}
			available := need
			diskFree = func(string) (uint64, error) { return uint64(available), nil }
			cache := filepath.Join(r.Dir, "downloads", framegen.Dir, rt.ID)
			if err := os.MkdirAll(cache, 0o755); err != nil {
				t.Fatal(err)
			}
			pin := frameGenCachePath(cache, rt.Files[1])
			other := rt.Files[1]
			other.URL += "?other-pin"
			otherPin := frameGenCachePath(cache, other)
			transfer := rt.Files[1].Size
			if packed {
				transfer = rt.Files[1].Packed
			}
			available = need - 1
			for _, control := range []struct {
				name, path string
				make       func() error
			}{
				{"missing", "", func() error { return nil }},
				{"different source", otherPin, func() error { return os.WriteFile(otherPin, []byte("other"), 0o644) }},
				{"nonregular", pin, func() error { return os.Mkdir(pin, 0o755) }},
				{"oversized", pin, func() error { return os.WriteFile(pin, make([]byte, transfer+1), 0o644) }},
			} {
				if err := control.make(); err != nil {
					t.Fatal(err)
				}
				mu.Lock()
				requests = nil
				mu.Unlock()
				_, err := FetchFrameGen(context.Background(), r, rt.ID, Options{AcceptLicense: true})
				mu.Lock()
				got := append([]string(nil), requests...)
				mu.Unlock()
				if errs.CodeOf(err) != errs.PrecheckFailed || len(got) != 1 || got[0] != "/terms " {
					t.Fatalf("%s got budget credit: %v %q", control.name, err, got)
				}
				if control.path != "" {
					if err := os.Remove(control.path); err != nil {
						t.Fatal(err)
					}
				}
			}
			available = need
			res, err := FetchFrameGen(context.Background(), r, rt.ID, Options{AcceptLicense: true})
			if errs.CodeOf(err) != errs.ComponentsUnavailable || rt.Ready(rt.Path(r.SDK())) {
				t.Fatalf("initial interruption did not occur: %v %v", res, err)
			}
			var retained int64
			for _, f := range rt.Files {
				fi, err := os.Stat(frameGenCachePath(cache, f))
				if err != nil {
					t.Fatal(err)
				}
				retained += fi.Size()
			}
			if retained != rt.Files[0].Size+frameGenResumePrefix {
				t.Fatalf("retained %d bytes", retained)
			}
			mu.Lock()
			firstRun = false
			requests = nil
			mu.Unlock()
			// Free space really needed for rest of transfer, all unpacked output
			// and original safety margin. The completed assets already occupy disk.
			available = need - retained - 1
			_, err = FetchFrameGen(context.Background(), r, rt.ID, Options{AcceptLicense: true})
			if errs.CodeOf(err) != errs.PrecheckFailed {
				t.Fatalf("insufficient space should still reject: %v", err)
			}
			mu.Lock()
			veryLow := append([]string(nil), requests...)
			requests = nil
			mu.Unlock()
			if len(veryLow) != 1 || veryLow[0] != "/terms " {
				t.Fatalf("low-space downloaded vendor assets: %q", veryLow)
			}
			available = need - retained
			res, err = FetchFrameGen(context.Background(), r, rt.ID, Options{AcceptLicense: true})
			mu.Lock()
			retry := append([]string(nil), requests...)
			mu.Unlock()
			t.Logf("full need=%d, retained=%d, physically sufficient available=%d; retry requests=%q; outcome=%v", need, retained, available, retry, err)
			if err != nil || res == nil || !res.Runtime.Ready {
				t.Fatalf("resume incorrectly rejected despite enough remaining disk budget: %v", err)
			}
			rg := fmt.Sprintf("bytes=%d-", frameGenResumePrefix)
			if packed {
				rg = fmt.Sprintf("bytes=%d-%d", rt.Files[1].Offset+frameGenResumePrefix, rt.Files[1].Offset+rt.Files[1].Packed-1)
			}
			if len(retry) != 2 || retry[0] != "/terms " || retry[1] != "/big "+rg {
				t.Fatalf("wanted terms and exact suffix only: %q", retry)
			}
			for _, f := range rt.Files {
				if _, err := os.Stat(frameGenCachePath(cache, f)); !os.IsNotExist(err) {
					t.Fatalf("cache still present %v", err)
				}
			}
		})
	}
}
