//go:build windows

package emu

import (
	"bufio"
	"context"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"modavd/internal/adb"
	"modavd/internal/engine"
	"modavd/internal/errs"
	"modavd/internal/host"
	"modavd/internal/jsonord"
	"modavd/internal/root"
	"modavd/internal/win"
)

// nextRuntimeIni is a real new-engine runtime file (the gRPC token is fake):
// adb %d, console %d, avd.dir %s, gRPC %d.
const nextRuntimeIni = "port.adb=%d\nlauncher.dir=E:\\x\\engine\\emulator\nemulator.version=37.1.11\n" +
	"port.serial=%d\nemulator.build=redacted\navd.id=next299w\navd.name=next299w\n" +
	"cmdline=\"qemu-system-x86_64\" \"@dummy\"  \"-grpc-use-token\"\n" +
	"avd.dir=%s\ngrpc.port=%d\ngrpc.allowlist=E:\\x\\engine\\emulator\\lib\\emulator_access.json\n" +
	"grpc.token=SECRET-TOKEN-1234\n"

// fakeProcessAt is a process whose start time is at; nothing real is behind it
// (the claiming code only reads PID, creation time and the runtime file).
func fakeProcessAt(pid uint32, at time.Time) host.Process {
	ft := syscall.NsecToFiletime(at.UnixNano())
	return host.Process{PID: pid, Name: "qemu-system-x86_64.exe",
		Created: uint64(ft.HighDateTime)<<32 | uint64(ft.LowDateTime)}
}

func writeNextRuntime(t *testing.T, dir string, pid uint32, body string, written time.Time) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, fmt.Sprintf("pid_%d.ini", pid))
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, written, written); err != nil {
		t.Fatal(err)
	}
}

// nextInstance creates a next instance (files only) and returns its index.
func nextInstance(t *testing.T, m *Manager) int {
	t.Helper()
	t.Setenv(engine.PreviewEnv, "1")
	spec, ok := engine.For(engine.Next)
	if !ok {
		t.Skip("the new engine is Windows-only")
	}
	if err := os.MkdirAll(filepath.Join(m.Root.RuntimeSDK(), spec.ImageSysdir), 0o755); err != nil {
		t.Fatal(err)
	}
	writeNextEngine(t, m.Root, spec)
	i := 6
	if _, err := m.Create(context.Background(), CreateRequest{Engine: engine.Next, Index: &i, filesOnly: true}); err != nil {
		t.Fatal(err)
	}
	return i
}

// TestScanQemuNextRuntimeOnly: the new engine is found by its runtime file
// alone - no command line is read - and only while the process it names is in
// the process table.
func TestScanQemuNextRuntimeOnly(t *testing.T) {
	m, _ := opsTestManager(t)
	i := nextInstance(t, m)
	now := time.Now()
	p := fakeProcessAt(4242, now.Add(-time.Minute))
	writeNextRuntime(t, adb.NextDiscoveryDir(m.Root), p.PID,
		fmt.Sprintf(nextRuntimeIni, 31181, 31180, filepath.Join(m.Root.AvdHome(), root.AvdName(i)+".avd"), 31182), now)

	saved := listQemuProcesses
	t.Cleanup(func() { listQemuProcesses = saved })
	listQemuProcesses = func() ([]host.Process, error) { return []host.Process{p}, nil }
	found, err := scanQemuOf([]*root.Root{m.Root}, []int{i})
	if err != nil || found[i].PID != p.PID {
		t.Fatalf("scanQemuOf = %v, %v; want %d", found, err, p.PID)
	}

	// The PID is gone from the process table: the runtime file alone is not enough.
	listQemuProcesses = func() ([]host.Process, error) { return nil, nil }
	if found, err = scanQemuOf([]*root.Root{m.Root}, []int{i}); err != nil || len(found) != 0 {
		t.Fatalf("scan without the process = %v, %v", found, err)
	}
}

// TestStatusNextPortsFromRuntime: a running next instance reports the PID and
// the ports its runtime file names, not the plan's.
func TestStatusNextPortsFromRuntime(t *testing.T) {
	m, _ := opsTestManager(t)
	i := nextInstance(t, m)
	now := time.Now()
	p := fakeProcessAt(4242, now.Add(-time.Minute))
	writeNextRuntime(t, adb.NextDiscoveryDir(m.Root), p.PID,
		fmt.Sprintf(nextRuntimeIni, 31181, 31180, filepath.Join(m.Root.AvdHome(), root.AvdName(i)+".avd"), 31182), now)

	in, err := m.instance(i)
	if err != nil {
		t.Fatal(err)
	}
	booted := false
	info := m.instanceInfo(context.Background(), in, &p, &booted)
	if info.PID != 4242 || info.Ports != (Ports{Console: 31180, Adb: 31181, Grpc: 31182}) ||
		info.Serial != "emulator-31180" || info.AdbAddress != "127.0.0.1:31181" ||
		info.Screencap.Shm != "SHM_videmulator31180" {
		t.Fatalf("info = %+v", info)
	}
	if info.Engine != "next" || info.Window {
		t.Errorf("engine/window = %q/%v", info.Engine, info.Window)
	}
}

// TestStartNextAdoptsHeadless: a start of a running next instance adopts it,
// runs the next after-boot setup and reports that the window program could not
// be started (this root has no fishtank.exe): the instance stays up headless.
func TestStartNextAdoptsHeadless(t *testing.T) {
	r, _ := portPlanRoot(t)
	m := New(r, nil)
	m.ADB.Exec = fakeAdbInProcess
	ctx := context.Background()
	i := nextInstance(t, m)
	writeTestFile(t, filepath.Join(m.Root.AvdHome(), root.AvdName(i)+".avd", "modavd.toml"), "[guest]\nnext_kernelsu = \"off\"\n")
	q := fakeQemu(t, filepath.Join(r.Dir, "fakeq"), i, 21060, false, "")

	savedFind, savedWaitFind, savedScan, savedGuest := startFindQemu, waitBootFindQemu, qemuScan, guestBootRead
	t.Cleanup(func() {
		startFindQemu, waitBootFindQemu, qemuScan, guestBootRead = savedFind, savedWaitFind, savedScan, savedGuest
	})
	startFindQemu = func(*Manager, int) (host.Process, bool, error) { return q, true, nil }
	waitBootFindQemu = func(*Manager, int) (host.Process, bool, error) { return q, true, nil }
	qemuScan = func([]int) map[int]host.Process { return map[int]host.Process{i: q} }
	guestBootRead = func(int, bool) (bool, string, bool) { return true, "", false }

	res, err := m.Start(ctx, i, StartOptions{Window: true, NoBridge: true, Timeout: time.Minute})
	if errs.CodeOf(err) == errs.Busy {
		t.Skipf("ports of instance %d are in use on this machine: %v", i, err)
	}
	if err != nil {
		t.Fatal(err)
	}
	if res.Launched || res.Instance.Window {
		t.Errorf("adopted as launched/windowed: %+v", res)
	}
	warned := false
	for _, w := range res.Warnings {
		warned = warned || strings.Contains(w, "窗口程序")
	}
	if !warned {
		t.Errorf("no warning that the window program did not start: %q", res.Warnings)
	}
	if meta := m.Root.InstanceMeta(i); !jsonTruthy(meta.Get("initialized")) {
		t.Error("the next after-boot setup did not initialize the instance")
	}
}

// TestStopNextConsoleKO: the console's reply does not decide the stop. A KO
// ("KO: Deadline Exceeded" was seen while the engine exited normally) with the
// process gone is a success; a KO with the process still there is a failure.
func TestStopNextConsoleKO(t *testing.T) {
	for _, exits := range []bool{true, false} {
		t.Run(fmt.Sprintf("exits=%v", exits), func(t *testing.T) {
			m, _ := opsTestManager(t)
			i := 6
			if err := m.Root.UpdateInstanceMeta(i, map[string]*jsonord.Value{
				root.InstanceEngineKey: jsonord.NewString(string(engine.Next)),
			}); err != nil {
				t.Fatal(err)
			}
			exe := filepath.Join(t.TempDir(), "qemu-system-x86_64.exe")
			copyTestExe(t, exe)
			p := startFake(t, exe, "qemu", 0)

			console := m.Root.Ports().Console(i)
			if _, up, _ := win.ListenerPID(console); up {
				t.Skipf("port %d is in use on this machine", console)
			}
			ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", console))
			if err != nil {
				t.Skipf("cannot listen on the console port: %v", err)
			}
			defer ln.Close()
			proc, err := os.FindProcess(int(p.PID))
			if err != nil {
				t.Fatal(err)
			}
			go serveConsoleOnce(ln, exits, proc)

			ops := m.stopOpsFor(context.Background(), i, p)
			reason := ops.graceful(2 * time.Second)
			if exits && reason != "" {
				t.Errorf("the process exited but the stop failed: %q", reason)
			}
			if !exits && (reason == "" || !strings.Contains(reason, "没有自己退出")) {
				t.Errorf("the process is still there but the stop succeeded: %q (alive %v)", reason, p.Alive())
			}
		})
	}
}

// serveConsoleOnce plays the emulator console for one connection: OK banner,
// then a KO for "kill" (killing the process when end), OK for anything else.
func serveConsoleOnce(ln net.Listener, end bool, proc *os.Process) {
	conn, err := ln.Accept()
	if err != nil {
		return
	}
	defer conn.Close()
	fmt.Fprint(conn, "Android Console: type 'help' for a list of commands\r\nOK\r\n")
	br := bufio.NewReader(conn)
	for {
		line, err := br.ReadString('\n')
		if err != nil {
			return
		}
		cmd := strings.TrimSpace(line)
		switch {
		case cmd == "kill":
			fmt.Fprint(conn, "KO: Deadline Exceeded\r\n")
			if end {
				proc.Kill()
			}
			return
		case cmd == "quit":
			return
		default: // auth <token>, help, ...
			fmt.Fprint(conn, "OK\r\n")
		}
	}
}
