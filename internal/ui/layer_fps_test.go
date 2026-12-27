package ui

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"modavd/internal/emu"
	"modavd/internal/testutil"
)

type fpsBackend struct {
	backend
	calls           int
	fail            string
	cancel          context.CancelFunc
	sawCancellation bool
}

func (b *fpsBackend) Shell(ctx context.Context, i int, command string, timeout time.Duration) (*emu.ShellResult, error) {
	b.calls++
	if i != 3 || timeout <= 0 {
		return nil, errors.New("unexpected probe")
	}
	if b.cancel != nil && b.calls == 3 {
		b.cancel()
		if ctx.Err() == nil {
			return nil, errors.New("detached context")
		}
		b.sawCancellation = true
		return nil, ctx.Err()
	}
	switch b.fail {
	case "transport":
		return nil, errors.New("org.example.private")
	case "guest":
		return &emu.ShellResult{ExitCode: 1, Output: "org.example.private"}, nil
	case "parse":
		return &emu.ShellResult{Output: "org.example.private"}, nil
	}
	return &emu.ShellResult{Output: testutil.LayerFPSOutput(command)}, nil
}

const fpsURL = "http://127.0.0.1:48123/api/instances/3/layer-fps"

func (b *fpsBackend) send(t *testing.T, r *http.Request, auth bool) *httptest.ResponseRecorder {
	t.Helper()
	s := &server{mgr: b, port: 48123, token: "local-test-session"}
	s.routes()
	if auth {
		r.AddCookie(&http.Cookie{Name: s.cookieName(), Value: s.token})
	}
	w := httptest.NewRecorder()
	s.ServeHTTP(w, r)
	if strings.Contains(w.Body.String(), "org.example.private") {
		t.Fatal("device output leaked")
	}
	return w
}

func TestLayerFPSHTTP(t *testing.T) {
	b := new(fpsBackend)
	w := b.send(t, httptest.NewRequest(http.MethodGet, fpsURL, nil), true)
	var result emu.LayerFPSResult
	if w.Code != 200 || b.calls != 5 || w.Header().Get("Cache-Control") != "no-store" || json.Unmarshal(w.Body.Bytes(), &result) != nil || result.DisplayHz != 144 || result.RenderHz != 72 || result.PresentFPS != 60 || result.Seconds != 3 {
		t.Fatalf("status %d, calls %d, result %s", w.Code, b.calls, w.Body)
	}
}

func TestLayerFPSHTTPRequiresSessionAndNoExtraInput(t *testing.T) {
	for _, tc := range []struct {
		method, url, body string
		auth              bool
		want              int
	}{
		{"GET", fpsURL, "", false, http.StatusUnauthorized},
		{"GET", strings.Replace(fpsURL, "127.0.0.1", "invalid.example", 1), "", true, http.StatusForbidden},
		{"GET", strings.Replace(fpsURL, "/3/", "/5/", 1), "", true, http.StatusBadRequest},
		{"GET", fpsURL + "?package=org.example.other", "", true, http.StatusBadRequest},
		{"GET", fpsURL, `{"command":"id"}`, true, http.StatusBadRequest},
		{"HEAD", fpsURL, "", true, http.StatusMethodNotAllowed},
	} {
		b := new(fpsBackend)
		r := httptest.NewRequest(tc.method, tc.url, strings.NewReader(tc.body))
		if w := b.send(t, r, tc.auth); w.Code != tc.want || b.calls != 0 {
			t.Fatalf("case %+v: %d, calls %d", tc, w.Code, b.calls)
		}
	}
}

func TestLayerFPSHTTPRedactsFailures(t *testing.T) {
	for _, mode := range []string{"transport", "guest", "parse"} {
		b := &fpsBackend{fail: mode}
		w := b.send(t, httptest.NewRequest(http.MethodGet, fpsURL, nil), true)
		if w.Code != http.StatusUnprocessableEntity || b.calls != 1 || strings.Contains(w.Body.String(), "present_fps") {
			t.Fatalf("mode=%s status=%d calls=%d body=%s", mode, w.Code, b.calls, w.Body)
		}
	}
}

func TestLayerFPSHTTPCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	b := &fpsBackend{cancel: cancel}
	r := httptest.NewRequestWithContext(ctx, http.MethodGet, fpsURL, nil)
	w := b.send(t, r, true)
	if w.Code != 499 || b.calls != 3 || !b.sawCancellation {
		t.Fatalf("status=%d calls=%d", w.Code, b.calls)
	}
}
