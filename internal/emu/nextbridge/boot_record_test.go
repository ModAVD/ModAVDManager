package nextbridge

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	emuboot "modavd/internal/emu/boot"
	"modavd/internal/errs"
	"modavd/internal/host"
	"modavd/internal/logx"
	"modavd/internal/root"
)

func testBootService(t *testing.T) (Service, string) {
	t.Helper()
	r, err := root.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(r.AvdHome(), 0o755); err != nil {
		t.Fatal(err)
	}
	var warnings []string
	write := func(path string, data []byte, tag string) error {
		tmp := path + "." + tag + ".tmp"
		if err := os.WriteFile(tmp, data, 0o600); err != nil {
			return err
		}
		return os.Rename(tmp, path)
	}
	return Service{
		Root: r, Log: logx.New(func(level logx.Level, msg string) {
			if level == logx.Warn {
				warnings = append(warnings, msg)
			}
		}),
		WriteAtomic: write,
		ReadSetupMarker: func(i int) (emuboot.SetupMarker, bool) {
			if i != 3 {
				return emuboot.SetupMarker{}, false
			}
			return emuboot.SetupMarker{
				QemuPID: 77, QemuCreated: 88,
				NextServices: &emuboot.ServiceExpectation{Proxy: true},
			}, true
		},
	}, ""
}

func TestBootRecordService(t *testing.T) {
	svc, _ := testBootService(t)
	const i = 3
	q := host.Process{PID: 45, Created: 123}
	const bootA = "01234567-89ab-cdef-0123-456789abcdef"
	const bootB = "11111111-2222-3333-4444-555555555555"
	wantPath := filepath.Join(svc.Root.AvdHome(), "."+root.AvdName(i)+".next-services")
	if got := svc.BootPath(i); got != wantPath {
		t.Fatalf("path %q, want %q", got, wantPath)
	}
	if _, err := svc.ReadBoot(i); !os.IsNotExist(err) {
		t.Fatalf("missing record error = %v", err)
	}
	if rec, err := svc.TrackBoot(i, q, bootA, nil); rec != nil || err != nil {
		t.Fatalf("plain adoption created record: %+v %v", rec, err)
	}
	rec, err := svc.TrackBoot(i, q, bootA, &Expect{Proxy: true})
	if err != nil || rec == nil || rec.QemuPID != q.PID || rec.QemuCreated != q.Created || rec.BootID != bootA || !rec.Expect.Proxy {
		t.Fatalf("track %+v %v", rec, err)
	}
	if !svc.ProxyPending(i, q, func() string { return bootA }) {
		t.Fatal("unverified proxy receipt not pending")
	}
	rec.Verified = true
	if err := svc.WriteBoot(i, *rec); err != nil {
		t.Fatal(err)
	}
	if svc.ProxyPending(i, q, func() string { return bootA }) {
		t.Fatal("verified same-boot receipt still pending")
	}
	if !svc.ProxyPending(i, q, func() string { return bootB }) {
		t.Fatal("new guest boot inherited verified receipt")
	}
	saved, err := svc.TrackBoot(i, q, bootA, nil)
	if err != nil || saved == nil || !saved.Verified || saved.BootID != bootA {
		t.Fatalf("same-boot retry lost verified receipt: %+v %v", saved, err)
	}
	fresh := host.Process{PID: 45, Created: 456}
	if rec, err := svc.TrackBoot(i, fresh, bootB, &Expect{Cleanup: true}); err != nil ||
		rec == nil || rec.BootID != bootB || rec.Expect.Proxy || !rec.Expect.Cleanup {
		t.Fatalf("new process inherited requirements: %+v %v", rec, err)
	}
	if svc.ProxyPending(i, fresh, func() string { return bootB }) {
		t.Fatal("reused PID held another boot")
	}
	// A failed first write leaves the setup marker as the fallback intent.
	markerQ := host.Process{PID: 77, Created: 88}
	if !svc.ProxyPending(i, markerQ, func() string { return bootA }) {
		t.Fatal("matching setup marker intent not reported")
	}
	other := host.Process{PID: 77, Created: 99}
	if svc.ProxyPending(i, other, func() string { return bootA }) {
		t.Fatal("marker for another process matched")
	}
}

func TestBootRecordCorruptAndWriteFailure(t *testing.T) {
	svc, _ := testBootService(t)
	const i = 3
	q := host.Process{PID: 45, Created: 123}
	const bootA = "01234567-89ab-cdef-0123-456789abcdef"
	if err := os.WriteFile(svc.BootPath(i), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if rec, err := svc.TrackBoot(i, q, bootA, nil); rec != nil || err != nil {
		t.Fatalf("corrupt cache blocked plain adoption: %+v %v", rec, err)
	}
	if err := os.WriteFile(svc.BootPath(i), []byte(`{"qemu_pid":0,"qemu_created":1}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.ReadBoot(i); err == nil || !strings.Contains(err.Error(), "invalid QEMU identity") {
		t.Fatalf("zero process identity accepted: %v", err)
	}
	svc.WriteAtomic = func(string, []byte, string) error { return os.ErrPermission }
	if rec, err := svc.TrackBoot(i, q, bootA, &Expect{Proxy: true}); rec != nil || errs.CodeOf(err) != errs.NotReady {
		t.Fatalf("required proxy write failure ignored: %+v %v", rec, err)
	}
	if rec, err := svc.TrackBoot(i, q, bootA, &Expect{Cleanup: true}); err != nil || rec == nil {
		t.Fatalf("optional cleanup write failure blocked boot: %+v %v", rec, err)
	}
}
