//go:build linux && amd64

package linux

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strconv"
	"strings"
	"testing"

	"golang.org/x/sys/unix"

	"modavd/internal/hostcpu"
)

func writeCPUFixture(t *testing.T, path, value string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(value+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
}

func TestCCDLinuxTopology(t *testing.T) {
	for _, s := range []string{"", "0-", "1-0", "0,0", "0-2,2", "01", "-1", "1024", "0-1025", "1, 4", "1,", "0-5-8"} {
		if cpuList(s) != (hostcpu.Set{}) {
			t.Errorf("accepted %q", s)
		}
	}
	if m := cpuList("0-2,5,62-63"); m != (hostcpu.Set{0xc000000000000027}) {
		t.Fatalf("CPU list: %#x", m)
	}
	makeTree := func(t *testing.T) string {
		dir := t.TempDir()
		writeCPUFixture(t, filepath.Join(dir, "online"), "0-3,8-11")
		for _, id := range []int{0, 1, 2, 3, 8, 9, 10, 11} {
			cpu := filepath.Join(dir, fmt.Sprintf("cpu%d", id))
			p := filepath.Join(cpu, "cache/index5")
			group := "0-1,8-9"
			if id&2 != 0 {
				group = "2-3,10-11"
			}
			writeCPUFixture(t, filepath.Join(cpu, "cache/index1/level"), "2")
			writeCPUFixture(t, filepath.Join(p, "level"), "3")
			writeCPUFixture(t, filepath.Join(p, "type"), "Unified")
			writeCPUFixture(t, filepath.Join(p, "shared_cpu_list"), group)
			writeCPUFixture(t, filepath.Join(p, "size"), "32768K")
			writeCPUFixture(t, filepath.Join(cpu, "topology/thread_siblings_list"), fmt.Sprintf("%d,%d", id%8, id%8+8))
		}
		return dir
	}
	l3, cores := cacheLayout(makeTree(t))
	if !reflect.DeepEqual(l3, []hostcpu.Cache{{Size: 32 << 20, Mask: hostcpu.Set{0x303}}, {Size: 32 << 20, Mask: hostcpu.Set{0xc0c}}}) || !reflect.DeepEqual(cores, []hostcpu.Set{{0x101}, {0x202}, {0x404}, {0x808}}) {
		t.Fatal(l3, cores)
	}
	for _, tc := range []struct{ name, path, value string }{
		{"unsupported CPU", "online", "0-3,8-11,1024"},
		{"missing member", "online", "0-3,8-10"},
		{"wrong cache type", "cpu1/cache/index5/type", "Data"},
		{"asymmetric L3", "cpu1/cache/index5/shared_cpu_list", "1,9"},
		{"duplicate L3", "cpu0/cache/index2/level", "3"},
		{"overlapping L3", "cpu2/cache/index5/shared_cpu_list", "0-3,8-11"},
		{"mismatched size", "cpu9/cache/index5/size", "65536K"},
		{"missing size", "cpu1/cache/index5/size", ""},
		{"asymmetric SMT", "cpu8/topology/thread_siblings_list", "8"},
		{"split core", "cpu9/topology/thread_siblings_list", "9-10"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := makeTree(t)
			writeCPUFixture(t, filepath.Join(dir, tc.path), tc.value)
			if tc.name == "duplicate L3" {
				writeCPUFixture(t, filepath.Join(dir, "cpu0/cache/index2/type"), "Unified")
			}
			if caches, cores := cacheLayout(dir); caches != nil || cores != nil {
				t.Fatal(caches, cores)
			}
		})
	}
}

func TestCCDLinuxSparseTopology(t *testing.T) {
	base := t.TempDir()
	writeCPUFixture(t, filepath.Join(base, "online"), "0,63-64,1023")
	for _, id := range []int{0, 63, 64, 1023} {
		dir := filepath.Join(base, "cpu"+strconv.Itoa(id))
		group := "0,1023"
		if id == 63 || id == 64 {
			group = "63-64"
		}
		writeCPUFixture(t, filepath.Join(dir, "cache/index4/type"), "Unified")
		writeCPUFixture(t, filepath.Join(dir, "cache/index4/level"), "3")
		writeCPUFixture(t, filepath.Join(dir, "cache/index4/size"), "32768K")
		writeCPUFixture(t, filepath.Join(dir, "cache/index4/shared_cpu_list"), group)
		writeCPUFixture(t, filepath.Join(dir, "topology/thread_siblings_list"), group)
	}
	caches, cores := cacheLayout(base)
	if len(caches) != 2 || len(cores) != 2 || caches[0].Mask.String() != "0,1023" || caches[1].Mask.String() != "63-64" {
		t.Fatal(caches, cores)
	}
	if times := processorTimes("cpu1023 1 1 2 3 4 0 0 1"); len(times) != 1024 || times[1023].Total != 12 {
		t.Fatal("missing high CPU")
	}
}

func TestCCDLinuxLoad(t *testing.T) {
	const line = "cpu2 100 10 20 30 40 5 10 9 10 3\n"
	got := processorTimes("cpu 100 10\ncpu0 1 1 2 3 4 0 0 1\n" + line + "intr 7\n")
	if len(got) != 3 || got[0] != (ProcessorTime{12, 7}) || got[1] != (ProcessorTime{}) || got[2] != (ProcessorTime{224, 70}) {
		t.Fatal(got)
	}
	for _, v := range []string{line + line, "cpu1 1", "cpu-1 1 2 3 4 5 6 7 8", "cpu0 18446744073709551615 1 2 3 4 5 6 7", "cpu1 1 2 3 4 5 6 7 x"} {
		if len(processorTimes(v)) != 0 {
			t.Fatal(v)
		}
	}
}

func writeKVMTask(t *testing.T, dir string, tid, start, guest int) {
	t.Helper()
	f := strings.Fields(strings.Repeat("0 ", 41))
	f[0], f[11], f[12], f[19], f[40] = "R", "24", "2", strconv.Itoa(start), strconv.Itoa(guest)
	writeCPUFixture(t, filepath.Join(dir, "task", strconv.Itoa(tid), "stat"), fmt.Sprintf("%d (qemu ) worker) %s", tid, strings.Join(f, " ")))
}

func TestCCDLinuxKVMIdentity(t *testing.T) {
	dir := t.TempDir()
	fd := filepath.Join(dir, "fd")
	if err := os.Mkdir(fd, 0700); err != nil {
		t.Fatal(err)
	}
	for i, name := range []string{"anon_inode:kvm-vcpu:0", "anon_inode:kvm-vcpu:1", "anon_inode:kvm-vcpu:1", "anon_inode:kvm-vcpu-stats:0", "/dev/kvm"} {
		if err := os.Symlink(name, filepath.Join(fd, strconv.Itoa(i))); err != nil {
			t.Fatal(err)
		}
	}
	if kvmCount(fd) != 2 {
		t.Fatal("incorrect KVM vCPU count")
	}
	for id := 100; id <= 103; id++ {
		writeKVMTask(t, dir, id, 50, 0)
	}
	writeKVMTask(t, dir, 101, 51, 22)
	if ws := guestThreads(dir, 100, 2, false); ws != nil {
		t.Fatal("partial set")
	}
	writeKVMTask(t, dir, 102, 52, 2)
	if ws := guestThreads(dir, 100, 1, false); ws != nil {
		t.Fatal("inconsistent -smp")
	}
	ws := guestThreads(dir, 100, 2, false)
	if len(ws) != 2 {
		t.Fatal("two same-name guest workers expected")
	}
	defer ws[0].Close()
	defer ws[1].Close()
	if n, ok := ws[0].CPUTime(); !ok || n != 26 || ws[0].Swap(hostcpu.Set{3}, hostcpu.Set{1}) != (hostcpu.Set{}) {
		t.Fatalf("invalid read-only worker %d %v", n, ok)
	}
	writeKVMTask(t, dir, 101, 51, 1)
	if _, ok := ws[0].CPUTime(); ok {
		t.Fatal("guest time went backward")
	}
	writeKVMTask(t, dir, 101, 53, 24)
	if _, ok := ws[0].CPUTime(); ok {
		t.Fatal("reused TID")
	}
	writeKVMTask(t, dir, 103, 52, 1)
	if guestThreads(dir, 100, 2, false) != nil {
		t.Fatal("extra worker")
	}
	writeKVMTask(t, dir, 101, 53, 0)
	if guestThreads(dir, 102, 2, false) != nil {
		t.Fatal("main thread selected")
	}
	if err := os.Symlink("anon_inode:kvm-vcpu:01", filepath.Join(fd, "bad")); err != nil {
		t.Fatal(err)
	}
	if kvmCount(fd) != 0 {
		t.Fatal("malformed vCPU descriptor")
	}
}

// Exercise real per-thread syscalls only on this test's locked OS thread.
// The guest counter is supplied by a fixture, never by a production VM.
func TestCCDLinuxThreadAffinity(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	tid := unix.Gettid()
	var original unix.CPUSet
	if err := unix.SchedGetaffinity(tid, &original); err != nil {
		t.Skip(err)
	}
	dir := t.TempDir()
	writeKVMTask(t, dir, tid, 91, 7)
	f, err := os.Open(filepath.Join(dir, "task", strconv.Itoa(tid), "stat"))
	if err != nil {
		t.Fatal(err)
	}
	w := &KVMThread{tid: tid, stat: f, writable: true}
	defer w.Close()
	w.first, _ = readTask(f, tid)
	mask := w.Mask()
	if mask.Count() != original.Count() || original.Count() < 2 {
		t.Skip("need two representable CPUs")
	}
	defer func() {
		if err := unix.SchedSetaffinity(tid, &original); err != nil {
			t.Fatal(err)
		}
	}()
	var one hostcpu.Set
	one.Add(mask.First())
	if prev := w.Swap(mask, one); prev == (hostcpu.Set{}) {
		t.Skip("affinity change not allowed")
	} else if prev != mask || w.Mask() != one {
		t.Fatal(prev, w.Mask())
	}
	if w.Swap(one, mask) != one || w.Mask() != mask {
		t.Fatal("mask was not restored")
	}
	writeKVMTask(t, dir, tid, 92, 13)
	if w.Mask() != (hostcpu.Set{}) || w.Swap(mask, one) != (hostcpu.Set{}) {
		t.Fatal("reused thread")
	}
}
