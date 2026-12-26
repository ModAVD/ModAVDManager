package download

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"modavd/internal/testutil"
)

// go test -run '^$' -bench '^BenchmarkDownload$' -benchtime=1x ./internal/download
// Includes both ends of a loopback transfer, file sync and SHA-256 verification.
// Compare RangeTo1 and RangeTo4 to isolate concurrency from File's larger buffer.
func BenchmarkDownload(b *testing.B) {
	const size = 64 << 20
	data := make([]byte, size)
	for i := range data {
		data[i] = byte(i/19 + i/307)
	}
	want := sha256.Sum256(data)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/octet-stream")
		http.ServeContent(w, r, "payload", time.Time{}, bytes.NewReader(data))
	}))
	defer server.Close()
	client := NewHTTPClient(0)
	client.Transport.(*http.Transport).Proxy = nil
	d := Client{HTTP: client}

	for _, tc := range []struct {
		name  string
		parts int
	}{{"File", 0}, {"RangeTo1", 1}, {"RangeTo4", 4}} {
		b.Run(tc.name, func(b *testing.B) {
			o := FileOptions{URL: server.URL, Path: filepath.Join(testutil.TempDir(b), "payload"), Size: size}
			b.SetBytes(size)
			b.ReportAllocs()
			for b.Loop() {
				var err error
				if tc.parts == 0 {
					err = d.File(b.Context(), o)
				} else {
					err = benchmarkRanges(b.Context(), &d, o, tc.parts)
				}
				if err != nil {
					b.Fatal(err)
				}
				f, err := os.Open(o.Path)
				if err != nil {
					b.Fatal(err)
				}
				h := sha256.New()
				n, err := io.Copy(h, f)
				f.Close()
				if err != nil || n != size || !bytes.Equal(h.Sum(nil), want[:]) {
					b.Fatalf("download verification failed: size=%d sha256=%x err=%v", n, h.Sum(nil), err)
				}
				if err := os.Remove(o.Path); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

func benchmarkRanges(ctx context.Context, d *Client, o FileOptions, parts int) error {
	f, err := os.Create(o.Path)
	if err != nil {
		return err
	}
	defer f.Close()
	var wg sync.WaitGroup
	errs := make([]error, parts)
	for i := range parts {
		wg.Go(func() {
			start := int64(i) * o.Size / int64(parts)
			end := int64(i+1) * o.Size / int64(parts)
			errs[i] = d.RangeTo(ctx, o.URL, start, end-start, o.Size, o.Label, io.NewOffsetWriter(f, start))
		})
	}
	wg.Wait()
	if err := errors.Join(errs...); err != nil {
		return err
	}
	if err := f.Sync(); err != nil {
		return err
	}
	return f.Close()
}
