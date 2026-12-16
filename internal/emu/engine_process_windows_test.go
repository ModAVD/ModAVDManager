//go:build windows

package emu

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"modavd/internal/adb"
	"modavd/internal/engine"
	"modavd/internal/errs"
	"modavd/internal/host"
	"modavd/internal/root"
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

// Exercise Stop with the new engine's runtime ports, a fake adb and a console
// that replies KO even when its kill succeeds. Only the process exit counts.
func TestStopNext(t *testing.T) {
	normal := []string{"get-state", guestHomeCommand, "sync", guestShutdownCommand, guestShutdownProbe}
	for _, tc := range []struct {
		name, method   string
		commands       []string
		synced, resend bool
	}{
		{"Android shuts down", "graceful", normal, true, false},
		{"resend before shutdown", "graceful", append(slices.Clone(normal), guestShutdownCommand, guestShutdownProbe), true, true},
		{"Android hangs", "sync_kill", append(slices.Clone(normal), "sync"), true, false},
		{"both syncs and console fail", "sync_kill+terminate", append(slices.Clone(normal), "sync"), false, false},
		{"still launching", "launching_kill", nil, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, _ := portPlanRoot(t)
			m := New(r, nil)
			i := nextInstance(t, m)
			ln, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			defer ln.Close()
			console := ln.Addr().(*net.TCPAddr).Port
			p := fakeQemu(t, filepath.Join(r.Dir, "fakeq"), i, console, false, "")
			writeNextRuntime(t, adb.NextDiscoveryDir(r), p.PID, fmt.Sprintf(nextRuntimeIni,
				console+1, console, filepath.Join(r.AvdHome(), root.AvdName(i)+".avd"), console+2), time.Now())
			proc, err := os.FindProcess(int(p.PID))
			if err != nil {
				t.Fatal(err)
			}
			defer proc.Release()
			terminate := tc.method == "sync_kill+terminate"
			killed := make(chan bool, 1)
			go func() { killed <- serveConsoleOnce(ln, !terminate, proc) }()

			launching := tc.method == "launching_kill"
			if launching {
				for _, kind := range []string{"start", "boot"} {
					l, ok, err := m.tryOperationLock(i, kind)
					if err != nil || !ok {
						t.Fatalf("lock %s: %v %v", kind, ok, err)
					}
					defer l.Unlock()
				}
			}
			savedScan, savedOps, savedWait := qemuScan, stopOpsOf, homeWait
			t.Cleanup(func() { qemuScan, stopOpsOf, homeWait = savedScan, savedOps, savedWait })
			homeWait = 20 * time.Millisecond
			setResend(t, 1, 10*time.Millisecond)
			qemuScan = func([]int) map[int]host.Process {
				if launching {
					launching = false // qemu appears during the wait for the start
					return nil
				}
				return map[int]host.Process{i: p}
			}
			// Shorten the waits for a hung guest and a console that cannot end it.
			if strings.HasPrefix(tc.method, "sync_kill") {
				stopOpsOf = func(mm *Manager, ctx context.Context, i int, q host.Process) stopOps {
					ops := savedOps(mm, ctx, i, q)
					graceful, kill := ops.graceful, ops.consoleKill
					ops.graceful = func(d time.Duration) string {
						started := time.Now()
						why := graceful(min(d, time.Second))
						if time.Since(started) < time.Second {
							t.Error("fell back before the shutdown window expired")
						}
						return why
					}
					if terminate {
						ops.consoleKill = func(d time.Duration) error { return kill(min(d, time.Second)) }
					}
					return ops
				}
			}

			var commands []string
			var homeAt time.Time
			probes := 0
			target := []string{"-P", strconv.Itoa(r.AdbServerPort()), "-s", fmt.Sprintf("emulator-%d", console)}
			t.Setenv(fakeAdbHomeEnv, "app")
			m.ADB.Exec = func(ctx context.Context, args []string, out, stderr io.Writer) int {
				if len(args) < 5 || !slices.Equal(args[:4], target) ||
					(args[4] != "get-state" && args[4] != "shell") {
					t.Fatalf("unexpected adb call: %q", args)
				}
				cmd := args[len(args)-1]
				commands = append(commands, cmd)
				switch cmd {
				case guestHomeCommand:
					homeAt = time.Now()
				case "sync":
					if time.Since(homeAt) < homeWait {
						t.Error("did not wait for the foreground app")
					}
					if terminate {
						return 1
					}
				case guestShutdownProbe:
					probes++
					if tc.resend && probes == 1 {
						fmt.Fprint(out, probeOut("", "").Out)
						return 0
					}
					fmt.Fprint(out, probeOut("0userrequested", "").Out)
					if tc.method == "graceful" {
						// qemu is still alive after the probe. Stop must wait for it.
						time.AfterFunc(100*time.Millisecond, func() { proc.Kill() })
					}
					return 0
				}
				return fakeAdbInProcess(ctx, args, out, stderr)
			}

			w := windowProgramFor(i, time.Now())
			validWindowRecord(t, m, i, w, console, p)
			settled := false
			(&windowFakes{waited: func(got host.Process, d time.Duration) bool {
				settled = got == w && !p.Alive() && d == windowProgramExitWait
				return true
			}}).install(t)
			res, err := m.Stop(context.Background(), i, StopOptions{expect: &p})
			if err != nil || res.Method != tc.method || res.Synced != tc.synced || res.Process != p {
				t.Fatalf("Stop = %+v, %v", res, err)
			}
			if !slices.Equal(commands, tc.commands) {
				t.Errorf("adb commands = %q, want %q", commands, tc.commands)
			}
			ln.Close()
			if got := <-killed; got != (tc.method != "graceful") {
				t.Errorf("console kill = %v for %s", got, tc.method)
			}
			if _, ok := m.readWindowRecord(i); ok || !settled {
				t.Error("window program was not settled after qemu exited")
			}
		})
	}
}

// serveConsoleOnce plays the emulator console for one connection: OK banner,
// then a KO for "kill" (killing the process when end), OK for anything else.
func serveConsoleOnce(ln net.Listener, end bool, proc *os.Process) bool {
	conn, err := ln.Accept()
	if err != nil {
		return false
	}
	defer conn.Close()
	fmt.Fprint(conn, "Android Console: type 'help' for a list of commands\r\nOK\r\n")
	br := bufio.NewReader(conn)
	for {
		line, err := br.ReadString('\n')
		if err != nil {
			return false
		}
		cmd := strings.TrimSpace(line)
		switch {
		case cmd == "kill":
			fmt.Fprint(conn, "KO: Deadline Exceeded\r\n")
			if end {
				proc.Kill()
			}
			return true
		case cmd == "quit":
			return false
		default: // auth <token>, help, ...
			fmt.Fprint(conn, "OK\r\n")
		}
	}
}
