//go:build windows

package ui

import (
	"bytes"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"modavd/internal/emu"
	"modavd/internal/errs"
)

// sendAPK uploads a package of size bytes as the page does, and tells how much of the request was read.
func sendAPK(h *harness, size int64) (*http.Response, int64, int64) {
	h.t.Helper()
	body, ct := multipartBody(h.t, "apk", "game.apk", "")
	head, tail, ok := bytes.Cut([]byte(body), []byte("\r\n\r\n"))
	if !ok {
		h.t.Fatalf("multipart body %q", body)
	}
	head = append(head, "\r\n\r\n"...)
	total := int64(len(head)) + size + int64(len(tail))
	sent := &countedBody{ReadCloser: io.NopCloser(io.MultiReader(bytes.NewReader(head), io.LimitReader(zeros{}, size), bytes.NewReader(tail)))}
	req, err := http.NewRequest("POST", h.ts.URL+"/api/instances/3/install", sent)
	if err != nil {
		h.t.Fatal(err)
	}
	req.ContentLength = total
	req.Header.Set("Content-Type", ct)
	req.Header.Set("Cookie", h.s.cookieName()+"="+testToken)
	req.Header.Set("Origin", h.ts.URL)
	res, err := h.client.Do(req)
	if err != nil {
		h.t.Fatal(err)
	}
	return res, sent.n, total
}

type zeros struct{}

func (zeros) Read(p []byte) (int, error) { clear(p); return len(p), nil }

// TestInstallUploadRefused: the answer comes after the whole request was read. Before that a browser still sending 2 GB
// loses the connection and never sees why (ModAVD/ModAVD#899).
func TestInstallUploadRefused(t *testing.T) {
	const size = 32 << 20
	refused := func(t *testing.T, h *harness, status int, code string) {
		t.Helper()
		res, sent, total := sendAPK(h, size)
		expectError(t, res, status, code)
		if sent != total {
			t.Errorf("answered after %d of %d bytes", sent, total)
		}
		entries, err := os.ReadDir(filepath.Join(h.s.root.Dir, "downloads"))
		if err != nil && !errors.Is(err, os.ErrNotExist) || len(entries) != 0 {
			t.Errorf("left behind: %v %v", entries, err)
		}
		if len(h.f.installs) != 0 {
			t.Errorf("installed %+v", h.f.installs)
		}
	}
	t.Run("no space", func(t *testing.T) {
		h := newHarness(t, nil)
		h.f.put(3, emu.StatusOnline)
		old := uploadDiskFree
		t.Cleanup(func() { uploadDiskFree = old })
		uploadDiskFree = func(string) (uint64, error) { return uploadSpare + size, nil } // not the few lines around the file
		refused(t, h, http.StatusUnprocessableEntity, errs.PrecheckFailed)
	})
	t.Run("busy", func(t *testing.T) {
		h := newHarness(t, nil)
		h.f.startGate = make(chan struct{})
		t.Cleanup(func() { close(h.f.startGate) })
		expect(t, h.do("POST", "/api/instances/3/start", nil), http.StatusAccepted, nil)
		refused(t, h, http.StatusConflict, errs.Busy)
	})
	t.Run("cannot be written", func(t *testing.T) {
		h := newHarness(t, nil)
		h.f.put(3, emu.StatusOnline)
		// a file where the folder has to be
		blocked := filepath.Join(h.s.root.Dir, "downloads")
		if err := os.WriteFile(blocked, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		res, sent, total := sendAPK(h, size)
		expectError(t, res, http.StatusInternalServerError, errs.Internal)
		if sent != total {
			t.Errorf("answered after %d of %d bytes", sent, total)
		}
	})
}

// TestInstallPick: the package that was chosen is installed from where it is and stays there.
func TestInstallPick(t *testing.T) {
	h := newHarness(t, nil)
	h.f.put(3, emu.StatusOnline)
	const url = "/api/instances/3/install/pick"
	path, calls := "", 0
	h.s.folders.apk = func(string) (string, error) { calls++; return path, nil }

	expectError(t, h.do("POST", url, `{"path":"C:\\x.apk"}`), http.StatusBadRequest, errs.Usage)
	if calls != 0 {
		t.Fatal("a supplied path opened the dialog")
	}
	var j jobView
	expect(t, h.do("POST", url, "{}"), http.StatusOK, &j)
	if j.ID != "" || calls != 1 {
		t.Fatalf("cancel: job %+v after %d dialogs", j, calls)
	}

	dir := t.TempDir()
	put := func(name, data string) string {
		t.Helper()
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	for _, bad := range []string{put("game.zip", "x"), put("empty.apk", ""), filepath.Join(dir, "gone.apk")} {
		path = bad
		expectError(t, h.do("POST", url, "{}"), http.StatusBadRequest, errs.InvalidArgument)
	}

	path = put("游戏 1.2.APK", "PK fake")
	expect(t, h.do("POST", url, "{}"), http.StatusAccepted, &j)
	if j.Kind != kindInstall || j.Index != 3 || j.Target != "游戏 1.2.APK" {
		t.Fatalf("job %+v", j)
	}
	h.waitJob(j.ID, stateIs(stateDone))
	h.f.mu.Lock()
	installs := h.f.installs
	h.f.mu.Unlock()
	if len(installs) != 1 || installs[0].path != path {
		t.Fatalf("installed %+v, want %s", installs, path)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("the user's file: %v", err)
	}

	// one dialog at a time
	open, answer := make(chan struct{}), make(chan struct{})
	h.s.folders.apk = func(string) (string, error) { close(open); <-answer; return "", nil }
	first := make(chan *http.Response)
	go func() { first <- h.do("POST", url, "{}") }()
	select {
	case <-open:
	case <-time.After(10 * time.Second):
		t.Fatal("no dialog")
	}
	expectError(t, h.do("POST", url, "{}"), http.StatusConflict, errs.Busy)
	close(answer)
	expect(t, <-first, http.StatusOK, nil)
}
