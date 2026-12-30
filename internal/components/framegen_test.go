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
	"strings"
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
	terms := []byte("NVIDIA \x93Agreement\x94\r\nline 2\r\n") // Windows-1252
	files := map[string][]byte{"/plain.dll": plain, "/sdk.zip": archive, "/terms.txt": terms}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fetched = append(fetched, r.URL.Path+" "+r.Header.Get("Range"))
		http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(files[r.URL.Path]))
	}))
	defer server.Close()
	sum := func(b []byte) string { s := sha256.Sum256(b); return hex.EncodeToString(s[:]) }
	rt := framegen.Runtime{ID: framegen.DLSS, Name: "Test", Version: "1", Licenses: []framegen.File{
		{Name: "terms.txt", Size: int64(len(terms)), SHA256: sum(terms), URL: server.URL + "/terms.txt"},
	}, Files: []framegen.File{
		{Name: "plain.dll", Size: int64(len(plain)), SHA256: sum(plain), URL: server.URL + "/plain.dll"},
		{Name: "inside.dll", Size: int64(len(inside)), SHA256: sum(inside), URL: server.URL + "/sdk.zip", Offset: 777, Packed: int64(packed.Len()), Total: int64(len(archive))},
	}}
	oldOf, oldSupported, oldPlatform := frameGenRuntimeOf, frameGenSupported, fetchPlatform
	t.Cleanup(func() { frameGenRuntimeOf, frameGenSupported, fetchPlatform = oldOf, oldSupported, oldPlatform })
	fetchPlatform = root.WindowsPlatform()
	frameGenRuntimeOf = func(id string) (framegen.Runtime, bool) { return rt, id == rt.ID }
	frameGenSupported = func(string) bool { return true }

	r, err := root.New(testutil.TempDir(t))
	if err != nil {
		t.Fatal(err)
	}
	dir := rt.Path(r.SDK())
	fetch := func() (*FrameGenResult, error) {
		return FetchFrameGen(context.Background(), r, rt.ID, Options{AcceptLicense: true})
	}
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

	if _, err := FetchFrameGen(context.Background(), r, rt.ID, Options{JSON: true, Input: strings.NewReader("y\n")}); errs.CodeOf(err) != errs.Usage || len(fetched) != 0 {
		t.Fatalf("json without --accept-license: %v, %v", err, fetched)
	}
	empty("json")

	// the terms come first: without a yes nothing else is asked for
	want := "NVIDIA “Agreement”\nline 2"
	if text, err := FrameGenLicense(context.Background(), rt.ID); err != nil || text != want {
		t.Fatalf("terms: %q, %v", text, err)
	}
	for _, c := range []struct {
		name string
		o    Options
		code string
	}{
		{"no answer possible", Options{}, errs.Usage},
		{"no", Options{Input: strings.NewReader("n\n")}, errs.LicenseDeclined},
		{"nothing typed", Options{Input: strings.NewReader("")}, errs.LicenseDeclined},
		{"other terms", Options{AcceptLicense: true, LicenseSHA256: LicenseSHA256("other")}, errs.ComponentsRejected},
	} {
		fetched = nil
		if _, err := FetchFrameGen(context.Background(), r, rt.ID, c.o); errs.CodeOf(err) != c.code || len(fetched) != 1 || !strings.HasPrefix(fetched[0], "/terms.txt") {
			t.Fatalf("%s: %v, %v", c.name, err, fetched)
		}
		empty(c.name)
	}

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

	var shown strings.Builder
	res, err := FetchFrameGen(context.Background(), r, rt.ID, Options{Input: strings.NewReader("y\n"), Notice: func(s string) { shown.WriteString(s) }})
	if !strings.Contains(shown.String(), want) {
		t.Fatalf("shown: %q", shown.String())
	}
	if err != nil || res.Skipped || !res.Runtime.Ready {
		t.Fatalf("fetch: %+v, %v", res, err)
	}
	if b, err := os.ReadFile(filepath.Join(dir, "inside.dll")); err != nil || !bytes.Equal(b, inside) {
		t.Fatalf("the file from the archive: %d bytes, %v", len(b), err)
	}
	if b, err := os.ReadFile(filepath.Join(dir, "terms.txt")); err != nil || !bytes.Equal(b, terms) {
		t.Fatalf("the terms are kept with the files: %q, %v", b, err)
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
	if err := RemoveFrameGen(r, "nope"); errs.CodeOf(err) != errs.InvalidArgument {
		t.Fatalf("remove an unknown runtime: %v", err)
	}
}

// TestFrameGenGate: where frame_generation is false nothing is downloaded, removed or written, and the message does not
// ask for an update that would not help.
func TestFrameGenGate(t *testing.T) {
	old := fetchPlatform
	t.Cleanup(func() { fetchPlatform = old })
	r, err := root.New(testutil.TempDir(t))
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range []root.Platform{root.LinuxPlatform(), root.DarwinPlatform()} {
		fetchPlatform = p
		_, fetchErr := FetchFrameGen(context.Background(), r, framegen.FSR, Options{AcceptLicense: true})
		_, licenseErr := FrameGenLicense(context.Background(), framegen.FSR)
		for what, err := range map[string]error{"fetch": fetchErr, "license": licenseErr, "remove": RemoveFrameGen(r, framegen.FSR)} {
			if errs.CodeOf(err) != errs.Unsupported || strings.Contains(err.Error(), "更新 ModAVD") {
				t.Errorf("%s %s: %v", p.MirrorOS, what, err)
			}
		}
	}
	if entries, err := os.ReadDir(r.Dir); err != nil || len(entries) != 0 {
		t.Fatalf("wrote %v (%v)", entries, err)
	}
	fetchPlatform = root.WindowsPlatform()
	if err := RemoveFrameGen(nil, framegen.FSR); errs.CodeOf(err) != errs.NotFound {
		t.Fatalf("Windows: %v", err)
	}
}

func TestFetchFrameGenServerDown(t *testing.T) {
	server := httptest.NewServer(http.NotFoundHandler())
	defer server.Close()
	rt := framegen.Runtime{ID: framegen.FSR, Name: "Test", Version: "1", Files: []framegen.File{{Name: "a.dll", Size: 3, SHA256: "00", URL: server.URL + "/a.dll"}}}
	oldOf, oldSupported, oldPlatform := frameGenRuntimeOf, frameGenSupported, fetchPlatform
	t.Cleanup(func() { frameGenRuntimeOf, frameGenSupported, fetchPlatform = oldOf, oldSupported, oldPlatform })
	fetchPlatform = root.WindowsPlatform()
	frameGenRuntimeOf = func(string) (framegen.Runtime, bool) { return rt, true }
	frameGenSupported = func(string) bool { return true }
	r, err := root.New(testutil.TempDir(t))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := FetchFrameGen(context.Background(), r, rt.ID, Options{AcceptLicense: true}); errs.CodeOf(err) != errs.ComponentsUnavailable || errs.As(err).Advice == "" {
		t.Fatalf("not there: %v", err)
	}
}
