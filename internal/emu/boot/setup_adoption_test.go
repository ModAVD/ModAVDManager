package boot

import (
	"os"
	"testing"
	"time"

	"modavd/internal/host"
	"modavd/internal/logx"
	"modavd/internal/root"
)

func TestAdoptionDoesNotApplyReceiptToAnotherProcess(t *testing.T) {
	r := &root.Root{Dir: t.TempDir()}
	if err := os.MkdirAll(r.AvdHome(), 0o755); err != nil {
		t.Fatal(err)
	}
	store := SetupStore{Root: r, Log: logx.Nop(), WriteAtomic: func(p string, b []byte, _ string) error { return os.WriteFile(p, b, 0o600) }}
	p := host.Process{PID: 17, Created: 1}
	mk := SetupMarker{QemuPID: p.PID, QemuCreated: p.Created, ValidUntil: time.Now().Add(-time.Hour).Unix(), NextServices: &ServiceExpectation{Proxy: true}}
	if err := store.Write(3, mk); err != nil {
		t.Fatal(err)
	}
	got := store.Adopt(3, p, "new", func() int64 { return 42 })
	if got.Pending != nil || got.Services == nil || !got.Services.Proxy {
		t.Fatal(got)
	}
	if _, ok := store.Read(3); !ok {
		t.Fatal("same-process pending receipt was removed")
	}
	newProcess := p
	newProcess.Created++
	got = store.Adopt(3, newProcess, "unrelated", func() int64 { return 43 })
	if got.Pending != nil || got.Services != nil {
		t.Fatal("an unrelated process inherited the marker", got)
	}
	if _, ok := store.Read(3); ok {
		t.Fatal("stale marker still exists")
	}
}
