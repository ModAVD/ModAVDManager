//go:build windows

package adb

// A stand-in adb.exe, so PrepareForClose and Reregister can be tested without a real adb server or emulator: this test
// binary, copied to <root>\sdk\platform-tools\adb.exe (the listener check wants a process named adb.exe), runs as
//   - the server (MODAVD_FAKE_ADB=server): listens on MODAVD_FAKE_ADB_PORT and records each "host:emulator:<port>"
//     it is sent in the state file;
//   - the client (MODAVD_FAKE_ADB=client, reaching it through Client.Env): "start-server" starts the server detached,
//     "get-state" answers "device" once the state file has the serial (registered, or preset), else real adb's
//     "device not found" error.
//
// The server port is a free ephemeral one; the test refuses to go on unless the root reads it back exactly, so no
// real adb server (5037, 20049, 20050, 20089) is ever involved.

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"modavd/internal/errs"
	"modavd/internal/logx"
	"modavd/internal/root"
	"modavd/internal/win"
)

const (
	fakeAdbModeEnv       = "MODAVD_FAKE_ADB"
	fakeAdbStateEnv      = "MODAVD_FAKE_ADB_STATE"
	fakeAdbPortEnv       = "MODAVD_FAKE_ADB_PORT"
	fakeAdbIgnoreKillEnv = "MODAVD_FAKE_ADB_IGNORE_KILL" // kill-server answers 0 but leaves the server running
)

func TestMain(m *testing.M) {
	switch os.Getenv(fakeAdbModeEnv) {
	case "server":
		os.Exit(fakeAdbServer())
	case "client":
		os.Exit(fakeAdbClient(os.Args[1:]))
	case "qemu":
		time.Sleep(time.Minute) // test QEMU, stopped by Manager.Stop
		os.Exit(0)
	}
	os.Exit(m.Run())
}

var fakeStateMu sync.Mutex

func appendState(path, line string) {
	fakeStateMu.Lock()
	defer fakeStateMu.Unlock()
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return
	}
	defer f.Close()
	fmt.Fprintln(f, line)
}

func stateLines(path string) []string {
	b, _ := os.ReadFile(path)
	return strings.Fields(strings.ReplaceAll(string(b), "\n", " "))
}

func fakeAdbServer() int {
	ln, err := net.Listen("tcp", "127.0.0.1:"+os.Getenv(fakeAdbPortEnv))
	if err != nil {
		return 1
	}
	// Let this server's start-server client exit even if the test immediately stops the listener.
	if _, err := os.Stdout.Write([]byte{1}); err != nil {
		return 1
	}
	os.Stdout.Close()
	state := os.Getenv(fakeAdbStateEnv)
	go func() { // never outlive the test by much
		time.Sleep(2 * time.Minute)
		os.Exit(0)
	}()
	for {
		conn, err := ln.Accept()
		if err != nil {
			return 1
		}
		go func() {
			defer conn.Close()
			conn.SetReadDeadline(time.Now().Add(5 * time.Second))
			msg, err := readHexPrefixed(conn)
			if err != nil {
				return
			}
			if msg == "host:version" {
				// What adbProbe asks before every adb run. Unanswered, each run waited out adbProbeTimeout (500 ms)
				// and the offline tries below no longer fitted offlineRecoverWait on a slow machine.
				fmt.Fprint(conn, "OKAY00040029")
				return
			}
			if msg == "host:devices" { // the serials registered with this server (ShareWithScriptServer)
				var list strings.Builder
				for _, line := range stateLines(state) {
					if p, ok := strings.CutPrefix(line, "on:"+os.Getenv(fakeAdbPortEnv)+":"); ok {
						n, _ := strconv.Atoi(p)
						fmt.Fprintf(&list, "emulator-%d\tdevice\n", n-1)
					}
				}
				fmt.Fprintf(conn, "OKAY%04x%s", list.Len(), list.String())
				return
			}
			if id, ok := strings.CutPrefix(msg, "host-serial:"); ok && strings.HasSuffix(id, ":get-state") {
				serial := strings.TrimSuffix(id, ":get-state")
				if state := fakeDeviceState(serial); state != "" {
					fmt.Fprintf(conn, "OKAY%04x%s", len(state), state)
				} else {
					msg := "device '" + serial + "' not found"
					fmt.Fprintf(conn, "FAIL%04x%s", len(msg), msg)
				}
				return
			}
			if port, ok := strings.CutPrefix(msg, "host:emulator:"); ok {
				appendState(state, "registered:"+port)
				appendState(state, "on:"+os.Getenv(fakeAdbPortEnv)+":"+port)
			}
			io.Copy(io.Discard, conn) // Register closes the connection itself
		}()
	}
}

func fakeAdbClient(args []string) int {
	var port, serial string
	for len(args) >= 2 && (args[0] == "-P" || args[0] == "-s") {
		if args[0] == "-P" {
			port = args[1]
		} else {
			serial = args[1]
		}
		args = args[2:]
	}
	if len(args) == 0 {
		return 1
	}
	switch args[0] {
	case "shell":
		if slices.Equal(args, []string{"shell", "sync"}) && fakeDeviceState(serial) == "device" {
			return 0
		}
		if !slices.Equal(args, []string{"shell", "getprop", "sys.boot_completed"}) {
			return 1
		}
		if fakeDeviceState(serial) != "device" {
			fmt.Fprintf(os.Stderr, "error: device '%s' not found\n", serial)
			return 1
		}
		fmt.Println("1")
		return 0
	case "start-server":
		exe, err := os.Executable()
		if err != nil {
			return 1
		}
		cmd := exec.Command(exe)
		cmd.Env = append(os.Environ(), fakeAdbModeEnv+"=server", fakeAdbPortEnv+"="+port)
		ready, err := cmd.StdoutPipe()
		if err != nil {
			return 1
		}
		defer ready.Close()
		if err := cmd.Start(); err != nil {
			return 1
		}
		defer cmd.Process.Release()
		// The listener can be gone before a TCP poll, leaving this client holding adb.exe through cleanup.
		// A byte or EOF belongs to the child we started, not whoever happens to own this port now.
		timer := time.AfterFunc(5*time.Second, func() { ready.Close() })
		defer timer.Stop()
		var ack [1]byte
		if _, err := io.ReadFull(ready, ack[:]); err != nil || ack[0] != 1 {
			return 1
		}
		return 0
	case "get-state":
		appendState(os.Getenv(fakeAdbStateEnv), "asked:"+serial) // lets a test wait for polls after a registration
		switch fakeDeviceState(serial) {
		case "device":
			fmt.Println("device")
			return 0
		case "offline":
			fmt.Fprintln(os.Stderr, "error: device offline")
			return 1
		}
		fmt.Fprintf(os.Stderr, "error: device '%s' not found\n", serial)
		return 1
	case "kill-server": // like adb: the server of -P <port> ends, nothing is printed
		if path := os.Getenv("MODAVD_FAKE_ADB_IDLE_LOCK"); path != "" {
			if held, err := win.ExclusiveLockHeld(path); err != nil || !held {
				fmt.Fprintln(os.Stderr, "cleanup released the root lock before kill-server")
				return 1
			}
		}
		if os.Getenv(fakeAdbIgnoreKillEnv) != "" {
			return 0 // a server that does not go away
		}
		exe, err := os.Executable()
		if err != nil {
			return 1
		}
		n, _ := strconv.Atoi(port)
		if pid, up, err := win.ListenerPID(n); err == nil && up {
			if p, ok := fakeServerProcess(pid, exe); ok {
				p.Kill()
				p.Wait(5 * time.Second)
			}
		}
		return 0
	case "reconnect": // the server drops serial's connection; an emulator's does not come back by itself
		appendState(os.Getenv(fakeAdbStateEnv), "kicked:"+serial)
		fmt.Printf("reconnecting %s [offline]\n", serial)
		return 0
	case "partial-hang": // a command that gives some output, then hangs (RunOptions.Stdout)
		fmt.Println("first half")
		time.Sleep(30 * time.Second)
		return 0
	case "partial-fail": // some output, a message on stderr, exit code 3
		fmt.Println("what came")
		fmt.Fprintln(os.Stderr, "boom")
		return 3
	}
	return 1
}

// fakeDeviceState is what the fake server has of serial, by the state file read in order (the last line about it
// wins): "device:<serial>" and "offline:<serial>" preset it, "kicked:<serial>" (reconnect) drops it, and a
// "registered:<adb port>" adds it as device, or as offline when the file has "adbd-down:<serial>" (adbd does not
// answer). "" when the server does not have it.
func fakeDeviceState(serial string) string {
	console, _ := strconv.Atoi(strings.TrimPrefix(serial, "emulator-"))
	lines := stateLines(os.Getenv(fakeAdbStateEnv))
	registered := "device"
	if slices.Contains(lines, "adbd-down:"+serial) {
		registered = "offline"
	}
	state := ""
	for _, line := range lines {
		switch line {
		case "device:" + serial:
			state = "device"
		case "offline:" + serial:
			state = "offline"
		case "kicked:" + serial:
			state = ""
		case "registered:" + strconv.Itoa(console+1):
			state = registered
		}
	}
	return state
}

func (f *fakeAdb) kicked() []string {
	var out []string
	for _, line := range stateLines(f.state) {
		if strings.HasPrefix(line, "kicked:") {
			out = append(out, line)
		}
	}
	return out
}

type fakeAdb struct {
	c     *Client
	logs  *logCollector
	state string
	port  int
}

func (f *fakeAdb) registered() []string {
	var out []string
	for _, line := range stateLines(f.state) {
		if strings.HasPrefix(line, "registered:") {
			out = append(out, line)
		}
	}
	return out
}

// reset sets the state file to lines and forgets the log so far.
func (f *fakeAdb) reset(t *testing.T, lines ...string) {
	t.Helper()
	if err := os.WriteFile(f.state, []byte(strings.Join(append(lines, ""), "\n")), 0o644); err != nil {
		t.Fatal(err)
	}
	f.logs.mu.Lock()
	f.logs.msgs = nil
	f.logs.mu.Unlock()
}

// Never end a real adb if a different process won the test port.
func fakeServerProcess(pid uint32, exe string) (win.Process, bool) {
	p, ok := win.FindProcess(pid)
	if !ok || !isAdbName(p.Name) {
		return win.Process{}, false
	}
	path, err := p.ImagePath()
	return p, err == nil && samePath(path, exe)
}

func (f *fakeAdb) killServer(t *testing.T) {
	t.Helper()
	pid, up, err := win.ListenerPID(f.port)
	if err != nil || !up {
		return
	}
	if p, ok := fakeServerProcess(pid, f.c.Root.AdbExe()); ok {
		p.Kill()
		p.Wait(5 * time.Second)
	}
}

// newFakeAdb is a root whose private server is the fake adb on a free port.
func newFakeAdb(t *testing.T) *fakeAdb {
	t.Helper()
	dir := tempDir(t)
	port := freePort(t)
	script := freePort(t)
	if script == port {
		t.Skip("the test needs two different adb ports")
	}
	for _, p := range []int{port, script} {
		if p == 5037 || p == root.DefaultAdbServerPort || p == root.DefaultScriptAdbServerPort || p == 20089 ||
			(p >= 20000 && p <= 20099) {
			t.Skipf("free port %d is one of the reserved ones", p)
		}
	}
	meta := fmt.Sprintf(`{"adbServerPort": %d, "scriptAdbServerPort": %d}`, port, script)
	if err := os.WriteFile(filepath.Join(dir, root.MetadataFile), []byte(meta), 0o644); err != nil {
		t.Fatal(err)
	}
	r, err := root.New(dir)
	if err != nil {
		t.Fatal(err)
	}
	if got := r.AdbServerPort(); got != port {
		t.Fatalf("测试根目录的 adbServerPort 读成了 %d（应为 %d），不往下测", got, port)
	}
	if got := r.ScriptAdbServerPort(); got != script {
		t.Fatalf("script port changed from %d to %d", script, got)
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(self)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(r.AdbExe()), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(r.AdbExe(), b, 0o755); err != nil {
		t.Fatal(err)
	}
	f := &fakeAdb{logs: &logCollector{}, state: filepath.Join(dir, "fake-adb-state.txt"), port: port}
	f.reset(t)
	t.Setenv(fakeAdbModeEnv, "client")
	t.Setenv(fakeAdbStateEnv, f.state)
	f.c = New(r, logx.New(f.logs.sink))
	t.Cleanup(func() { f.killServer(t) })
	return f
}

// NewStopTestADB shares the existing fixture with the external Manager tests
// without making the adb package import emu.
func NewStopTestADB(t *testing.T) (*Client, func()) {
	t.Helper()
	f := newFakeAdb(t)
	r := f.c.Root
	script := r.ScriptAdbServerPort()
	for n := range 100 {
		base := 22000 + ((os.Getpid()+n)%100)*100
		ports := root.PortPlan{Base: base}.InstancePorts()
		if ports[f.port] || ports[script] {
			continue
		}
		check := append(slices.Collect(maps.Keys(ports)), f.port, script)
		if busy, err := win.BusyPorts(check); err != nil || len(busy) > 0 {
			continue
		}
		meta := fmt.Sprintf(`{"portBase":%d,"adbServerPort":%d,"scriptAdbServerPort":%d,"shareDefaultAdbServer":false}`, base, f.port, script)
		if err := os.WriteFile(filepath.Join(r.Dir, root.MetadataFile), []byte(meta), 0600); err != nil {
			t.Fatal(err)
		}
		if r.Ports().Base != base || r.AdbServerPort() != f.port || r.ScriptAdbServerPort() != script || r.CheckPorts() != nil {
			t.Fatal("unexpected private test port plan")
		}
		t.Setenv("MODAVD_FAKE_ADB_IDLE_LOCK", filepath.Join(r.AvdHome(), ".adb-idle.lock"))
		return f.c, func() { f.reset(t) }
	}
	t.Skip("no free test port plan")
	return nil, nil
}

// StopTestRegistered asks the running server itself. An adb client could
// start a new one and hide the disappearance of the original listener.
func StopTestRegistered(t *testing.T, c *Client, i int) bool {
	devices, err := serverDevices(t.Context(), c.Root.AdbServerPort(), time.Second)
	return err == nil && slices.Contains(devices, c.Root.Ports().Serial(i))
}

// stubQemu makes qemuOnAdbPort answer with p / ok and record its calls.
func stubQemu(t *testing.T, p win.Process, ok bool) *[]int {
	t.Helper()
	var calls []int
	var mu sync.Mutex
	qemuOnAdbPort = func(r *root.Root, console int) (win.Process, bool) {
		mu.Lock()
		calls = append(calls, console)
		mu.Unlock()
		if r == nil {
			t.Errorf("qemuOnAdbPort without a root")
		}
		return p, ok
	}
	t.Cleanup(func() { qemuOnAdbPort = QemuOnAdbPort })
	return &calls
}

// The fake server never answers host:transport. A bounded direct query must
// fall back to adb.exe, including its normal check for a missing device.
func TestBootStatusCommandFallback(t *testing.T) {
	f := newFakeAdb(t)
	serial := f.c.Root.Ports().Serial(0)
	calls := stubQemu(t, win.Process{}, false)
	f.reset(t, "device:"+serial)
	for _, reregister := range []bool{true, false} {
		if booted, answered := f.c.BootStatus(t.Context(), serial, 5*time.Second, reregister); !booted || !answered {
			t.Fatalf("lost the command result after a silent shell-v2 service (reregister=%v)", reregister)
		}
	}
	f.reset(t)
	if booted, answered := f.c.BootStatus(t.Context(), serial, 5*time.Second, false); booted || answered {
		t.Fatal("missing guest answered during launch")
	}
	if len(*calls) != 0 || len(f.registered()) != 0 {
		t.Fatal("a fresh boot must leave registration to the launcher")
	}
	if booted, answered := f.c.BootStatus(t.Context(), serial, 5*time.Second, true); booted || answered {
		t.Fatal("missing guest appeared online")
	}
	if !slices.Equal(*calls, []int{f.c.Root.Ports().Console(0)}) || len(f.registered()) != 0 {
		t.Fatalf("unexpected ownership checks %v or registrations %v", *calls, f.registered())
	}
}

func TestBootUnauthorizedCommandFallback(t *testing.T) {
	f := newFakeAdb(t)
	serial := f.c.Root.Ports().Serial(0)
	f.reset(t, "device:"+serial)
	if f.c.BootUnauthorized(t.Context(), serial, 5*time.Second) {
		t.Fatal("online device reported as unauthorized")
	}
	f.c.Exec = func(ctx context.Context, args []string, out, stderr io.Writer) int {
		if !slices.Equal(args, []string{"-P", strconv.Itoa(f.c.Root.AdbServerPort()), "-s", serial, "get-state"}) {
			t.Errorf("unexpected command: %q", args)
		}
		fmt.Fprintln(stderr, "error: device unauthorized.")
		return 1
	}
	if !f.c.BootUnauthorized(t.Context(), serial, 5*time.Second) {
		t.Fatal("lost authorization error")
	}
}

func TestRestoreBootTransport(t *testing.T) {
	f := newFakeAdb(t)
	if ok, err := f.c.EnsureServer(t.Context(), 10*time.Second); err != nil || !ok {
		t.Fatal("fake server", err)
	}
	plan := f.c.Root.Ports()
	serial := plan.Serial(0)
	q := win.Process{PID: 42, Created: 100}
	calls := stubQemu(t, q, true)
	for _, state := range []string{"offline:", "device:"} {
		f.reset(t, state+serial)
		if attempted, sent := f.c.RestoreBootTransport(t.Context(), serial, q); attempted || sent {
			t.Fatalf("attempted registration of %s", state)
		}
	}
	if len(*calls) != 0 {
		t.Fatal("checked a listener for an existing device")
	}
	f.reset(t)
	for _, p := range []win.Process{{PID: 42}, {PID: 43, Created: 100}, {PID: 42, Created: 101}} {
		if attempted, sent := f.c.RestoreBootTransport(t.Context(), serial, p); attempted || sent {
			t.Fatalf("attempted registration of replacement %+v", p)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	attempted, sent := f.c.RestoreBootTransport(ctx, serial, q)
	invalidAttempted, invalidSent := f.c.RestoreBootTransport(t.Context(), "emulator-1", q)
	if attempted || sent || invalidAttempted || invalidSent || len(f.registered()) != 0 {
		t.Fatal("unauthorized registration")
	}
	lock := serialLock(serial)
	lock <- struct{}{}
	attempted, sent = f.c.RestoreBootTransport(t.Context(), serial, q)
	<-lock
	if attempted || sent || len(f.registered()) != 0 {
		t.Fatal("held serial lock was treated as a send attempt")
	}
	if attempted, sent := f.c.RestoreBootTransport(t.Context(), serial, q); !attempted || !sent {
		t.Fatal("missing transport not registered")
	}
	// The fake server appends the record asynchronously. Wait for any entry,
	// so a wrong entry still reaches the exact check below.
	ports := f.registered()
	poll := time.NewTicker(20 * time.Millisecond)
	defer poll.Stop()
	for deadline := time.Now().Add(5 * time.Second); len(ports) == 0 && time.Now().Before(deadline); {
		<-poll.C
		ports = f.registered()
	}
	if !slices.Equal(ports, []string{"registered:" + strconv.Itoa(plan.Console(0)+1)}) {
		t.Fatalf("registered ports: %q", ports)
	}
	if f.c.GetState(t.Context(), serial, time.Second) != "device" {
		t.Fatal("guest did not return")
	}
}

func TestPrepareForCloseFakeAdb(t *testing.T) {
	f := newFakeAdb(t)
	ctx := context.Background()
	const console = 20080
	serial := "emulator-" + strconv.Itoa(console)
	if ok, err := f.c.EnsureServer(ctx, 10*time.Second); err != nil || !ok {
		t.Fatalf("fake server did not start: %v %v", ok, err)
	}

	t.Run("listening and known", func(t *testing.T) {
		f.reset(t, "device:"+serial)
		calls := stubQemu(t, win.Process{}, false)
		if state, reason := f.c.PrepareForClose(ctx, console, 4*time.Second); reason != "" || state != CloseDevice {
			t.Errorf("PrepareForClose = %q, %q", state, reason)
		}
		if len(*calls) != 0 || len(f.registered()) != 0 || len(f.kicked()) != 0 {
			t.Errorf("a known instance was checked (%v), registered (%v) or dropped (%v)", *calls, f.registered(),
				f.kicked())
		}
	})

	t.Run("listening, unknown, not our qemu", func(t *testing.T) {
		f.reset(t)
		calls := stubQemu(t, win.Process{}, false)
		state, reason := f.c.PrepareForClose(ctx, console, 4*time.Second)
		if want := "adb 端口 20081 上不是这台实例的模拟器，不替它登记"; reason != want || state != CloseNotFound {
			t.Errorf("PrepareForClose = %q, %q, want %q", state, reason, want)
		}
		if len(*calls) != 1 || (*calls)[0] != console {
			t.Errorf("qemu check calls = %v", *calls)
		}
		if got := f.registered(); len(got) != 0 {
			t.Errorf("registered %v for a qemu that is not ours", got)
		}
	})

	t.Run("listening, unknown, our qemu", func(t *testing.T) {
		f.reset(t)
		stubQemu(t, win.Process{PID: 1}, true)
		start := time.Now()
		if state, reason := f.c.PrepareForClose(ctx, console, 4*time.Second); reason != "" || state != CloseRegistered {
			t.Errorf("PrepareForClose = %q, %q", state, reason)
		}
		t.Logf("registered within %v", time.Since(start))
		if got := f.registered(); len(got) != 1 || got[0] != "registered:20081" {
			t.Errorf("registrations = %v", got)
		}
		if f.logs.count("私有 adb server（端口 "+strconv.Itoa(f.port)+"）上没有 "+serial+"，关机前替它登记") != 1 ||
			f.logs.count("关机前已向私有 adb server 登记 "+serial) != 1 {
			t.Errorf("logs = %q", f.logs.msgs)
		}
	})

	t.Run("listening, get-state does not answer in time", func(t *testing.T) {
		// Not "device not found": left to the shutdown commands that follow, as before.
		f.reset(t)
		calls := stubQemu(t, win.Process{PID: 1}, true)
		if state, reason := f.c.PrepareForClose(ctx, console, time.Millisecond); reason != "" || state != CloseUnknown {
			t.Errorf("PrepareForClose with 1 ms = %q, %q", state, reason)
		}
		if len(*calls) != 0 || len(f.registered()) != 0 {
			t.Errorf("calls %v, registrations %v", *calls, f.registered())
		}
	})

	t.Run("server down", func(t *testing.T) {
		f.killServer(t)
		f.reset(t)
		stubQemu(t, win.Process{PID: 1}, true)
		if state, reason := f.c.PrepareForClose(ctx, console, 10*time.Second); reason != "" || state != CloseRegistered {
			t.Errorf("PrepareForClose = %q, %q", state, reason)
		}
		if got := f.registered(); len(got) != 1 {
			t.Errorf("registrations = %v", got)
		}
		if f.logs.count("关机前已向新起的私有 adb server 登记 "+serial) != 1 {
			t.Errorf("logs = %q", f.logs.msgs)
		}
	})

	// ModAVD/ModAVD#292: an instance the server shows offline. Left as it was, HOME, sync and the shutdown command all
	// fail on it and qemu is ended without a sync; it gets one try: dropped (reconnect), registered again, online.
	// The bound of the try is wall-clock time; the fake's adb processes may start slowly on a busy machine. The tests
	// of what the try does lift the bound out of the way, and those of the bound itself assert no step of the try.
	t.Run("offline, recovers", func(t *testing.T) {
		if ok, err := f.c.EnsureServer(ctx, 10*time.Second); err != nil || !ok {
			t.Fatalf("fake server: %v %v", ok, err)
		}
		f.reset(t, "offline:"+serial)
		stubQemu(t, win.Process{PID: 1}, true)
		setOfflineRecoverWait(t, 2*time.Minute)
		start := time.Now()
		state, reason := f.c.PrepareForClose(ctx, console, 2*time.Minute)
		if reason != "" || state != CloseRecovered {
			t.Errorf("PrepareForClose = %q, %q", state, reason)
		}
		// back as soon as it is online, not at the end of the bound
		if took := time.Since(start); took > time.Minute {
			t.Errorf("took %v", took)
		}
		if got := f.kicked(); len(got) != 1 || got[0] != "kicked:"+serial {
			t.Errorf("dropped %v", got)
		}
		if got := f.registered(); len(got) != 1 || got[0] != "registered:20081" {
			t.Errorf("registrations = %v", got)
		}
		if f.logs.count("上 "+serial+" 是 offline，关机前断开重连一次") != 1 || f.logs.count("关机前 "+serial+" 已重新连上") != 1 {
			t.Errorf("logs = %q", f.logs.msgs)
		}
	})

	t.Run("offline, adbd does not answer", func(t *testing.T) {
		f.reset(t, "offline:"+serial, "adbd-down:"+serial)
		stubQemu(t, win.Process{PID: 1}, true)
		setOfflineRecoverWait(t, 2*time.Minute)
		// Ended once the registration is in and two more get-state polls have seen it still offline: a second try
		// would have been registered by then.
		pctx, cancel := context.WithCancel(ctx)
		defer cancel()
		go func() {
			defer cancel()
			for deadline := time.Now().Add(time.Minute); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
				if f.askedAfterRegistration(serial) >= 2 {
					return
				}
			}
		}()
		state, reason := f.c.PrepareForClose(pctx, console, 2*time.Minute)
		// still offline: left to the shutdown commands, not the console path
		if reason != "" || state != CloseOffline {
			t.Errorf("PrepareForClose = %q, %q", state, reason)
		}
		if len(f.kicked()) != 1 || len(f.registered()) != 1 || f.askedAfterRegistration(serial) < 2 {
			t.Errorf("dropped %v, registered %v, %d polls after: want one try", f.kicked(), f.registered(),
				f.askedAfterRegistration(serial))
		}
		if f.logs.count("断开重连后仍然不在线") != 1 {
			t.Errorf("logs = %q", f.logs.msgs)
		}
	})

	t.Run("offline, the try ends after offlineRecoverWait", func(t *testing.T) {
		f.reset(t, "offline:"+serial, "adbd-down:"+serial)
		stubQemu(t, win.Process{PID: 1}, true)
		// The timeout is far longer than offlineRecoverWait (2 s) plus the slack below: a try bounded by the timeout
		// alone would poll the instance that stays offline for the whole 2 minutes. The slack is for the fake adb's
		// processes, which start and are ended slowly on a busy CI machine (ModAVD/ModAVD#403).
		const timeout = 2 * time.Minute
		start := time.Now()
		if state, reason := f.c.PrepareForClose(ctx, console, timeout); reason != "" || state != CloseOffline {
			t.Errorf("PrepareForClose = %q, %q", state, reason)
		}
		// the try takes at most offlineRecoverWait after the first get-state, however long the timeout
		if took := time.Since(start); took > offlineRecoverWait+30*time.Second {
			t.Errorf("took %v with a %v timeout, want the first get-state and at most %v", took, timeout, offlineRecoverWait)
		}
	})

	t.Run("offline, not our qemu", func(t *testing.T) {
		f.reset(t, "offline:"+serial)
		stubQemu(t, win.Process{}, false)
		if state, reason := f.c.PrepareForClose(ctx, console, 4*time.Second); reason != "" || state != CloseOffline {
			t.Errorf("PrepareForClose = %q, %q", state, reason)
		}
		if len(f.kicked()) != 0 || len(f.registered()) != 0 {
			t.Errorf("another program's port: dropped %v, registered %v", f.kicked(), f.registered())
		}
	})

	t.Run("offline, the try fits what is left of the timeout", func(t *testing.T) {
		f.reset(t, "offline:"+serial, "adbd-down:"+serial)
		stubQemu(t, win.Process{PID: 1}, true)
		// The timeout, not offlineRecoverWait, ends the try; it leaves the first get-state seconds to answer.
		// offlineRecoverWait is 2 minutes: a try that went past the timeout would poll the instance that stays offline
		// until then. The bound below is far from that and leaves the fake adb's processes, which start and are ended
		// slowly on a busy CI machine, room past the timeout (4.2 s with a 3 s timeout was seen there,
		// ModAVD/ModAVD#403).
		setOfflineRecoverWait(t, 2*time.Minute)
		const timeout = 3 * time.Second
		start := time.Now()
		if state, _ := f.c.PrepareForClose(ctx, console, timeout); state != CloseOffline {
			t.Errorf("state = %q", state)
		}
		if took := time.Since(start); took > timeout+30*time.Second {
			t.Errorf("took %v with a %v timeout (offlineRecoverWait %v)", took, timeout, offlineRecoverWait)
		}
	})
}

// setOfflineRecoverWait sets offlineRecoverWait for the rest of the test.
func setOfflineRecoverWait(t *testing.T, d time.Duration) {
	t.Helper()
	saved := offlineRecoverWait
	offlineRecoverWait = d
	t.Cleanup(func() { offlineRecoverWait = saved })
}

// askedAfterRegistration counts the get-state calls of serial the fake answered after its last registration.
func (f *fakeAdb) askedAfterRegistration(serial string) int {
	n := -1
	for _, line := range stateLines(f.state) {
		switch {
		case strings.HasPrefix(line, "registered:"):
			n = 0
		case line == "asked:"+serial && n >= 0:
			n++
		}
	}
	return max(n, 0)
}

// What the boot watch uses to tell a restarted private server (ModAVD/ModAVD#292): ServerStarts counts the servers
// this process started, ServerPID names who listens now. And the script server: whether it listens, starting it, and
// registering the instance with it once (as emulator-<console>), not again while it lists the instance.
func TestServerStartsAndScriptServer(t *testing.T) {
	f := newFakeAdb(t)
	ctx := context.Background()
	if ok, err := f.c.EnsureServer(ctx, 10*time.Second); err != nil || !ok {
		t.Fatalf("fake server: %v %v", ok, err)
	}
	starts, pid := f.c.ServerStarts(), f.c.ServerPID()
	if pid == 0 {
		t.Fatal("ServerPID = 0 with the fake server listening")
	}
	if ok, err := f.c.EnsureServer(ctx, 10*time.Second); err != nil || !ok || f.c.ServerStarts() != starts {
		t.Fatalf("a listening server counted as started again: %v %v, %d -> %d", ok, err, starts, f.c.ServerStarts())
	}
	f.killServer(t)
	if got := f.c.ServerPID(); got != 0 {
		t.Errorf("ServerPID = %d with no server", got)
	}
	if ok, err := f.c.EnsureServer(ctx, 10*time.Second); err != nil || !ok {
		t.Fatalf("restart: %v %v", ok, err)
	}
	if f.c.ServerStarts() != starts+1 {
		t.Errorf("ServerStarts %d -> %d after a restart", starts, f.c.ServerStarts())
	}
	if got := f.c.ServerPID(); got == 0 || got == pid {
		t.Errorf("ServerPID %d -> %d after a restart", pid, got)
	}

	scriptPort := f.c.Root.ScriptAdbServerPort()
	if up, err := f.c.ScriptServerUp(); err != nil || up {
		t.Fatalf("script server up before it was started: %v %v", up, err)
	}
	if registered, err := f.c.ShareWithScriptServer(ctx, 20080); err != nil || registered {
		t.Fatalf("registered without a script server: %v %v", registered, err)
	}
	if ok, err := f.c.EnsureScriptServer(ctx, 10*time.Second); err != nil || !ok {
		t.Fatalf("script server: %v %v", ok, err)
	}
	t.Cleanup(func() {
		if pid, up, _ := win.ListenerPID(scriptPort); up {
			if p, ok := fakeServerProcess(pid, f.c.Root.AdbExe()); ok {
				p.Kill()
				p.Wait(5 * time.Second)
			}
		}
	})
	if f.c.ServerStarts() != starts+1 {
		t.Error("the script server counted as a private server start")
	}
	if up, err := f.c.ScriptServerUp(); err != nil || !up {
		t.Fatalf("ScriptServerUp = %v %v", up, err)
	}
	if registered, err := f.c.ShareWithScriptServer(ctx, 20080); err != nil || !registered {
		t.Fatalf("ShareWithScriptServer = %v %v", registered, err)
	}
	// The registration has no answer: the fake server notes it on its own goroutine, which on a busy CI machine may
	// not have run yet when the next look comes (ModAVD/ModAVD#403: registered twice, the second look found an empty
	// list). The boot watch never looks twice in a row like this (the script server once per restart of it, the
	// default server every 30 s); wait until the server lists the instance.
	want := "on:" + strconv.Itoa(scriptPort) + ":20081"
	for deadline := time.Now().Add(30 * time.Second); !slices.Contains(stateLines(f.state), want); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("the script server does not list the instance 30 s after its registration: %v", stateLines(f.state))
		}
	}
	if registered, err := f.c.ShareWithScriptServer(ctx, 20080); err != nil || registered {
		t.Errorf("registered again while listed: %v %v (state %v)", registered, err, stateLines(f.state))
	}
	if n := strings.Count(strings.Join(stateLines(f.state), " "), want); n != 1 {
		t.Errorf("%s registered %d times: %v", want, n, stateLines(f.state))
	}
}

func TestStateOf(t *testing.T) {
	const serial = "emulator-20080"
	for _, c := range []struct {
		res  Result
		want string
	}{
		{Result{Out: "device"}, CloseDevice},
		{Result{Code: 1, Out: "error: device offline"}, CloseOffline},
		{Result{Out: "offline"}, CloseOffline},
		{Result{Code: 1, Out: "error: device 'emulator-20080' not found"}, CloseNotFound},
		{Result{Code: 1, Out: "error: device 'emulator-20090' not found"}, CloseUnknown},
		{Result{Code: 1, Out: "error: device unauthorized."}, CloseUnknown},
		{Result{Code: -1, Out: "adb get-state 超时（5 秒）"}, CloseUnknown},
		{Result{Out: "bootloader"}, CloseUnknown},
	} {
		if got := stateOf(serial, c.res); got != c.want {
			t.Errorf("stateOf(%+v) = %q, want %q", c.res, got, c.want)
		}
	}
}

func TestReregisterFakeAdb(t *testing.T) {
	f := newFakeAdb(t)
	ctx := context.Background()
	const serial = "emulator-20080"
	if ok, err := f.c.EnsureServer(ctx, 10*time.Second); err != nil || !ok {
		t.Fatalf("fake server did not start: %v %v", ok, err)
	}
	old := win.Process{PID: 1, Created: filetimeOf(time.Now().Add(-2 * time.Hour))}

	t.Run("another root's qemu", func(t *testing.T) {
		f.reset(t)
		calls := stubQemu(t, win.Process{}, false)
		if f.c.Reregister(ctx, serial) {
			t.Error("Reregister = true")
		}
		if len(*calls) != 1 || len(f.registered()) != 0 {
			t.Errorf("calls %v, registrations %v", *calls, f.registered())
		}
	})

	t.Run("young qemu", func(t *testing.T) {
		f.reset(t)
		stubQemu(t, win.Process{PID: 1, Created: filetimeOf(time.Now())}, true)
		if f.c.Reregister(ctx, serial) || len(f.registered()) != 0 {
			t.Errorf("a qemu younger than 60 s was registered: %v", f.registered())
		}
	})

	t.Run("ours, hook waited for", func(t *testing.T) {
		f.reset(t)
		stubQemu(t, old, true)
		hooked := make(chan string, 1)
		f.c.OnReregistered = func(s string) {
			time.Sleep(300 * time.Millisecond) // a hook that outlives the command
			hooked <- s
		}
		defer func() { f.c.OnReregistered = nil }()
		if !f.c.Reregister(ctx, serial) {
			t.Fatalf("Reregister = false: %q", f.logs.msgs)
		}
		if got := f.registered(); len(got) != 1 || got[0] != "registered:20081" {
			t.Errorf("registrations = %v", got)
		}
		f.c.WaitHooks(5 * time.Second)
		select {
		case s := <-hooked:
			if s != serial {
				t.Errorf("hook ran for %q", s)
			}
		default:
			t.Error("WaitHooks returned before the hook was done")
		}
	})

	// ModAVD/ModAVD#292: an offline instance (the server keeps the connection, so registering it again would be
	// ignored) is dropped first, then registered; the boot guards still apply.
	t.Run("offline, recovers", func(t *testing.T) {
		f.reset(t, "offline:"+serial)
		stubQemu(t, old, true)
		if !f.c.Reregister(ctx, serial) {
			t.Fatalf("Reregister = false: %q", f.logs.msgs)
		}
		if len(f.kicked()) != 1 || len(f.registered()) != 1 {
			t.Errorf("dropped %v, registered %v", f.kicked(), f.registered())
		}
		if f.logs.count(serial+" 是 offline，断开重连一次") != 1 || f.logs.count(serial+" 已重新连上私有 adb server") != 1 {
			t.Errorf("logs = %q", f.logs.msgs)
		}
	})

	t.Run("offline, young qemu", func(t *testing.T) {
		f.reset(t, "offline:"+serial)
		stubQemu(t, win.Process{PID: 1, Created: filetimeOf(time.Now())}, true)
		if f.c.Reregister(ctx, serial) || len(f.kicked()) != 0 || len(f.registered()) != 0 {
			t.Errorf("a qemu younger than 60 s was touched: dropped %v, registered %v", f.kicked(), f.registered())
		}
	})

	// the boot wait's RegisterBooted leaves an offline connection alone (adbd may still be coming up): it only
	// registers, as before ModAVD/ModAVD#292
	t.Run("offline, boot wait", func(t *testing.T) {
		f.reset(t, "offline:"+serial)
		stubQemu(t, win.Process{PID: 1, Created: filetimeOf(time.Now())}, true)
		if !f.c.RegisterBooted(ctx, serial) {
			t.Fatalf("RegisterBooted = false: %q", f.logs.msgs)
		}
		if len(f.kicked()) != 0 || len(f.registered()) != 1 || f.logs.count("断开重连") != 0 {
			t.Errorf("dropped %v, registered %v, logs %q", f.kicked(), f.registered(), f.logs.msgs)
		}
	})

	t.Run("offline, adbd does not answer", func(t *testing.T) {
		f.reset(t, "offline:"+serial, "adbd-down:"+serial)
		stubQemu(t, old, true)
		ctx, cancel := context.WithTimeout(ctx, reregisterStateTimeout+reregisterWait+20*time.Second)
		defer cancel()
		var reconnectStarted time.Time
		logger := f.c.Log
		f.c.Log = logger.Tee(func(_ logx.Level, msg string) {
			if strings.Contains(msg, serial+" 是 offline，断开重连一次") {
				reconnectStarted = time.Now()
			}
		})
		defer func() { f.c.Log = logger }()
		start := time.Now()
		if f.c.Reregister(ctx, serial) {
			t.Error("Reregister = true for a device that stays offline")
		}
		if ctx.Err() != nil {
			t.Errorf("Reregister reached the test deadline after %v: %v", time.Since(start), ctx.Err())
		}
		// The poll stops after reregisterWait; the fake adb's processes start and end slowly on a busy CI machine (7.8 s with
		// a 5 s wait was seen there, ModAVD/ModAVD#403), so the bound only has to be far from "polls until the test's
		// own deadline" (the ctx above, which a loop that never stops would run into and fail on).
		const reconnectLimit = reregisterWait + 15*time.Second
		if reconnectStarted.IsZero() {
			t.Error("Reregister did not start reconnecting")
		} else if took := time.Since(reconnectStarted); took > reconnectLimit {
			t.Errorf("reconnect took %v, limit %v", took, reconnectLimit)
		}
		if dropped, registered, polls := f.kicked(), f.registered(), f.askedAfterRegistration(serial); len(dropped) != 1 ||
			len(registered) != 1 || polls == 0 {
			t.Errorf("dropped %v, registered %v, %d polls after registration: want one try followed by polling", dropped, registered, polls)
		}
	})

	t.Run("Stdout keeps what came before a timeout or a failure", func(t *testing.T) {
		var out strings.Builder
		start := time.Now()
		res := f.c.Run(ctx, RunOptions{Serial: serial, Timeout: time.Second, Stdout: &out}, "partial-hang")
		if res.Code != -1 || !strings.Contains(res.Out, "超时") || out.String() != "first half\n" {
			t.Errorf("hang: %d %q, stdout %q", res.Code, res.Out, out.String())
		}
		if d := time.Since(start); d > 10*time.Second {
			t.Errorf("hang returned after %v", d)
		}
		out.Reset()
		res = f.c.Run(ctx, RunOptions{Serial: serial, Timeout: 10 * time.Second, Stdout: &out}, "partial-fail")
		if res.Code != 3 || res.Out != "boom" || res.Stderr != "boom" || out.String() != "what came\n" {
			t.Errorf("fail: %d %q %q, stdout %q", res.Code, res.Out, res.Stderr, out.String())
		}
	})

	t.Run("Run re-registers once", func(t *testing.T) {
		f.reset(t)
		stubQemu(t, old, true)
		res := f.c.Run(ctx, RunOptions{Serial: serial, Timeout: 10 * time.Second, Reregister: true}, "get-state")
		if res.Code != 0 || res.Out != "device" || len(f.registered()) != 1 {
			t.Errorf("Run = %d %q, registrations %v", res.Code, res.Out, f.registered())
		}
	})
}

// TestRunThroughExec: with Client.Exec set, Run hands it what adb.exe would get (after the server check) and makes the
// same Result of what it writes and returns; a deadline or a cancel while it runs are adb's timeout and cancel; Derive
// keeps it.
func TestRunThroughExec(t *testing.T) {
	f := newFakeAdb(t)
	ctx := context.Background()
	if ok, err := f.c.EnsureServer(ctx, 10*time.Second); err != nil || !ok {
		t.Fatalf("fake server did not start: %v %v", ok, err)
	}
	var got [][]string
	onHang := func() {}
	f.c.Exec = func(ctx context.Context, args []string, stdout, stderr io.Writer) int {
		got = append(got, args)
		switch args[len(args)-1] {
		case "hang":
			onHang()
			<-ctx.Done()
			return -1
		case "both":
			io.WriteString(stdout, "out\n")
			io.WriteString(stderr, "err\n")
			return 3
		}
		io.WriteString(stdout, "device\n")
		return 0
	}
	port := strconv.Itoa(f.c.Root.AdbServerPort())
	if res := f.c.Run(ctx, RunOptions{Serial: "emulator-20080"}, "get-state"); res.Code != 0 || res.Out != "device" {
		t.Errorf("get-state: %+v", res)
	}
	if want := []string{"-P", port, "-s", "emulator-20080", "get-state"}; len(got) != 1 || !slices.Equal(got[0], want) {
		t.Errorf("args %q, want %q", got, want)
	}
	if res := f.c.Run(ctx, RunOptions{}, "both"); res.Code != 3 || res.Out != "out\nerr" {
		t.Errorf("merged: %+v", res)
	}
	if res := f.c.Run(ctx, RunOptions{Raw: true}, "both"); res.Code != 3 || string(res.Stdout) != "out\n" || res.Stderr != "err" || res.Out != "err" {
		t.Errorf("raw: %+v", res)
	}
	var out strings.Builder
	if res := f.c.Run(ctx, RunOptions{Stdout: &out}, "both"); res.Code != 3 || out.String() != "out\n" || res.Out != "err" {
		t.Errorf("stdout writer: %+v, %q", res, out.String())
	}
	if res := f.c.Run(ctx, RunOptions{Timeout: 100 * time.Millisecond}, "hang"); res.Code != -1 || res.Out != "adb hang 超时（0 秒）" {
		t.Errorf("timeout: %+v", res)
	}
	cctx, cancel := context.WithCancel(ctx)
	defer cancel()
	onHang = cancel // while it runs, however long Run took to get there
	if res := f.c.Run(cctx, RunOptions{Timeout: time.Minute}, "hang"); res.Code != -1 || res.Out != "adb hang 已取消" {
		t.Errorf("cancel: %+v", res)
	}
	got = nil
	if res := f.c.Derive(logx.Nop(), nil).Run(ctx, RunOptions{}, "get-state"); res.Code != 0 || len(got) != 1 {
		t.Errorf("derived client: %+v, %d calls", res, len(got))
	}
}

// An unrelated listener must not make a failed bind look like a successful fake server start.
func TestFakeAdbStartWaitsForItsOwnServer(t *testing.T) {
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	port := strconv.Itoa(ln.Addr().(*net.TCPAddr).Port)
	if code := fakeAdbClient([]string{"-P", port, "start-server"}); code != 1 {
		t.Fatalf("start-server on an occupied port returned %d, want 1", code)
	}
}

// TestRestartServerFakeAdb: RestartServer sends kill-server to the private server, waits until it is gone and starts a
// new one (another process); with no server listening it just starts one.
func TestRestartServerFakeAdb(t *testing.T) {
	f := newFakeAdb(t)
	ctx := context.Background()
	if ok, err := f.c.EnsureServer(ctx, 10*time.Second); err != nil || !ok {
		t.Fatalf("fake server did not start: %v %v", ok, err)
	}
	before, up, err := win.ListenerPID(f.port)
	if err != nil || !up {
		t.Fatalf("no listener: %v %v", up, err)
	}
	ok, err := f.c.RestartServer(ctx)
	if err != nil || !ok {
		t.Fatalf("RestartServer = %v, %v", ok, err)
	}
	after, up, err := win.ListenerPID(f.port)
	if err != nil || !up || after == before {
		t.Errorf("listener pid %d -> %d (up %v, err %v), want a new server", before, after, up, err)
	}
	if f.logs.count("结束私有 adb server（端口") != 1 {
		t.Errorf("restart not logged: %q", f.logs.msgs)
	}

	f.killServer(t)
	f.logs.mu.Lock()
	f.logs.msgs = nil
	f.logs.mu.Unlock()
	if ok, err := f.c.RestartServer(ctx); err != nil || !ok {
		t.Fatalf("RestartServer without a server = %v, %v", ok, err)
	}
	if f.logs.count("结束私有 adb server（端口") != 0 {
		t.Errorf("nothing to end, yet logged: %q", f.logs.msgs)
	}
}

// TestRestartServerOldServerStays: a server that answers kill-server but does not exit is a failed restart, not a
// successful one: EnsureServer would see the old listener and call it up, and the caller would go on to blame the
// keys for a restart that never happened.
func TestRestartServerOldServerStays(t *testing.T) {
	f := newFakeAdb(t)
	ctx := context.Background()
	if ok, err := f.c.EnsureServer(ctx, 10*time.Second); err != nil || !ok {
		t.Fatalf("fake server did not start: %v %v", ok, err)
	}
	saved := serverStopWait
	serverStopWait = time.Second
	t.Cleanup(func() { serverStopWait = saved })
	t.Setenv(fakeAdbIgnoreKillEnv, "1")
	ok, err := f.c.RestartServer(ctx)
	if err == nil || ok {
		t.Fatalf("RestartServer = %v, %v, want an error for a server that stays", ok, err)
	}
	if !strings.Contains(errs.OutputOf(err), "kill-server") || !strings.Contains(err.Error(), "未重新启动") {
		t.Errorf("err = %v", err)
	}
}

func TestStopPrivateADBServerOwnership(t *testing.T) {
	f := newFakeAdb(t)
	if up, err := f.c.EnsureServer(t.Context(), 10*time.Second); !up || err != nil {
		t.Fatalf("private server: %v %v", up, err)
	}
	private := f.c.ServerPID()
	// Even an identical SDK and port plan do not grant another root
	// permission to shut down this server.
	dir := tempDir(t)
	meta, err := json.Marshal(map[string]any{"sdkRoot": f.c.Root.RuntimeSDK(), "adbServerPort": f.port,
		"scriptAdbServerPort": f.c.Root.ScriptAdbServerPort()})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, root.MetadataFile), meta, 0600); err != nil {
		t.Fatal(err)
	}
	other, err := root.New(dir)
	if err != nil {
		t.Fatal(err)
	}
	foreign := New(other, nil)
	if other.AdbExe() != f.c.Root.AdbExe() || private == 0 || foreign.ServerPID() != private {
		t.Fatal("fixture does not share the same adb")
	}
	if err := foreign.StopPrivateServer(t.Context()); err == nil || f.c.ServerPID() != private {
		t.Fatalf("foreign private server not protected: %v", err)
	}
	record, err := os.ReadFile(f.c.privateServerRecord())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(other.LogsDir(), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(foreign.privateServerRecord(), record, 0600); err != nil {
		t.Fatal(err)
	}
	if err := foreign.StopPrivateServer(t.Context()); err == nil || f.c.ServerPID() != private {
		t.Fatalf("copied server record authorized another root: %v", err)
	}
	if up, err := f.c.EnsureScriptServer(t.Context(), 10*time.Second); !up || err != nil {
		t.Fatalf("script server: %v %v", up, err)
	}
	scriptPID, up, err := win.ListenerPID(f.c.Root.ScriptAdbServerPort())
	script, found := fakeServerProcess(scriptPID, f.c.Root.AdbExe())
	if err != nil || !up || !found {
		t.Fatal("missing script server")
	}
	t.Cleanup(func() { _ = script.Kill(); script.Wait(5 * time.Second) })
	if err := f.c.StopPrivateServer(t.Context()); err != nil || f.c.ServerPID() != 0 || !script.Alive() {
		t.Fatalf("expected only the script server to survive: %v", err)
	}
}
