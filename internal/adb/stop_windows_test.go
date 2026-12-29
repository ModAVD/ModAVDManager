package adb_test

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"modavd/internal/adb"
	"modavd/internal/avd"
	"modavd/internal/emu"
	"modavd/internal/host"
	"modavd/internal/root"
)

// A real process and a private discovery record let Stop use its normal
// process scan and termination path. Only the two SDK binaries are fakes.
func startTestQemu(t *testing.T, c *adb.Client, i int) int {
	t.Helper()
	r := c.Root
	if _, err := avd.Create(r, i, avd.CreateOptions{MemoryMB: 4096, CPU: 4, FPS: 60, DataPartitionGB: 64}); err != nil {
		t.Fatal(err)
	}
	t.Setenv("LOCALAPPDATA", r.Dir)
	dir := adb.EmulatorDiscoveryDir()
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	exe := filepath.Join(r.Dir, "qemu-system-x86_64.exe")
	if _, err := os.Stat(exe); os.IsNotExist(err) {
		if err := os.Link(r.AdbExe(), exe); err != nil {
			t.Fatal(err)
		}
	}
	ports := r.Ports()
	cmd := exec.Command(exe, "-avd", root.AvdName(i), "-ports", fmt.Sprintf("%d,%d", ports.Console(i), ports.Adb(i)))
	cmd.Env = append(os.Environ(), "MODAVD_FAKE_ADB=qemu")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	pid := cmd.Process.Pid
	record := filepath.Join(dir, fmt.Sprintf("pid_%d.ini", pid))
	if err := os.WriteFile(record, []byte("avd.dir="+r.InstanceDir(i)+"\r\n"), 0600); err != nil {
		t.Fatal(err)
	}
	registerDevice(t, c, i)
	return pid
}

func registerDevice(t *testing.T, c *adb.Client, i int) {
	t.Helper()
	if up, err := c.EnsureServer(t.Context(), 10*time.Second); err != nil || !up {
		t.Fatalf("EnsureServer: %v %v", up, err)
	}
	if err := adb.Register(t.Context(), c.Root.AdbServerPort(), c.Root.Ports().Adb(i), time.Second); err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(3 * time.Second); time.Now().Before(deadline); {
		if adb.StopTestRegistered(t, c, i) {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("instance %d did not register", i)
}

func stopTestQemu(t *testing.T, c *adb.Client, i, pid int) *emu.StopResult {
	t.Helper()
	res, err := emu.New(c.Root, c.Log).Stop(t.Context(), i, emu.StopOptions{Force: true})
	if err != nil || res.Method != "force" || res.PID != pid {
		t.Fatalf("stop %d (pid %d): %+v %v", i, pid, res, err)
	}
	return res
}

func TestStopLastPrivateADB(t *testing.T) {
	c, reset := adb.NewStopTestADB(t)
	first := startTestQemu(t, c, 0)
	last := startTestQemu(t, c, 1)
	server, ok := host.FindProcess(c.ServerPID())
	if !ok {
		t.Fatal("missing private adb before stop")
	}
	stopTestQemu(t, c, 0, first)
	if c.ServerPID() != server.PID || !adb.StopTestRegistered(t, c, 1) ||
		c.GetState(t.Context(), c.Root.Ports().Serial(1), 5*time.Second) != "device" {
		t.Fatal("stopping one of two instances broke the other instance")
	}
	stopTestQemu(t, c, 1, last)
	exited := server.Wait(3 * time.Second)
	if pid, up, err := host.ListenerPID(c.Root.AdbServerPort()); err != nil || up || !exited {
		t.Fatalf("private adb after stop: pid %d exited=%v, listener=%d up=%v err=%v", server.PID, exited, pid, up, err)
	}
	reset() // never reuse a registration from the previous process
	registerDevice(t, c, 0)
}

func TestStopWhilePrivateADBBusy(t *testing.T) {
	for _, kind := range []string{"start", "create"} {
		t.Run(kind, func(t *testing.T) {
			c, _ := adb.NewStopTestADB(t)
			pid := startTestQemu(t, c, 0)
			server := c.ServerPID()
			lock, ok, err := host.TryLock(filepath.Join(c.Root.AvdHome(), "."+root.AvdName(1)+"."+kind+".lock"))
			if err != nil || !ok {
				t.Fatalf("lock: %v %v", ok, err)
			}
			defer lock.Unlock()
			stopTestQemu(t, c, 0, pid)
			if server == 0 || c.ServerPID() != server {
				t.Fatal("private server stopped during " + kind)
			}
			registerDevice(t, c, 1)
		})
	}
}

func TestStopPrivateADBFailure(t *testing.T) {
	c, _ := adb.NewStopTestADB(t)
	pid := startTestQemu(t, c, 0)
	t.Setenv("MODAVD_FAKE_ADB_IGNORE_KILL", "1")
	res := stopTestQemu(t, c, 0, pid)
	if c.ServerPID() == 0 || !strings.Contains(strings.Join(res.Warnings, "\n"), "kill-server") {
		t.Fatalf("missing warning about surviving server: %q", res.Warnings)
	}
}
