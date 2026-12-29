//go:build windows

package components

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"modavd/internal/download"
	"modavd/internal/errs"
	"modavd/internal/kernelsu"
	"modavd/internal/root"
	"modavd/internal/testutil"
)

func kernelSUResumeFixture(t *testing.T) (kernelsu.Profile, map[string][]byte) {
	t.Helper()
	profile, data := withKernelSUTestProfile(t)
	data["KernelSU.apk"] = bytes.Repeat([]byte("synthetic apk fixture"), 32768)
	for i := range profile.Files {
		f := &profile.Files[i]
		f.DownloadURL = "https://github.com/example/project/releases/download/test/" + f.Name
		f.Size = int64(len(data[f.Name]))
		f.SHA256 = ksuTestHash(string(data[f.Name]))
	}
	kernelSUProfile = func() kernelsu.Profile { return profile }
	return profile, data
}

func TestFetchKernelSUResumeChild(t *testing.T) {
	if os.Getenv("MODAVD_TEST_KSU_RESUME") == "" {
		t.Skip("subprocess fixture")
	}
	_, data := kernelSUResumeFixture(t)
	r, err := root.New(os.Getenv("MODAVD_TEST_KSU_ROOT"))
	if err != nil {
		t.Fatal(err)
	}
	old := kernelSUDownloadFile
	t.Cleanup(func() { kernelSUDownloadFile = old })
	kernelSUDownloadFile = func(ctx context.Context, client *download.Client, opts download.FileOptions) error {
		// Substitute only the fixture endpoint; use the real shared download implementation.
		opts.URL = os.Getenv("MODAVD_TEST_KSU_RESUME") + "/" + filepath.Base(opts.Path)
		client.HTTP = &http.Client{Transport: &http.Transport{DisableCompression: true}}
		return client.File(ctx, opts)
	}
	got, err := FetchKernelSU(context.Background(), r, Options{})
	if phase := os.Getenv("MODAVD_TEST_KSU_FAIL"); phase != "0" {
		want := errs.ComponentsUnavailable
		if phase == "2" {
			want = errs.ComponentsRejected
		}
		if errs.CodeOf(err) != want || KernelSUState(r).Ready {
			t.Fatalf("expected failed fetch %s: result=%+v err=%v ready=%v", phase, got, err, KernelSUState(r).Ready)
		}
		return
	}
	if err != nil || got == nil || !got.Status.Ready || got.Status.LKMVerification != KernelSUVerifiedOfficial {
		t.Fatalf("completed fetch: result=%+v err=%v", got, err)
	}
	for name, want := range data {
		actual, err := os.ReadFile(filepath.Join(got.Status.Dir, name))
		if err != nil || !bytes.Equal(actual, want) {
			t.Fatalf("installed %s differs: %v", name, err)
		}
	}
}

func TestFetchKernelSUResumesAcrossProcesses(t *testing.T) {
	t.Run("valid prefix", func(t *testing.T) { fetchKernelSUAcrossProcesses(t, false) })
	t.Run("corrupt prefix", func(t *testing.T) { fetchKernelSUAcrossProcesses(t, true) })
}

func fetchKernelSUAcrossProcesses(t *testing.T, corrupt bool) {
	profile, data := kernelSUResumeFixture(t)
	dir := testutil.TempDir(t)
	bin := filepath.Join(dir, "sdk", "emulator", root.CurrentPlatform().Emulator)
	if err := os.MkdirAll(filepath.Dir(bin), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(bin, []byte("synthetic emulator marker"), 0644); err != nil {
		t.Fatal(err)
	}
	// A cache for another pinned revision of the same filename, and an unrelated
	// user file, must not affect this download or be removed after install.
	cacheDir := filepath.Join(dir, "downloads", "kernelsu")
	oldPin := profile.Files[3]
	oldPin.SHA256 = ksuTestHash("another pinned release")
	oldPath := filepath.Join(cacheDir, oldPin.SHA256, oldPin.Name)
	if err := os.MkdirAll(filepath.Dir(oldPath), 0755); err != nil {
		t.Fatal(err)
	}
	for path, b := range map[string][]byte{oldPath: []byte("other release"), filepath.Join(cacheDir, "unrelated.txt"): []byte("keep")} {
		if err := os.WriteFile(path, b, 0644); err != nil {
			t.Fatal(err)
		}
	}
	const prefix = 131072
	var mu sync.Mutex
	var requests []string
	interrupted := false
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		name := strings.TrimPrefix(r.URL.Path, "/")
		b, ok := data[name]
		if !ok {
			http.Error(w, "unknown fixture", 404)
			return
		}
		mu.Lock()
		requests = append(requests, name+" "+r.Header.Get("Range"))
		cut := name == "KernelSU.apk" && !interrupted
		if cut {
			interrupted = true
		}
		mu.Unlock()
		offset := 0
		if value := r.Header.Get("Range"); value != "" {
			var err error
			offset, err = strconv.Atoi(strings.TrimSuffix(strings.TrimPrefix(value, "bytes="), "-"))
			if err != nil || offset < 1 || offset >= len(b) {
				http.Error(w, "bad range", 416)
				return
			}
			w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", offset, len(b)-1, len(b)))
		}
		w.Header().Set("Content-Length", strconv.Itoa(len(b)-offset))
		if offset > 0 {
			w.WriteHeader(http.StatusPartialContent)
		}
		if cut {
			chunk := append([]byte(nil), b[:prefix]...)
			if corrupt {
				chunk[0] ^= 1
			}
			_, _ = w.Write(chunk) // net/http closes incomplete response
			return
		}
		_, _ = w.Write(b[offset:])
	}))
	defer server.Close()
	child := func(fail string) {
		t.Helper()
		cmd := exec.Command(os.Args[0], "-test.run=^TestFetchKernelSUResumeChild$", "-test.v")
		cmd.Env = append(os.Environ(),
			"MODAVD_TEST_KSU_RESUME="+server.URL,
			"MODAVD_TEST_KSU_ROOT="+dir,
			"MODAVD_TEST_KSU_FAIL="+fail)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("child %s: %v\n%s", fail, err, out)
		} else {
			t.Logf("child %s: %s", fail, out)
		}
	}
	child("1")
	if corrupt {
		child("2") // full-file pin rejects the resumed corrupt prefix
		f := profile.Files[3]
		if _, err := os.Stat(filepath.Join(cacheDir, f.SHA256, f.Name)); !os.IsNotExist(err) {
			t.Fatalf("rejected content is retained: %v", err)
		}
	}
	child("0")
	var want []string
	for _, f := range profile.Files[:4] {
		want = append(want, f.Name+" ")
	}
	want = append(want, "KernelSU.apk bytes=131072-")
	if corrupt {
		want = append(want, "KernelSU.apk ") // retry only the discarded invalid file
	}
	want = append(want, profile.Files[4].Name+" ")
	mu.Lock()
	defer mu.Unlock()
	if !reflect.DeepEqual(requests, want) {
		t.Fatalf("download requests after restart = %q; want %q", requests, want)
	}
	t.Logf("two process transfer requests: %q", requests)
	for _, f := range profile.Files {
		path := filepath.Join(cacheDir, f.SHA256, f.Name)
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatalf("completed cache file not removed: %s, %v", path, err)
		}
	}
	for path, want := range map[string]string{oldPath: "other release", filepath.Join(cacheDir, "unrelated.txt"): "keep"} {
		got, err := os.ReadFile(path)
		if err != nil || string(got) != want {
			t.Fatalf("unrelated data changed: %s: %q %v", path, got, err)
		}
	}
}

func TestFetchKernelSUCacheLock(t *testing.T) {
	_, data := kernelSUResumeFixture(t)
	dir := testutil.TempDir(t)
	bin := filepath.Join(dir, "sdk", "emulator", root.CurrentPlatform().Emulator)
	if err := os.MkdirAll(filepath.Dir(bin), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(bin, []byte("synthetic emulator marker"), 0644); err != nil {
		t.Fatal(err)
	}
	r, err := root.New(dir)
	if err != nil {
		t.Fatal(err)
	}
	entered, release := make(chan struct{}), make(chan struct{})
	var firstRequest atomic.Bool
	var releaseOnce sync.Once
	defer releaseOnce.Do(func() { close(release) })
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		name := strings.TrimPrefix(req.URL.Path, "/")
		b := data[name]
		if firstRequest.CompareAndSwap(false, true) {
			close(entered)
			select {
			case <-release:
			case <-req.Context().Done():
				return
			}
		}
		w.Header().Set("Content-Length", strconv.Itoa(len(b)))
		_, _ = w.Write(b)
	}))
	defer server.Close()
	old := kernelSUDownloadFile
	t.Cleanup(func() { kernelSUDownloadFile = old })
	kernelSUDownloadFile = func(ctx context.Context, client *download.Client, opts download.FileOptions) error {
		opts.URL = server.URL + "/" + filepath.Base(opts.Path)
		client.HTTP = &http.Client{Transport: &http.Transport{DisableCompression: true}}
		return client.File(ctx, opts)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	first := make(chan error, 1)
	go func() {
		got, err := FetchKernelSU(ctx, r, Options{})
		if err == nil && (got == nil || !got.Status.Ready) {
			err = fmt.Errorf("first install not ready: %+v", got)
		}
		first <- err
	}()
	select {
	case <-entered:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	_, blocked := FetchKernelSU(ctx, r, Options{})
	otherDir := testutil.TempDir(t)
	otherBin := filepath.Join(otherDir, "sdk", "emulator", root.CurrentPlatform().Emulator)
	if err := os.MkdirAll(filepath.Dir(otherBin), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(otherBin, []byte("synthetic emulator marker"), 0644); err != nil {
		t.Fatal(err)
	}
	otherRoot, err := root.New(otherDir)
	if err != nil {
		t.Fatal(err)
	}
	other, otherErr := FetchKernelSU(ctx, otherRoot, Options{})
	releaseOnce.Do(func() { close(release) })
	if otherErr != nil || other == nil || !other.Status.Ready {
		t.Fatalf("unrelated root was blocked: %+v %v", other, otherErr)
	}
	if err := <-first; err != nil {
		t.Fatal(err)
	}
	if errs.CodeOf(blocked) != errs.Busy {
		t.Fatalf("a concurrent component fetch was not excluded: %v", blocked)
	}
}

func TestFetchKernelSUCancelAndInstallRetry(t *testing.T) {
	profile, data := kernelSUResumeFixture(t)
	dir := testutil.TempDir(t)
	bin := filepath.Join(dir, "sdk", "emulator", root.CurrentPlatform().Emulator)
	if err := os.MkdirAll(filepath.Dir(bin), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(bin, []byte("synthetic emulator marker"), 0644); err != nil {
		t.Fatal(err)
	}
	r, err := root.New(dir)
	if err != nil {
		t.Fatal(err)
	}
	const chunkSize = 131072
	var requestsMu sync.Mutex
	var requests []string
	var firstAPK atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		name := strings.TrimPrefix(req.URL.Path, "/")
		b := data[name]
		offset := 0
		header := req.Header.Get("Range")
		if header != "" {
			var err error
			offset, err = strconv.Atoi(strings.TrimSuffix(strings.TrimPrefix(header, "bytes="), "-"))
			if err != nil || offset < 1 || offset >= len(b) {
				http.Error(w, "bad range", 416)
				return
			}
			w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", offset, len(b)-1, len(b)))
		}
		requestsMu.Lock()
		requests = append(requests, name+" "+header)
		requestsMu.Unlock()
		w.Header().Set("Content-Length", strconv.Itoa(len(b)-offset))
		if offset > 0 {
			w.WriteHeader(http.StatusPartialContent)
		}
		if name == "KernelSU.apk" && firstAPK.CompareAndSwap(false, true) {
			_, _ = w.Write(b[:chunkSize])
			w.(http.Flusher).Flush()
			<-req.Context().Done()
			return
		}
		_, _ = w.Write(b[offset:])
	}))
	defer server.Close()
	old := kernelSUDownloadFile
	t.Cleanup(func() { kernelSUDownloadFile = old })
	kernelSUDownloadFile = func(ctx context.Context, client *download.Client, opts download.FileOptions) error {
		opts.URL = server.URL + "/" + filepath.Base(opts.Path)
		client.HTTP = &http.Client{Transport: &http.Transport{DisableCompression: true}}
		return client.File(ctx, opts)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	_, err = FetchKernelSU(ctx, r, Options{Progress: func(p Progress) {
		if p.Name == "KernelSU.apk" && p.Stage == "downloading" && p.Done > 0 {
			cancel()
		}
	}})
	if errs.CodeOf(err) != errs.Canceled || KernelSUState(r).Ready {
		t.Fatalf("expected canceled download: %v", err)
	}
	cacheDir := filepath.Join(dir, "downloads", "kernelsu")
	apk := profile.Files[3]
	path := filepath.Join(cacheDir, apk.SHA256, apk.Name)
	info, err := os.Stat(path)
	if err != nil || info.Size() <= 0 || info.Size() > chunkSize {
		t.Fatalf("cancel did not retain a bounded prefix: %+v %v", info, err)
	}
	offset := info.Size()
	// The second run can finish downloads, but the actual installation precheck
	// fails due to the existing test-only low disk space setting.
	var noSpace int64
	_, err = FetchKernelSU(context.Background(), r, Options{TestFreeSpaceMB: &noSpace})
	if errs.CodeOf(err) != errs.PrecheckFailed || KernelSUState(r).Ready {
		t.Fatalf("expected failed installation precheck: %v", err)
	}
	for _, f := range profile.Files {
		got, err := os.ReadFile(filepath.Join(cacheDir, f.SHA256, f.Name))
		if err != nil || !bytes.Equal(got, data[f.Name]) {
			t.Fatalf("valid cached %s not retained after install failure: %v", f.Name, err)
		}
	}
	got, err := FetchKernelSU(context.Background(), r, Options{})
	if err != nil || got == nil || !got.Status.Ready {
		t.Fatalf("retry install from complete checked files: %+v %v", got, err)
	}
	skipped, err := FetchKernelSU(context.Background(), r, Options{})
	if err != nil || skipped == nil || !skipped.Skipped {
		t.Fatalf("official ready is no-op: %+v %v", skipped, err)
	}
	var want []string
	for _, f := range profile.Files[:4] {
		want = append(want, f.Name+" ")
	}
	want = append(want, fmt.Sprintf("KernelSU.apk bytes=%d-", offset), profile.Files[4].Name+" ")
	requestsMu.Lock()
	matches := reflect.DeepEqual(requests, want)
	observed := append([]string(nil), requests...)
	requestsMu.Unlock()
	if !matches {
		t.Fatalf("cancel, install failure/retry and ready request trace: %q want %q", observed, want)
	}
	t.Logf("cancel/resume, failed install, cached retry, ready skip: %q", observed)
	// A damaged installation still does the original full validated repair.
	if err := os.WriteFile(filepath.Join(got.Status.Dir, "ksud"), []byte("corrupt installed payload"), 0644); err != nil {
		t.Fatal(err)
	}
	repaired, err := FetchKernelSU(context.Background(), r, Options{})
	if err != nil || repaired == nil || !repaired.Status.Ready || repaired.Status.Source != KernelSUFromDownload {
		t.Fatalf("reinstall damaged component: %+v %v", repaired, err)
	}
	for _, f := range profile.Files {
		want = append(want, f.Name+" ")
	}
	requestsMu.Lock()
	defer requestsMu.Unlock()
	if !reflect.DeepEqual(requests, want) {
		t.Fatalf("repair request trace: %q want %q", requests, want)
	}
}
