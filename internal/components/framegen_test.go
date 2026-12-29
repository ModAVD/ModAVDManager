package components

import (
	"bytes"
	"compress/flate"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"modavd/internal/errs"
	"modavd/internal/framegen"
	"modavd/internal/root"
	"modavd/internal/testutil"
)

func TestFetchFrameGen(t *testing.T) {
	plain, inside := bytes.Repeat([]byte("plain "), 9000), bytes.Repeat([]byte("inside "), 9000)
	var packed bytes.Buffer
	fw, _ := flate.NewWriter(&packed, 6)
	fw.Write(inside)
	fw.Close()
	archive := append(append(make([]byte, 777), packed.Bytes()...), make([]byte, 333)...)
	var fetched []string
	files := map[string][]byte{"/plain.dll": plain, "/sdk.zip": archive}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fetched = append(fetched, r.URL.Path+" "+r.Header.Get("Range"))
		http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(files[r.URL.Path]))
	}))
	defer server.Close()
	sum := func(b []byte) string { s := sha256.Sum256(b); return hex.EncodeToString(s[:]) }
	rt := framegen.Runtime{ID: framegen.DLSS, Name: "Test", Version: "1", Files: []framegen.File{
		{Name: "plain.dll", Size: int64(len(plain)), SHA256: sum(plain), URL: server.URL + "/plain.dll"},
		{Name: "inside.dll", Size: int64(len(inside)), SHA256: sum(inside), URL: server.URL + "/sdk.zip", Offset: 777, Packed: int64(packed.Len()), Total: int64(len(archive))},
	}}
	oldOf, oldSupported := frameGenRuntimeOf, frameGenSupported
	t.Cleanup(func() { frameGenRuntimeOf, frameGenSupported = oldOf, oldSupported })
	frameGenRuntimeOf = func(id string) (framegen.Runtime, bool) { return rt, id == rt.ID }
	frameGenSupported = func(string) bool { return true }

	r, err := root.New(testutil.TempDir(t))
	if err != nil {
		t.Fatal(err)
	}
	dir := rt.Path(r.SDK())
	fetch := func() (*FrameGenResult, error) { return FetchFrameGen(context.Background(), r, rt.ID, Options{}) }
	empty := func(when string) {
		t.Helper()
		if _, err := os.Stat(dir); !os.IsNotExist(err) {
			t.Fatalf("%s: something was installed: %v", when, err)
		}
		if _, err := os.Stat(filepath.Join(r.SDK(), ".staging")); !os.IsNotExist(err) {
			t.Fatalf("%s: something was left: %v", when, err)
		}
	}

	if _, err := FetchFrameGen(context.Background(), r, "nope", Options{}); errs.CodeOf(err) != errs.InvalidArgument {
		t.Fatalf("unknown runtime: %v", err)
	}
	frameGenSupported = func(string) bool { return false }
	if _, err := fetch(); errs.CodeOf(err) != errs.Unsupported || len(fetched) != 0 {
		t.Fatalf("window program without the feature: %v, %v", err, fetched)
	}
	frameGenSupported = func(string) bool { return true }

	// a file that is not the pinned one, then one that does not unpack
	good := rt.Files[1].SHA256
	rt.Files[1].SHA256 = sum(plain)
	if _, err := fetch(); errs.CodeOf(err) != errs.ComponentsRejected {
		t.Fatalf("wrong content: %v", err)
	}
	empty("wrong content")
	rt.Files[1].SHA256 = good
	rt.Files[1].Offset -= 5
	if _, err := fetch(); errs.CodeOf(err) != errs.ComponentsRejected {
		t.Fatalf("not deflated data: %v", err)
	}
	empty("not deflated data")
	rt.Files[1].Offset += 5

	res, err := fetch()
	if err != nil || res.Skipped || !res.Runtime.Ready {
		t.Fatalf("fetch: %+v, %v", res, err)
	}
	if b, err := os.ReadFile(filepath.Join(dir, "inside.dll")); err != nil || !bytes.Equal(b, inside) {
		t.Fatalf("the file from the archive: %d bytes, %v", len(b), err)
	}
	n := len(fetched)
	if res, err := fetch(); err != nil || !res.Skipped || len(fetched) != n {
		t.Fatalf("again: %+v, %v, %v", res, err, fetched[n:])
	}
	// a new version replaces it
	rt.Version = "2"
	if res, err := fetch(); err != nil || res.Skipped || !rt.Ready(dir) {
		t.Fatalf("new version: %+v, %v", res, err)
	}
}

func TestFetchFrameGenServerDown(t *testing.T) {
	server := httptest.NewServer(http.NotFoundHandler())
	defer server.Close()
	rt := framegen.Runtime{ID: framegen.FSR, Name: "Test", Version: "1", Files: []framegen.File{{Name: "a.dll", Size: 3, SHA256: "00", URL: server.URL + "/a.dll"}}}
	oldOf, oldSupported := frameGenRuntimeOf, frameGenSupported
	t.Cleanup(func() { frameGenRuntimeOf, frameGenSupported = oldOf, oldSupported })
	frameGenRuntimeOf = func(string) (framegen.Runtime, bool) { return rt, true }
	frameGenSupported = func(string) bool { return true }
	r, err := root.New(testutil.TempDir(t))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := FetchFrameGen(context.Background(), r, rt.ID, Options{}); errs.CodeOf(err) != errs.ComponentsUnavailable || errs.As(err).Advice == "" {
		t.Fatalf("not there: %v", err)
	}
}
