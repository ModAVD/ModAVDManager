//go:build windows

// Copyright 2026 ClozyA
package emu

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"modavd/internal/adb"
	"modavd/internal/avd"
	"modavd/internal/instsettings"
	"modavd/internal/jsonord"
	"modavd/internal/logx"
	"modavd/internal/win"
)

func liveNextCapture(t *testing.T, rootOff bool) (*Manager, *avd.Instance, win.Process, string, func() string) {
	t.Helper()
	r, adbLog := portPlanRoot(t)
	var logMu sync.Mutex
	var managerLog strings.Builder
	m := New(r, logx.New(func(level logx.Level, msg string) {
		logMu.Lock()
		fmt.Fprintf(&managerLog, "%v %s\n", level, msg)
		logMu.Unlock()
	}))
	getLog := func() string {
		logMu.Lock()
		defer logMu.Unlock()
		return managerLog.String()
	}
	t.Cleanup(func() {
		if t.Failed() {
			t.Logf("manager log:\n%s", getLog())
		}
	})
	inst := nextBootInstance(t, m, CreateRequest{Language: textPtr("preserve"), TimeZone: textPtr("preserve")})
	if rootOff {
		writeTestFile(t, instsettings.Path(inst.Dir), "[guest]\nnext_kernelsu = \"off\"\n")
	}
	t.Setenv("LOCALAPPDATA", t.TempDir())
	copyTestExe(t, filepath.Join(r.Dir, "tools", "modavd.exe"))
	q := fakeQemu(t, filepath.Join(r.Dir, "engine", "emulator", "bin"), inst.Index, r.Ports().Console(inst.Index), false, inst.Dir)
	writeNextRuntime(t, adb.NextDiscoveryDir(r), q.PID,
		fmt.Sprintf(nextRuntimeIni, r.Ports().Adb(inst.Index), r.Ports().Console(inst.Index), inst.Dir, r.Ports().Console(inst.Index)+2),
		time.Now().Add(time.Second))
	gate := filepath.Join(r.Dir, "stream-gate")
	if err := os.WriteFile(gate, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv(fakeLogcatStreamEnv, gate)
	t.Cleanup(func() {
		q.Kill()
		q.Wait(time.Second)
		waitLogcatTest(t, func() bool { return !m.lockHeld(inst.Index, "logcat") })
	})
	return m, inst, q, adbLog, getLog
}

func TestAfterBootNextStartsOrdinaryLogcat(t *testing.T) {
	for _, tc := range []struct {
		name    string
		rootOff bool
	}{
		{name: "rooted", rootOff: false},
		{name: "rootless", rootOff: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fastDebloatWait(t)
			m, inst, q, _, _ := liveNextCapture(t, tc.rootOff)
			writeNextLauncherAPK(t, m)
			writeMinimalAPK(t, m.Root.ImeAPK(), hostImePackage, nextHostImeMinVersion)
			f := &nextBootFake{}
			m.ADB.Exec = f.exec
			settings := instsettings.Defaults()
			if tc.rootOff {
				settings.NextKernelSU = "off"
			}
			ab, err := m.afterBoot(t.Context(), inst, settings, setupLaunched, avd.OrientationLandscape, time.Time{}, "", "", &progressor{})
			if err != nil {
				t.Fatalf("afterBoot: %v", err)
			}
			if ab.LogcatFile == "" || !strings.HasPrefix(filepath.Base(ab.LogcatFile), "logcat-mas_6-") {
				t.Fatalf("LogcatFile = %q, want active logcat file", ab.LogcatFile)
			}
			state, err := m.readCaptureState(inst.Index)
			if err != nil || state.Enabled || state.Since != "" {
				t.Fatalf("capture state = %+v / %v, want ordinary capture", state, err)
			}
			client, ok := m.ownedCapture(inst.Index, state)
			if !ok {
				t.Fatal("owned logcat client missing")
			}
			args, err := client.CommandLine()
			if err != nil {
				t.Fatal(err)
			}
			joined := strings.Join(args, " ")
			if !strings.Contains(joined, "main,system,crash,events") || strings.Contains(joined, "kernel") || strings.Contains(joined, "su 0") {
				t.Fatalf("unexpected ordinary capture args: %s", joined)
			}
			waitLogcatTest(t, func() bool {
				return logcatTestContains(m.Root.LogsDir(), inst.Index, "sequence=000014 payload=abcdefghijk\n", 3)
			})
			if err := q.Kill(); err != nil || !q.Wait(time.Second) {
				t.Fatalf("stop fake qemu: %v", err)
			}
			waitLogcatTest(t, func() bool { return !m.lockHeld(inst.Index, "logcat") })
			if busy, gone := fileInUse(ab.LogcatFile); busy || gone {
				t.Fatalf("logcat file after qemu exit: busy=%t gone=%t", busy, gone)
			}
		})
	}
}

func TestAfterBootNextSkipsLogcatOnRestart(t *testing.T) {
	fastDebloatWait(t)
	m, inst, _, _, _ := liveNextCapture(t, false)
	f := &nextBootFake{ksuRestart: true}
	m.ADB.Exec = f.exec
	ab, err := m.afterBoot(t.Context(), inst, instsettings.Defaults(), setupLaunched, avd.OrientationLandscape, time.Time{}, "", "", &progressor{})
	if err != nil {
		t.Fatalf("afterBoot: %v", err)
	}
	if !ab.nextRestart || ab.LogcatFile != "" || m.lockHeld(inst.Index, "logcat") {
		t.Fatalf("restart boot started logcat: nextRestart=%t logcat=%q lock=%t", ab.nextRestart, ab.LogcatFile, m.lockHeld(inst.Index, "logcat"))
	}
}

func TestNextDiagnosticSwitchKeepsOrdinaryCaptureAndReregister(t *testing.T) {
	m, inst, _, adbLog, _ := liveNextCapture(t, false)
	ctx := context.Background()
	i := inst.Index
	serial := m.Root.Ports().Serial(i)
	port := strconv.Itoa(m.Root.AdbServerPort())

	if path := m.ensureLogcat(ctx, i); path == "" {
		t.Fatal("ordinary capture did not start for Next")
	}
	assertMode := func(wantEnabled bool) {
		t.Helper()
		state, err := m.readCaptureState(i)
		if err != nil || state.Enabled != wantEnabled {
			t.Fatalf("capture state = %+v / %v, want enabled=%t", state, err, wantEnabled)
		}
		client, ok := m.ownedCapture(i, state)
		if !ok {
			t.Fatal("owned capture client missing")
		}
		args, err := client.CommandLine()
		if err != nil {
			t.Fatal(err)
		}
		all := strings.Join(args, " ")
		if wantEnabled != strings.Contains(all, "main,system,crash,events,kernel") {
			t.Fatalf("wrong buffers for enabled=%t: %s", wantEnabled, all)
		}
		if wantEnabled != strings.Contains(all, "shell su 0 logcat") {
			t.Fatalf("wrong root logcat for enabled=%t: %s", wantEnabled, all)
		}
	}

	assertMode(false)
	if _, err := m.SetDiagnostics(ctx, i, true); err != nil {
		t.Fatalf("enable diagnostics: %v", err)
	}
	assertMode(true)
	if _, err := m.SetDiagnostics(ctx, i, false); err != nil {
		t.Fatalf("disable diagnostics: %v", err)
	}
	// Turning diagnostics off on Next must keep ordinary capture running instead of stopping it.
	assertMode(false)

	raw, err := os.ReadFile(adbLog)
	if err != nil {
		t.Fatal(err)
	}
	var last32M, last16MOnly int = -1, -1
	for idx, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		var args []string
		if json.Unmarshal([]byte(line), &args) != nil {
			continue
		}
		cmd := strings.Join(args, " ")
		if strings.Contains(cmd, "logcat -b \"$b\" -G 32M") {
			last32M = idx
		}
		if strings.Contains(cmd, "logcat -b all -G 16M") && !strings.Contains(cmd, "32M") {
			last16MOnly = idx
		}
	}
	if last32M < 0 || last16MOnly <= last32M {
		t.Fatalf("guest buffers were not restored to 16M after 32M: last32M=%d last16MOnly=%d", last32M, last16MOnly)
	}

	// Restart private adb server while diagnostics is off and verify LogcatAfterReregister
	// reconnects ordinary capture to the new server.
	oldServer := m.privateServerProcess()
	if oldServer.PID == 0 || oldServer.Kill() != nil || !oldServer.Wait(time.Second) {
		t.Fatal("fake private adb server did not stop")
	}
	startFake(t, m.Root.AdbExe(), "server", m.Root.AdbServerPort())
	newServer := m.privateServerProcess()
	if newServer.PID == 0 || newServer.PID == oldServer.PID && newServer.Created == oldServer.Created {
		t.Fatalf("new private server did not replace old: old=%+v new=%+v", oldServer, newServer)
	}
	m.logcatAfterReregister(serial)
	state, err := m.readCaptureState(i)
	if err != nil || state.Enabled || state.ServerPID != newServer.PID || state.ServerCreated != newServer.Created {
		t.Fatalf("reregister did not reconnect ordinary capture: state=%+v err=%v server=%+v", state, err, newServer)
	}
	if _, ok := m.ownedCapture(i, state); !ok {
		t.Fatal("reregistered ordinary capture is not owned")
	}

	// An independent logcat client on the same server/serial must stay alive across reregister.
	foreign, err := win.StartDetached(m.Root.AdbExe(), []string{"-P", port, "-s", serial, "logcat", "-d", "-b", "all"}, win.StartOptions{Env: m.ADB.Env()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { endProcesses([]win.Process{foreign}, time.Second) })
	m.logcatAfterReregister(serial)
	if !foreign.Alive() {
		t.Fatal("reregister killed an independent logcat client")
	}
}

func TestNextRootlessStaleDiagnosticsUsesOrdinaryLogcat(t *testing.T) {
	m, inst, _, adbLog, getLog := liveNextCapture(t, true)
	ctx := context.Background()
	i := inst.Index
	if err := m.Root.UpdateInstanceMeta(i, map[string]*jsonord.Value{
		"diagnostics":      jsonord.NewBool(true),
		"diagnosticsSince": jsonord.NewString("2026-12-22T00:00:00Z"),
	}); err != nil {
		t.Fatal(err)
	}
	if path := m.ensureLogcat(ctx, i); path == "" {
		t.Fatal("rootless Next with stale diagnostics did not start ordinary capture")
	}
	state, err := m.readCaptureState(i)
	if err != nil || state.Enabled || state.Since != "" {
		t.Fatalf("capture state = %+v / %v, want ordinary capture", state, err)
	}
	client, ok := m.ownedCapture(i, state)
	if !ok {
		t.Fatal("owned capture client missing")
	}
	args, err := client.CommandLine()
	if err != nil {
		t.Fatal(err)
	}
	all := strings.Join(args, " ")
	if !strings.Contains(all, "main,system,crash,events") || strings.Contains(all, "kernel") || strings.Contains(all, "su 0") {
		t.Fatalf("rootless Next ran privileged logcat: %s", all)
	}
	if raw, err := os.ReadFile(adbLog); err == nil && (strings.Contains(string(raw), "dmesg") || strings.Contains(string(raw), "su 0")) {
		t.Fatalf("rootless Next ran privileged adb commands:\n%s", raw)
	}
	m.logcatAfterReregister(m.Root.Ports().Serial(i))
	if logs := getLog(); strings.Contains(logs, "恢复日志缓冲区失败") || strings.Contains(logs, "尚未恢复") {
		t.Fatalf("unexpected warnings on rootless reregister:\n%s", logs)
	}
	// Disabling stale diagnostics on a running rootless Next instance succeeds and keeps ordinary capture running.
	if _, err := m.SetDiagnostics(ctx, i, false); err != nil {
		t.Fatalf("disable stale diagnostics on rootless Next: %v", err)
	}
	afterOff, err := m.readCaptureState(i)
	if err != nil || afterOff.Enabled {
		t.Fatalf("after disable stale diagnostics: state=%+v err=%v", afterOff, err)
	}
	if _, ok := m.ownedCapture(i, afterOff); !ok {
		t.Fatal("ordinary capture stopped after disabling stale diagnostics on rootless Next")
	}
}

func TestNextBootRecordRootOffUsesOrdinaryLogcat(t *testing.T) {
	// modavd.toml has next_kernelsu = auto, but the running QEMU launched with NextRootOff=true.
	m, inst, q, adbLog, _ := liveNextCapture(t, false)
	ctx := context.Background()
	i := inst.Index
	m.writeBootRecord(i, bootRecord{QemuPID: q.PID, QemuCreated: q.Created, BootID: testBootA, NextRootOff: true})
	if err := m.Root.UpdateInstanceMeta(i, map[string]*jsonord.Value{
		"diagnostics":      jsonord.NewBool(true),
		"diagnosticsSince": jsonord.NewString("2026-12-22T00:00:00Z"),
	}); err != nil {
		t.Fatal(err)
	}
	if path := m.ensureLogcat(ctx, i); path == "" {
		t.Fatal("boot-record rootless Next did not start ordinary capture")
	}
	state, err := m.readCaptureState(i)
	if err != nil || state.Enabled || state.Since != "" {
		t.Fatalf("capture state = %+v / %v, want ordinary capture", state, err)
	}
	client, ok := m.ownedCapture(i, state)
	if !ok {
		t.Fatal("owned capture client missing")
	}
	args, err := client.CommandLine()
	if err != nil {
		t.Fatal(err)
	}
	all := strings.Join(args, " ")
	if !strings.Contains(all, "main,system,crash,events") || strings.Contains(all, "kernel") || strings.Contains(all, "su 0") {
		t.Fatalf("boot-record rootless Next ran privileged logcat: %s", all)
	}
	if raw, err := os.ReadFile(adbLog); err == nil && (strings.Contains(string(raw), "dmesg") || strings.Contains(string(raw), "su 0")) {
		t.Fatalf("boot-record rootless Next ran privileged adb commands:\n%s", raw)
	}
}

func TestNextExternalLogcatNotDuplicated(t *testing.T) {
	m, inst, _, _, getLog := liveNextCapture(t, false)
	i := inst.Index
	serial := m.Root.Ports().Serial(i)
	foreign, err := win.StartDetached(m.Root.AdbExe(), logcatArgs(m.Root.AdbServerPort(), serial), win.StartOptions{Env: m.ADB.Env()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { foreign.Kill(); foreign.Wait(time.Second) })
	if got := m.ensureLogcat(context.Background(), i); got != "" {
		t.Fatalf("ensureLogcat adopted unknown external capture: %q", got)
	}
	if !foreign.Alive() || m.lockHeld(i, "logcat") {
		t.Fatalf("external capture disturbed or helper started: alive=%t lock=%t", foreign.Alive(), m.lockHeld(i, "logcat"))
	}
	clients, err := m.findLogcatProcesses(serial)
	if err != nil || len(clients) != 1 || clients[0].PID != foreign.PID {
		t.Fatalf("clients = %v / %v, want only external %d", clients, err, foreign.PID)
	}
	if strings.Contains(getLog(), "未接管") {
		t.Fatalf("ordinary mode emitted diagnostic external-capture warning:\n%s", getLog())
	}
	// Turning diagnostics on while an external capture runs warns and leaves the external process untouched.
	on := true
	res, err := m.Update(context.Background(), i, UpdateRequest{Diagnostics: &on})
	if err != nil || !res.Instance.Diagnostics || len(res.Warnings) != 1 || !strings.Contains(res.Warnings[0], "未接管") {
		t.Fatalf("enable diagnostics with external capture = %+v / %v", res, err)
	}
	if !foreign.Alive() || m.lockHeld(i, "logcat") {
		t.Fatalf("enabling diagnostics disturbed external capture or started helper: alive=%t lock=%t", foreign.Alive(), m.lockHeld(i, "logcat"))
	}
}
