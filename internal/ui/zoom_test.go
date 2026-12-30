//go:build windows

package ui

import (
	"bytes"
	"errors"
	"image/png"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"modavd/internal/emu"
	"modavd/internal/errs"
	"modavd/internal/testutil"
)

func TestSaveScreenshot(t *testing.T) {
	h := newHarness(t, nil)
	h.f.put(3, emu.StatusOnline)
	setFrameSize(h.s, 1280, 720)
	const path = "/api/instances/3/screenshot"
	expectError(t, h.do("POST", path, "{}"), http.StatusNotFound, errs.NotFound) // no Pictures folder

	dir := testutil.TempDir(t)
	h.s.picturesDir = func() (string, string) { return dir, "" }
	var out struct {
		File string `json:"file"`
	}
	expect(t, h.do("POST", path, "{}"), http.StatusOK, &out)
	if !strings.HasPrefix(out.File, "emu-3 20") || !strings.HasSuffix(out.File, ".png") {
		t.Errorf("file %q", out.File)
	}
	data, err := os.ReadFile(filepath.Join(dir, out.File))
	if err != nil {
		t.Fatal(err)
	}
	if c, err := png.DecodeConfig(bytes.NewReader(data)); err != nil || c.Width != 1280 || c.Height != 720 {
		t.Errorf("picture %+v %v, want its own size", c, err)
	}

	// refused: nothing is written
	expectError(t, h.do("POST", path, `{"path":"X:\\elsewhere"}`), http.StatusBadRequest, errs.Usage)
	expectError(t, h.do("POST", "/api/instances/4/screenshot", "{}"), http.StatusConflict, errs.Busy)
	expectError(t, h.do("POST", "/api/instances/8/screenshot", "{}"), http.StatusNotFound, errs.NotFound)
	expectError(t, h.do("POST", "/api/instances/5/screenshot", "{}"), http.StatusBadRequest, errs.InvalidArgument)
	expectError(t, h.do("POST", path, "{}", withHeader("Origin", "https://example.invalid")), http.StatusForbidden, "forbidden")
	if files, _ := os.ReadDir(dir); len(files) != 1 {
		t.Errorf("%d files", len(files))
	}
	h.s.picturesDir = func() (string, string) { return filepath.Join(dir, "gone"), "" }
	if e := expectError(t, h.do("POST", path, "{}"), http.StatusInternalServerError, errs.Internal); e.Advice == "" {
		t.Error("no advice for a folder that cannot be written")
	}

	// 打开文件夹 of the receipt
	h.s.picturesDir = func() (string, string) { return dir, "" }
	expect(t, h.do("POST", "/api/open", `{"what":"pictures"}`), http.StatusOK, nil)
	h.mu.Lock()
	if !slices.Equal(h.opened, []string{dir}) {
		t.Errorf("opened %v", h.opened)
	}
	h.mu.Unlock()
	h.s.picturesDir = func() (string, string) { return "", "none" }
	expectError(t, h.do("POST", "/api/open", `{"what":"pictures"}`), http.StatusNotFound, errs.NotFound)
}

// 打开文件夹 after an export of the page
func TestOpenDownloads(t *testing.T) {
	h := newHarness(t, nil)
	expectError(t, h.do("POST", "/api/open", `{"what":"downloads"}`), http.StatusNotFound, errs.NotFound)
	dir := testutil.TempDir(t)
	h.s.downloadsDir = func() (string, string) { return dir, "" }
	expect(t, h.do("POST", "/api/open", `{"what":"downloads"}`), http.StatusOK, nil)
	h.mu.Lock()
	defer h.mu.Unlock()
	if !slices.Equal(h.opened, []string{dir}) {
		t.Errorf("opened %v", h.opened)
	}
}

func TestShotName(t *testing.T) {
	at := time.Date(2026, 12, 23, 9, 5, 7, 0, time.UTC)
	for title, want := range map[string]string{
		"明日方舟 · 主号":             "明日方舟 · 主号",
		`a<b>c:d"e/f\g|h?i*j`:   "a_b_c_d_e_f_g_h_i_j",
		"":                      "emu-2",
		"mas_2":                 "emu-2",
		"  ..\\..\\x  ":         "_.._x",
		"tab\tline\nend\u202e":  "tab_line_end_",
		strings.Repeat("长", 90): strings.Repeat("长", 60),
	} {
		if got := shotName(emu.InstanceInfo{Index: 2, Name: "mas_2", Title: title}, at); got != want+" 2026-12-23 09-05-07" {
			t.Errorf("%q: %q", title, got)
		}
	}
}

func TestRaiseWindow(t *testing.T) {
	h := newHarness(t, nil)
	h.f.put(3, emu.StatusOnline)
	set := func(windows int, err error) {
		h.f.mu.Lock()
		h.f.windows, h.f.raiseErr = windows, err
		h.f.mu.Unlock()
	}
	const path = "/api/instances/3/window"
	set(1, nil)
	expect(t, h.do("POST", path, "{}"), http.StatusOK, nil)
	set(0, nil) // it did not come up
	if e := expectError(t, h.do("POST", path, "{}"), http.StatusUnprocessableEntity, errs.NotReady); e.Advice == "" {
		t.Error("no advice")
	}
	set(1, errs.New(errs.Unsupported, "test"))
	expectError(t, h.do("POST", path, "{}"), http.StatusUnprocessableEntity, errs.Unsupported)
	set(1, errors.New("test"))
	expectError(t, h.do("POST", path, "{}"), http.StatusInternalServerError, errs.Internal)
	expectError(t, h.do("POST", path, `{"visible":false}`), http.StatusBadRequest, errs.Usage)
	expectError(t, h.do("POST", "/api/instances/4/window", "{}"), http.StatusConflict, errs.Busy)
	expectError(t, h.do("POST", "/api/instances/8/window", "{}"), http.StatusNotFound, errs.NotFound)
	h.f.mu.Lock()
	defer h.f.mu.Unlock()
	if !slices.Equal(h.f.raised, []int{3, 3, 3, 3}) {
		t.Errorf("raised %v", h.f.raised)
	}
}

func TestHideWindow(t *testing.T) {
	h := newHarness(t, nil)
	h.f.put(3, emu.StatusOnline)
	const path = "/api/instances/3/window/hide"
	expect(t, h.do("POST", path, "{}"), http.StatusOK, nil)
	expectError(t, h.do("POST", path, `{"visible":true}`), http.StatusBadRequest, errs.Usage)
	expectError(t, h.do("POST", "/api/instances/4/window/hide", "{}"), http.StatusConflict, errs.Busy)
	h.f.mu.Lock()
	h.f.raiseErr = errs.New(errs.Unsupported, "test")
	h.f.mu.Unlock()
	expectError(t, h.do("POST", path, "{}"), http.StatusUnprocessableEntity, errs.Unsupported)
	h.f.mu.Lock()
	defer h.f.mu.Unlock()
	if !slices.Equal(h.f.hidden, []int{3, 3}) || len(h.f.detached)+len(h.f.raised) != 0 {
		t.Errorf("hidden %v, detached %v, raised %v", h.f.hidden, h.f.detached, h.f.raised)
	}
}

func TestDetachWindow(t *testing.T) {
	h := newHarness(t, nil)
	h.f.put(3, emu.StatusOnline)
	const path = "/api/instances/3/window"
	expect(t, h.do("DELETE", path, "{}"), http.StatusOK, nil)
	h.f.mu.Lock()
	h.f.raiseErr = errs.New(errs.Unsupported, "test")
	h.f.mu.Unlock()
	expectError(t, h.do("DELETE", path, "{}"), http.StatusUnprocessableEntity, errs.Unsupported)
	expectError(t, h.do("DELETE", "/api/instances/4/window", "{}"), http.StatusConflict, errs.Busy)
	h.f.mu.Lock()
	defer h.f.mu.Unlock()
	if !slices.Equal(h.f.detached, []int{3, 3}) || len(h.f.raised) != 0 {
		t.Errorf("detached %v, raised %v", h.f.detached, h.f.raised)
	}
}
