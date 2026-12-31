//go:build windows && amd64

package win

import (
	"encoding/binary"
	"math/bits"
	"os"
	"runtime"
	"syscall"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
)

func TestCCDTopologyRecords(t *testing.T) {
	cache := func(mask uint64) []byte {
		r := make([]byte, 56)
		binary.LittleEndian.PutUint32(r, 2)
		binary.LittleEndian.PutUint32(r[4:], 56)
		r[8] = 3
		binary.LittleEndian.PutUint32(r[12:], 32<<20)
		binary.LittleEndian.PutUint64(r[40:], mask)
		return r
	}
	core := func(mask uint64) []byte {
		r := make([]byte, 48)
		binary.LittleEndian.PutUint32(r[4:], 48)
		r[30] = 1
		binary.LittleEndian.PutUint64(r[32:], mask)
		return r
	}
	caches := append(cache(5), cache(10)...)
	cores := append(core(5), core(10)...)
	for _, n := range []byte{0, 1} {
		caches[38] = n
		g, s := ccdTopology(caches, cores, 4)
		if len(g) != 2 || len(s) != 2 || g[1].Mask != 10 || s[0] != 5 {
			t.Fatalf("group count %d: %v %v", n, g, s)
		}
	}
	bad := func(c, k []byte, n uint32) {
		t.Helper()
		if g, s := ccdTopology(c, k, n); g != nil || s != nil {
			t.Fatal(g, s)
		}
	}
	bad(caches, cores, 65)
	bad(caches[:110], cores, 4)
	bad(caches, cores[:48], 4)
	bad(append(cache(5), cache(11)...), cores, 4)
	caches[38] = 2
	bad(caches, cores, 4)
	caches[38], caches[48] = 1, 1
	bad(caches, cores, 4)
	caches[48], cores[40] = 0, 1
	bad(caches, cores, 4)
}

// This process supplies the named thread. No installed emulator is touched.
func TestCCDWindowsThread(t *testing.T) {
	l3, cores := CCDTopology()
	t.Logf("detected %d L3 groups, %d physical cores", len(l3), len(cores))
	setName := modkernel32.NewProc("SetThreadDescription")
	if threadDescription.Find() != nil || setName.Find() != nil {
		t.Skip("no thread descriptions")
	}
	if n, _, _ := activeGroupCount.Call(); uint16(n) != 1 {
		t.Skip("multiple processor groups")
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	self := windows.CurrentThread()
	name := description(self)
	rename := func(s string) {
		p, err := syscall.UTF16PtrFromString(s)
		if err != nil {
			t.Fatal(err)
		}
		if r, _, _ := setName.Call(uintptr(self), uintptr(unsafe.Pointer(p))); int32(r) < 0 {
			t.Fatalf("SetThreadDescription: %#x", r)
		}
	}
	defer rename(name)
	p, ok := ProcessIdentity(uint32(os.Getpid()))
	if !ok || p.Created == 0 {
		t.Fatal("no process identity")
	}
	before, err := GetAffinity(p)
	if err != nil {
		t.Fatal(err)
	}
	for _, invalid := range []string{"CPU 0/KVM", "CPU 00/WHPX", "CPU 1/WHPX", "CPU 0/WHPX "} {
		rename(invalid)
		if _, ok := WHPXThreads(p, 1, true); ok {
			t.Fatal("accepted", invalid)
		}
	}
	rename("CPU 0/WHPX")
	other := p
	other.Created++
	if _, ok := WHPXThreads(other, 1, true); ok {
		t.Fatal("reused PID")
	}
	if _, ok := WHPXThreads(p, 2, true); ok {
		t.Fatal("missing worker")
	}
	ws, ok := WHPXThreads(p, 1, true)
	if !ok || len(ws) != 1 {
		t.Fatal("could not identify named vCPU", description(self))
	}
	w := ws[0]
	defer w.Close()
	orig := w.Mask()
	if orig == 0 {
		t.Fatal("no original mask")
	}
	if _, ok := w.CPUTime(); !ok {
		t.Fatal("missing clock")
	}
	defer w.Swap(orig)
	for mask := orig; mask != 0; mask &= mask - 1 {
		one := uint64(1) << bits.TrailingZeros64(mask)
		if prev := w.Swap(one); prev == 0 || w.Mask() != one {
			t.Fatalf("wanted %#x, got %#x, previous %#x", one, w.Mask(), prev)
		}
		if one != orig&-orig {
			break
		}
	}
	if after, err := GetAffinity(p); err != nil || before != after {
		t.Fatalf("process mask changed: %#x -> %#x", before, after)
	}
	if w.Swap(orig) == 0 || w.Mask() != orig {
		t.Fatal("failed to restore")
	}
	t.Logf("vCPU mask restored to %#x; process mask stayed %#x", orig, before)
	rename("worker")
	if w.Mask() != 0 {
		t.Fatal("accepted renamed thread")
	}
}
