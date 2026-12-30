//go:build linux && amd64

package linux

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"testing"
	"time"
)

func TestParseProcStatus(t *testing.T) {
	const status = "Name:\tqemu-system-x86\nUmask:\t0022\nState:\tS (sleeping)\nPid:\t42\nPPid:\t7\nTracerPid:\t0\nUid:\t1000\t1001\t1000\t1001\nGid:\t5\t5\t5\t5\n"
	if p, ok := parseProcStatus(status); !ok || p != (procOwner{name: "qemu-system-x86", ppid: 7, euid: 1001}) {
		t.Fatalf("%+v, %v", p, ok)
	}
	for threads, zombie := range map[string]bool{"1": true, "2": false} {
		if p, ok := parseProcStatus("Name:\tx\nState:\tZ (zombie)\nPPid:\t1\nUid:\t1\t1\t1\t1\nThreads:\t" + threads + "\n"); !ok || p.zombie != zombie {
			t.Errorf("%s threads: %+v, %v", threads, p, ok)
		}
	}
	for _, bad := range []string{"", "Name:\tx\nPPid:\t1\n", "Name:\tx\nPPid:\t1\nUid:\t1 2\n", "Name:\tx\nPPid:\t?\nUid:\t1\t1\t1\t1\n", "PPid:\t1\nUid:\t1\t1\t1\t1\n"} {
		if p, ok := parseProcStatus(bad); ok {
			t.Errorf("%q accepted: %+v", bad, p)
		}
	}
}

// A made-up /proc: the links in fd lead to real files.
func TestReadOpenFiles(t *testing.T) {
	const (
		held   = "held"
		closed = "closed"
	)
	me, other := os.Geteuid(), os.Geteuid()+1
	type process struct {
		pid        int
		name       string
		ppid, uid  int
		files      []string
		unreadable bool // its files cannot be listed
		status     string
	}
	self := process{pid: os.Getpid(), name: "linux.test", ppid: 1, uid: me}
	const pid = 1 << 30 // no real process
	for _, tc := range []struct {
		title          string
		processes      []process
		heldIn, closed bool
	}{
		{"nobody", []process{self}, false, false},
		{"held", []process{self, {pid: pid, name: "cat", ppid: 1, uid: me, files: []string{held, "gone"}}}, true, false},
		{"held by this process", []process{{pid: os.Getpid(), name: "modavd", ppid: 1, uid: me, files: []string{held}}}, true, false},
		{"another user", []process{self, {pid: pid, name: "qemu-system-x86", ppid: 1, uid: other, files: []string{held}}}, false, false},
		{"unreadable emulator", []process{self, {pid: pid, name: "qemu-system-x86", ppid: 1, uid: me, unreadable: true}}, true, true},
		{"unreadable manager", []process{self, {pid: pid, name: "modavd-gui", ppid: 1, uid: me, unreadable: true}}, true, true},
		{"unreadable child", []process{self, {pid: pid, name: "sh", ppid: os.Getpid(), uid: me, unreadable: true}}, true, true},
		{"unreadable session process", []process{self, {pid: pid, name: "(sd-pam)", ppid: 1, uid: me, unreadable: true}}, false, false},
		{"unknown owner", []process{self, {pid: pid, status: "Name:\tcat\n"}}, true, true},
		{"this process missing", []process{{pid: pid, name: "cat", ppid: 1, uid: me}}, true, true},
		{"no processes", nil, true, true},
	} {
		t.Run(tc.title, func(t *testing.T) {
			dir, proc := t.TempDir(), t.TempDir()
			for _, name := range []string{held, closed} {
				writeFixture(t, filepath.Join(dir, name), "log")
			}
			writeFixture(t, filepath.Join(proc, "meminfo"), "")
			if err := os.Mkdir(filepath.Join(proc, "4194000"), 0o700); err != nil { // ended meanwhile
				t.Fatal(err)
			}
			for _, p := range tc.processes {
				base := filepath.Join(proc, strconv.Itoa(p.pid))
				if err := os.Mkdir(base, 0o700); err != nil {
					t.Fatal(err)
				}
				status := p.status
				if status == "" {
					status = fmt.Sprintf("Name:\t%s\nPPid:\t%d\nUid:\t%d\t%[3]d\t%[3]d\t%[3]d\n", p.name, p.ppid, p.uid)
				}
				writeFixture(t, filepath.Join(base, "status"), status)
				fd := filepath.Join(base, "fd")
				if p.unreadable {
					writeFixture(t, fd, "not a folder")
					continue
				}
				if err := os.Mkdir(fd, 0o700); err != nil {
					t.Fatal(err)
				}
				for n, name := range p.files {
					if err := os.Symlink(filepath.Join(dir, name), filepath.Join(fd, strconv.Itoa(n))); err != nil {
						t.Fatal(err)
					}
				}
			}
			open := readOpenFiles(proc)
			for name, want := range map[string]bool{held: tc.heldIn, closed: tc.closed} {
				if busy, gone := open.InUse(filepath.Join(dir, name)); busy != want || gone {
					t.Errorf("%s: busy %v gone %v, want %v", name, busy, gone, want)
				}
			}
			if busy, gone := open.InUse(filepath.Join(dir, "missing")); busy || !gone {
				t.Errorf("missing: busy %v gone %v", busy, gone)
			}
		})
	}
	if open := readOpenFiles(filepath.Join(t.TempDir(), "missing")); !open.unsure {
		t.Error("without /proc nothing is known to be closed")
	}
}

// The real /proc: a file stays in use when it is renamed or reached through another name, and a link never counts as
// closed.
func TestOpenFilesOfThisSystem(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "a.log")
	writeFixture(t, path, "log")
	if busy, gone := ReadOpenFiles().InUse(path); busy || gone {
		t.Fatalf("closed: busy %v gone %v", busy, gone)
	}
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	moved := filepath.Join(dir, "b.log")
	if err := os.Rename(path, moved); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(dir, "other.log"), path); err != nil {
		t.Fatal(err)
	}
	open := ReadOpenFiles()
	for _, name := range []string{moved, path} {
		if busy, gone := open.InUse(name); !busy || gone {
			t.Errorf("%s: busy %v gone %v", filepath.Base(name), busy, gone)
		}
	}
}

// An ended child that nobody has waited for yet hides its files from an ordinary user. It has none open.
func TestEndedChildHoldsNothing(t *testing.T) {
	cmd := exec.Command("true")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer cmd.Wait()
	status := fmt.Sprintf("/proc/%d/status", cmd.Process.Pid)
	for end := time.Now().Add(10 * time.Second); ; time.Sleep(time.Millisecond) {
		b, err := os.ReadFile(status)
		if p, _ := parseProcStatus(string(b)); p.zombie {
			break
		}
		if err != nil || time.Now().After(end) {
			t.Fatalf("no zombie: %s %v", b, err)
		}
	}
	path := filepath.Join(t.TempDir(), "a.log")
	writeFixture(t, path, "log")
	if busy, gone := ReadOpenFiles().InUse(path); busy || gone {
		t.Errorf("busy %v gone %v", busy, gone)
	}
}

func writeFixture(t *testing.T, path, text string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}
