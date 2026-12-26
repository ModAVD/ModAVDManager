package boot

import (
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"

	"modavd/internal/logx"
	"modavd/internal/root"
)

// The boot screen of another process reads the marker again and again. That must not keep a finished start from
// deleting it: the next start would take this boot's setup for an unfinished one.
func TestRemoveWhileTheMarkerIsRead(t *testing.T) {
	r, err := root.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	var warnings atomic.Int32
	m := SetupStore{Root: r, Log: logx.New(func(_ logx.Level, msg string) { warnings.Add(1); t.Log(msg) })}
	if err := os.MkdirAll(filepath.Dir(m.Path(0)), 0o755); err != nil {
		t.Fatal(err)
	}
	stop := make(chan struct{})
	var readers sync.WaitGroup
	for range 4 {
		readers.Go(func() {
			for {
				select {
				case <-stop:
					return
				default:
					m.Read(0)
				}
			}
		})
	}
	for range 200 {
		if err := os.WriteFile(m.Path(0), []byte(`{"qemu_pid": 1}`), 0o600); err != nil {
			t.Fatal(err)
		}
		m.Remove(0)
	}
	close(stop)
	readers.Wait()
	if n := warnings.Load(); n != 0 {
		t.Fatalf("%d of 200 markers were not deleted", n)
	}
}
