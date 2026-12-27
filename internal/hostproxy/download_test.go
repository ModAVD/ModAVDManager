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
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"modavd/internal/download"
	"modavd/internal/hostproxy"
	"modavd/internal/testutil"
)

// A proxy bypass must fail before dialing or resolving the download host.
func proxyOnlyClient(addr string) *http.Client {
	c := download.NewHTTPClient(0)
	tr := c.Transport.(*http.Transport)
	dial := tr.DialContext
	tr.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
		if address != addr {
			return nil, fmt.Errorf("unexpected dial outside proxy: %s", address)
		}
		return dial(ctx, network, address)
	}
	return c
}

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
	hostproxy.SetManualProxyForTest(t, "http="+addr)
	path := filepath.Join(testutil.TempDir(t), "game.part")
	attempt := func() error {
		c := download.Client{HTTP: proxyOnlyClient(addr)}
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

func TestHTTPSFileThroughManualProxy(t *testing.T) {
	// httptest's certificate covers example.com. The proxy connects only to
	// the local TLS server, never to the address in the CONNECT request.
	const host = "example.com"
	const payload = "test package over TLS"
	const timeout = 5 * time.Second
	origin := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.Host != host || r.RequestURI != "/game.apk" {
			http.Error(w, "unexpected download", http.StatusBadRequest)
			return
		}
		io.WriteString(w, payload)
	}))
	defer origin.Close()

	// Server.Close doesn't wait for hijacked connections.
	var tunnels sync.WaitGroup
	defer tunnels.Wait()
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodConnect || r.RequestURI != host+":443" {
			http.Error(w, "unexpected CONNECT target", http.StatusBadRequest)
			return
		}
		tunnels.Add(1)
		defer tunnels.Done()
		upstream, err := net.DialTimeout("tcp", origin.Listener.Addr().String(), timeout)
		if err != nil {
			t.Error(err)
			http.Error(w, "origin unavailable", http.StatusBadGateway)
			return
		}
		defer upstream.Close()
		client, _, err := http.NewResponseController(w).Hijack()
		if err != nil {
			t.Error(err)
			return
		}
		defer client.Close()
		deadline := time.Now().Add(timeout)
		client.SetDeadline(deadline)
		upstream.SetDeadline(deadline)
		if _, err := io.WriteString(client, "HTTP/1.1 200 Connection Established\r\n\r\n"); err != nil {
			t.Error(err)
			return
		}
		// Closing either side wakes the other copy even on a failed handshake.
		tunnels.Go(func() {
			io.Copy(upstream, client)
			upstream.Close()
		})
		io.Copy(client, upstream)
	}))
	defer proxy.Close()
	addr := proxy.Listener.Addr().String()
	hostproxy.SetManualProxyForTest(t, "https="+addr)
	c := download.Client{HTTP: proxyOnlyClient(addr)}
	tr := c.HTTP.Transport.(*http.Transport)
	tr.TLSClientConfig = origin.Client().Transport.(*http.Transport).TLSClientConfig.Clone()
	path := filepath.Join(testutil.TempDir(t), "game.apk")
	ctx, cancel := context.WithTimeout(t.Context(), timeout)
	defer cancel()
	if err := c.File(ctx, download.FileOptions{URL: "https://" + host + "/game.apk", Path: path, Size: int64(len(payload))}); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(path); err != nil || len(got) != len(payload) || sha256.Sum256(got) != sha256.Sum256([]byte(payload)) {
		t.Fatalf("downloaded file: %q, %v", got, err)
	}
}
