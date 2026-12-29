//go:build windows

package framegen

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

func TestParseCapabilities(t *testing.T) {
	out := "SL some line\r\n" + `{"dlss":{"adapter_name":"x","available":true,"max_multiplier":2},"dlss_sr":{"available":true,"max_multiplier":1},"schema":1,"xess":{"available":true,"max_multiplier":9}}` + "\r\n"
	caps, err := ParseCapabilities([]byte(out))
	if err != nil || caps[DLSS] != (Capability{true, 2}) || caps[XeSS] != (Capability{true, 4}) {
		t.Fatalf("%+v, %v", caps, err)
	}
	caps, err = ParseCapabilities([]byte(`{"dlss":{"available":false,"max_multiplier":0},"xess":{"available":true,"max_multiplier":1}}`))
	if err != nil || caps[DLSS].Available || caps[XeSS].Available {
		t.Fatalf("cannot: %+v, %v", caps, err)
	}
	if _, err := ParseCapabilities([]byte("no answer")); err == nil {
		t.Fatal("accepted no answer")
	}
}

func TestHasTransportNeedsTheMarker(t *testing.T) {
	if HasTransport(`C:\Windows\System32\cmd.exe`) || HasTransport(`C:\does\not\exist.exe`) {
		t.Fatal("a program without the marker")
	}
}

// TestRemoveWhileAWindowUsesIt: a loaded library cannot be deleted, and then nothing of the runtime is.
func TestRemoveWhileAWindowUsesIt(t *testing.T) {
	sdk, window := testRuntime(t)
	src, err := os.Open(`C:\Windows\System32\version.dll`)
	if err != nil {
		t.Skip(err)
	}
	defer src.Close()
	b, err := io.ReadAll(src)
	if err != nil {
		t.Fatal(err)
	}
	runtimes[0].Files[1].Size = int64(len(b))
	r, _ := RuntimeOf(DLSS)
	write(t, filepath.Join(r.Path(sdk), "a.dll"), "aaa")
	write(t, filepath.Join(r.Path(sdk), "b.dll"), string(b))
	if err := r.WriteVersion(r.Path(sdk)); err != nil {
		t.Fatal(err)
	}
	if err := Place(sdk, window, DLSS); err != nil {
		t.Fatal(err)
	}
	lib, err := syscall.LoadLibrary(filepath.Join(window, "dlss", "b.dll"))
	if err != nil {
		t.Fatal(err)
	}
	if err := Remove(sdk, window, DLSS); !errors.Is(err, ErrInUse) {
		t.Errorf("removed while in use: %v", err)
	}
	if _, err := os.Stat(filepath.Join(window, "dlss", "a.dll")); err != nil || !r.Ready(r.Path(sdk)) {
		t.Errorf("part of it is gone: %v", err)
	}
	syscall.FreeLibrary(lib)
	if err := Remove(sdk, window, DLSS); err != nil {
		t.Fatal(err)
	}
}
