package adb

import (
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"modavd/internal/host"
	"modavd/internal/root"
)

func TestQemuInstanceOwnershipAcrossRoots(t *testing.T) {
	t.Setenv("LOCALAPPDATA", t.TempDir())
	r, err := root.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ours := instanceDir(r, 1)
	other := filepath.Join(t.TempDir(), "avd", root.AvdName(1)+".avd")
	runtime := EmulatorDiscoveryDir()
	for _, d := range []string{ours, other, runtime} {
		if err := os.MkdirAll(d, 0700); err != nil {
			t.Fatal(err)
		}
	}
	p, ok := host.FindProcess(uint32(os.Getpid()))
	if !ok || p.Created == 0 {
		t.Fatal("missing test process identity")
	}
	marker := filepath.Join(runtime, "pid_"+strconv.Itoa(os.Getpid())+".ini")
	expect := func(dir string, when time.Time, wantOurs, wantOther bool) {
		t.Helper()
		if err := os.WriteFile(marker, []byte("avd.dir="+dir+"\n"), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(marker, when, when); err != nil {
			t.Fatal(err)
		}
		gotOurs, gotOther := QemuInstanceOwnership(r, p, 1)
		if gotOurs != wantOurs || gotOther != wantOther {
			t.Fatalf("%q: got (%v,%v), want (%v,%v)", dir, gotOurs, gotOther, wantOurs, wantOther)
		}
	}
	expect(other, time.Now(), false, true)
	expect(ours, time.Now(), true, false)
	expect(filepath.Join(other, "missing"), time.Now(), false, false)
	expect(other, p.StartedAt().Add(-time.Minute), false, false)
}
