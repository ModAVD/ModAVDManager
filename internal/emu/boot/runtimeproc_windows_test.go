//go:build windows

package boot

import (
	"modavd/internal/adb"
	"modavd/internal/errs"
	"modavd/internal/testutil"
	"modavd/internal/win"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"
)

func TestOtherRootBusy(t *testing.T) {
	err := OtherRootBusy(3, win.Process{PID: 4242}, `D:\ModAVD\avd\mas_3.avd`)
	if errs.DetailsOf(err)[errs.Reason] != "port_other_root" {
		t.Errorf("details: %v", errs.DetailsOf(err))
	}
	if err.Code != errs.Busy || err.Message != `ModAVD 实例 3 的端口被另一个根目录的同编号实例占用` || err.Output != `pid 4242, D:\ModAVD\avd\mas_3.avd` ||
		err.Advice == "" {
		t.Errorf("OtherRootBusy = %+v", err)
	}
	exe := `D:\ModAVD\sdk\emulator\qemu\windows-x86_64\qemu-system-x86_64-headless.exe`
	if got := qemuWhere(`D:\ModAVD\avd\mas_3.avd`, []string{exe}); got != `D:\ModAVD\avd\mas_3.avd` {
		t.Errorf("qemuWhere with avd.dir = %q", got)
	}
	if got := qemuWhere("", []string{exe, "-avd", "mas_3"}); got != exe {
		t.Errorf("qemuWhere with argv[0] = %q", got)
	}
	if got := qemuWhere("", nil); got != "路径读不到" {
		t.Errorf("qemuWhere with nothing = %q", got)
	}
}

// TestRuntimeAvdDir: the avd.dir of the qemu's own runtime file; a file older than the process (a leftover of an
// earlier process with that PID) does not count.
func TestRuntimeAvdDir(t *testing.T) {
	self, ok := win.FindProcess(uint32(os.Getpid()))
	if !ok || self.Created == 0 {
		t.Fatal("cannot read our own process")
	}
	dir := testutil.TempDir(t)
	path := filepath.Join(dir, "pid_"+strconv.Itoa(os.Getpid())+".ini")
	if got := RuntimeAvdDir(dir, self); got != "" {
		t.Errorf("no file: %q", got)
	}
	write := func(text string) {
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("avd.name=mas_3\r\n avd.dir = D:\\ModAVD\\avd\\mas_3.avd \r\nport.serial=20030\r\n")
	if got := RuntimeAvdDir(dir, self); got != `D:\ModAVD\avd\mas_3.avd` {
		t.Errorf("current file: %q", got)
	}
	old := self.StartedAt().Add(-time.Hour)
	if err := os.Chtimes(path, old, old); err != nil {
		t.Fatal(err)
	}
	if got := RuntimeAvdDir(dir, self); got != "" {
		t.Errorf("file older than the process: %q", got)
	}
	write("avd.name=mas_3\nport.serial=20030\n")
	if got := RuntimeAvdDir(dir, self); got != "" {
		t.Errorf("file without avd.dir: %q", got)
	}
	// another process's file in the same directory is not ours
	other := win.Process{PID: self.PID + 4, Created: self.Created}
	write("avd.dir=D:\\ModAVD\\avd\\mas_3.avd\n")
	if got := RuntimeAvdDir(dir, other); got != "" {
		t.Errorf("another PID: %q", got)
	}
}

// TestRuntimeAvdDirDiscoveryDir: otherRootInstance reads the directory adb.QemuBelongsTo reads
// (adb.EmulatorDiscoveryDir: under LOCALAPPDATA, TEMP never matters), so both see the same runtime file.
func TestRuntimeAvdDirDiscoveryDir(t *testing.T) {
	local := testutil.TempDir(t)
	t.Setenv("LOCALAPPDATA", local)
	t.Setenv("TEMP", testutil.TempDir(t))
	t.Setenv("TMP", testutil.TempDir(t))
	want := filepath.Join(local, "Temp", "avd", "running")
	if got := adb.EmulatorDiscoveryDir(); got != want {
		t.Fatalf("EmulatorDiscoveryDir = %q, want %q", got, want)
	}
	self, ok := win.FindProcess(uint32(os.Getpid()))
	if !ok {
		t.Fatal("cannot read our own process")
	}
	if err := os.MkdirAll(want, 0o755); err != nil {
		t.Fatal(err)
	}
	ini := filepath.Join(want, "pid_"+strconv.Itoa(os.Getpid())+".ini")
	if err := os.WriteFile(ini, []byte("avd.dir=D:\\ModAVD\\avd\\mas_3.avd\r\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := RuntimeAvdDir(adb.EmulatorDiscoveryDir(), self); got != `D:\ModAVD\avd\mas_3.avd` {
		t.Errorf("RuntimeAvdDir in the discovery dir = %q", got)
	}
}
