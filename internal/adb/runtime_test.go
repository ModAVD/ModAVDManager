//go:build windows

package adb

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"modavd/internal/host"
	"modavd/internal/root"
)

// nextRuntimeIni is a real runtime file of the new engine (the gRPC token is a
// fake one): adb %d, console %d, avd.dir %s, gRPC %d.
const nextRuntimeIni = "port.adb=%d\nlauncher.dir=E:\\x\\engine\\emulator\nemulator.version=37.1.11\n" +
	"port.serial=%d\nemulator.build=redacted\navd.id=next299w\navd.name=next299w\n" +
	"cmdline=\"qemu-system-x86_64\" \"@dummy\"  \"-grpc-use-token\"\n" +
	"avd.dir=%s\ngrpc.port=%d\ngrpc.allowlist=E:\\x\\engine\\emulator\\lib\\emulator_access.json\n" +
	"grpc.token=SECRET-TOKEN-1234\n"

// processAt is a process whose start time is at (no real process behind it:
// claiming only reads the PID, the creation time and the runtime file).
func processAt(pid uint32, at time.Time) host.Process {
	ft := syscall.NsecToFiletime(at.UnixNano())
	return host.Process{PID: pid, Name: "qemu-system-x86_64.exe",
		Created: uint64(ft.HighDateTime)<<32 | uint64(ft.LowDateTime)}
}

// writeRuntimeFile writes pid_<pid>.ini with body in dir, last written at written.
func writeRuntimeFile(t *testing.T, dir string, pid uint32, body string, written time.Time) string {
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
	return path
}

// TestNextRuntimeClaim: the new engine is claimed by the runtime file in the
// root's own discovery directory naming this root's instance directory.
func TestNextRuntimeClaim(t *testing.T) {
	r := &root.Root{Dir: t.TempDir()}
	now := time.Now()
	p := processAt(4242, now.Add(-time.Minute))
	dir := NextDiscoveryDir(r)
	want := filepath.Join(r.Dir, "runtime", "next", "localappdata", "Temp", "avd", "running")
	if dir != want {
		t.Fatalf("discovery dir = %s, want %s", dir, want)
	}
	writeRuntimeFile(t, dir, p.PID, fmt.Sprintf(nextRuntimeIni, 31181, 31180, instanceDir(r, 6), 31182), now)

	if !QemuBelongsToNext(r, p, 6) {
		t.Error("the instance's own runtime file was not claimed")
	}
	if QemuBelongsToNext(r, p, 7) {
		t.Error("claimed for another index: avd.dir names mas_6.avd")
	}
	rt, ok := NextRuntimeOf(r, p, 6)
	if !ok || rt.AvdDir != instanceDir(r, 6) || rt.Console != 31180 || rt.Adb != 31181 || rt.Grpc != 31182 {
		t.Fatalf("runtime = %+v, %v", rt, ok)
	}
}

// TestNextQemuOwnership: a runtime file naming this instance is ours, one
// naming another absolute directory is confirmed other, and a missing file is
// neither.
func TestNextQemuOwnership(t *testing.T) {
	r := &root.Root{Dir: t.TempDir()}
	now := time.Now()
	p := processAt(4242, now.Add(-time.Minute))
	if ours, other := QemuNextOwnership(r, p, 6); ours || other {
		t.Fatalf("without a runtime file: ours=%v other=%v", ours, other)
	}
	writeRuntimeFile(t, NextDiscoveryDir(r), p.PID,
		fmt.Sprintf(nextRuntimeIni, 31181, 31180, instanceDir(r, 6), 31182), now)
	if ours, other := QemuNextOwnership(r, p, 6); !ours || other {
		t.Fatalf("own runtime file: ours=%v other=%v", ours, other)
	}
	if ours, other := QemuNextOwnership(r, p, 7); ours || !other {
		t.Fatalf("another instance's runtime file: ours=%v other=%v", ours, other)
	}
}

// TestNextRuntimeNeedsThisPID: a runtime file of another PID is no evidence.
func TestNextRuntimeNeedsThisPID(t *testing.T) {
	r := &root.Root{Dir: t.TempDir()}
	now := time.Now()
	writeRuntimeFile(t, NextDiscoveryDir(r), 4242,
		fmt.Sprintf(nextRuntimeIni, 31181, 31180, instanceDir(r, 6), 31182), now)
	if QemuBelongsToNext(r, processAt(4343, now.Add(-time.Minute)), 6) {
		t.Error("a runtime file of another PID was claimed")
	}
	if QemuBelongsToNext(r, processAt(4242, now.Add(-time.Minute)), 6) == false {
		t.Error("sanity: the process the file names is claimed")
	}
}

// TestNextRuntimeOldRegistrationRejected: a file written before this process
// started is a leftover of an earlier process with the same PID (a killed engine
// leaves it), so it is rejected.
func TestNextRuntimeOldRegistrationRejected(t *testing.T) {
	r := &root.Root{Dir: t.TempDir()}
	now := time.Now()
	p := processAt(4242, now.Add(-time.Hour))
	writeRuntimeFile(t, NextDiscoveryDir(r), p.PID,
		fmt.Sprintf(nextRuntimeIni, 31181, 31180, instanceDir(r, 6), 31182), now.Add(-2*time.Hour))
	if QemuBelongsToNext(r, p, 6) {
		t.Error("a runtime file older than the process was claimed")
	}
}

// TestClassicAndNextSameRootDoNotCrossClaim: a classic instance and a next one
// of one root, both running: each is claimed only by its own engine's rules, in
// its own discovery directory.
func TestClassicAndNextSameRootDoNotCrossClaim(t *testing.T) {
	t.Setenv("LOCALAPPDATA", t.TempDir()) // the classic engine's shared discovery directory
	r := &root.Root{Dir: t.TempDir()}
	now := time.Now()
	classic := processAt(100, now.Add(-time.Minute))
	next := processAt(200, now.Add(-time.Minute))
	writeRuntimeFile(t, EmulatorDiscoveryDir(), classic.PID, "avd.dir="+instanceDir(r, 0)+"\r\n", now)
	writeRuntimeFile(t, NextDiscoveryDir(r), next.PID,
		fmt.Sprintf(nextRuntimeIni, 31181, 31180, instanceDir(r, 1), 31182), now)

	if !QemuBelongsTo(r, classic, 0) {
		t.Error("the classic process was not claimed by the classic rule")
	}
	if QemuBelongsToNext(r, classic, 0) {
		t.Error("the classic process was claimed by the next rule (its file is not in the per-root dir)")
	}
	if !QemuBelongsToNext(r, next, 1) {
		t.Error("the next process was not claimed by the next rule")
	}
	if QemuBelongsTo(r, next, 1) {
		t.Error("the next process was claimed by the classic rule (its file is not in the shared dir)")
	}
}

// TestNextRuntimeHidesToken: the gRPC token in the runtime file never reaches
// what the manager returns or prints: only the named fields are read.
func TestNextRuntimeHidesToken(t *testing.T) {
	r := &root.Root{Dir: t.TempDir()}
	now := time.Now()
	p := processAt(4242, now.Add(-time.Minute))
	writeRuntimeFile(t, NextDiscoveryDir(r), p.PID,
		fmt.Sprintf(nextRuntimeIni, 31181, 31180, instanceDir(r, 6), 31182), now)
	rt, ok := ReadRuntimeFile(NextDiscoveryDir(r), p)
	if !ok {
		t.Fatal("runtime file not read")
	}
	for _, s := range []string{fmt.Sprintf("%v", rt), fmt.Sprintf("%+v", rt), fmt.Sprintf("%#v", rt), rt.AvdID, rt.AvdName} {
		if strings.Contains(s, "SECRET-TOKEN") {
			t.Errorf("the token leaked into %q", s)
		}
	}
}
