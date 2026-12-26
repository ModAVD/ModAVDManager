package hostproxy_test

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"modavd/internal/download"
	"modavd/internal/hostproxy"
	"modavd/internal/testutil"
)

func TestFileResumesThroughManualProxy(t *testing.T) {
	// A loopback target would bypass the proxy. Only the proxy itself is reachable.
	const target = "http://downloads.invalid/game.apk"
	const payload = "first chunk and the rest"
	const split = 11
	var requests atomic.Int32
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.RequestURI != target {
			t.Errorf("unexpected proxy request: %s %s", r.Method, r.RequestURI)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		n, got := requests.Add(1), r.Header.Get("Range")
		switch {
		case n == 1 && got == "":
			// End the response before the advertised length, as on a dropped connection.
			w.Header().Set("Content-Length", fmt.Sprint(len(payload)))
			io.WriteString(w, payload[:split])
		case n == 2 && got == fmt.Sprintf("bytes=%d-", split):
			w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", split, len(payload)-1, len(payload)))
			w.WriteHeader(http.StatusPartialContent)
			io.WriteString(w, payload[split:])
		default:
			t.Errorf("proxy request %d: unexpected Range %q", n, got)
			w.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
		}
	}))
	defer proxy.Close()
	addr := proxy.Listener.Addr().String()
	hostproxy.SetManualProxyForTest(t, addr)
	path := filepath.Join(testutil.TempDir(t), "game.part")
	attempt := func() error {
		c := download.Client{HTTP: download.NewHTTPClient(0)}
		tr := c.HTTP.Transport.(*http.Transport)
		dial := tr.DialContext
		tr.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
			if address != addr {
				return nil, fmt.Errorf("unexpected dial outside proxy: %s", address)
			}
			return dial(ctx, network, address)
		}
		return c.File(t.Context(), download.FileOptions{URL: target, Path: path, Size: int64(len(payload))})
	}

	var failure *download.Error
	if err := attempt(); !errors.As(err, &failure) || failure.Kind != download.Network {
		t.Fatalf("first transfer: %v, want network error", err)
	}
	if got, err := os.ReadFile(path); err != nil || string(got) != payload[:split] {
		t.Fatalf("partial file: %q, %v", got, err)
	}
	if err := attempt(); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(path); err != nil || len(got) != len(payload) || sha256.Sum256(got) != sha256.Sum256([]byte(payload)) {
		t.Fatalf("resumed file: %q, %v", got, err)
	}
}
