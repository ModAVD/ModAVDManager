//go:build linux && amd64

package linux

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"modavd/internal/errs"
)

// Only start our own test executable. Helper processes time out independently
// if a test fails before it can collect their identities.
func TestMain(m *testing.M) {
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case SpawnHelperArg:
			os.Exit(SpawnHelperMain(os.Args[2:], os.Stdout))
		case "__identity":
			fmt.Println("ready")
			fallthrough
		case "__hold":
			time.Sleep(15 * time.Second)
			os.Exit(0)
		case "__tree":
			p, err := StartDetached(os.Args[0], []string{"__hold"}, StartOptions{})
			if err != nil || json.NewEncoder(os.Stdout).Encode(p) != nil {
				os.Exit(1)
			}
			p.Wait(15 * time.Second)
			os.Exit(0)
		case "__exit":
			cwd, _ := os.Getwd()
			fmt.Println(cwd, os.Getenv("CHECK_ENV"))
			fmt.Fprintln(os.Stderr, "stderr")
			os.Exit(23)
		}
	}
	os.Exit(m.Run())
}

func TestLinuxListRequiresBootTime(t *testing.T) {
	original := bootSeconds
	t.Cleanup(func() { bootSeconds = original })
	bootSeconds = func() (uint64, error) { return 0, os.ErrPermission }
	if _, err := ListProcesses(); errs.CodeOf(err) != errs.Unsupported || !errors.Is(err, os.ErrPermission) {
		t.Fatalf("global identity failure: %v", err)
	}
}

func TestLinuxProcStat(t *testing.T) {
	const row = "42 (a\n ) b) Z 33 0 0 0 0 0 0 0 0 0 7 13 0 0 0 0 0 0 12345 0"
	s, err := parseProcStat(row, 1000)
	if err != nil || s.PID != 42 || s.PPID != 33 || s.Name != "a\n ) b" || !s.dead ||
		s.cpu != 200*time.Millisecond || !s.StartedAt().Equal(time.Unix(1123, 450_000_000)) {
		t.Fatalf("proc stat = %+v, %v", s, err)
	}
	for _, bad := range []string{"", "42 missing comm", "42 (x) S 1 2 3", row[:len(row)-7] + "?"} {
		if _, err := parseProcStat(bad, 1000); err == nil {
			t.Fatalf("accepted bad stat: %q", bad)
		}
	}
}

func linuxFixture(t *testing.T, p Process, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := p.Kill(); err != nil || !p.Wait(3*time.Second) {
			t.Errorf("fixture cleanup: %v", err)
		}
	})
}

func TestLinuxProcessIdentity(t *testing.T) {
	// Linux comm is too short for a real QEMU binary. Exercise the full name.
	exe := filepath.Join(t.TempDir(), "qemu-system-x86_64-headless")
	b, err := os.ReadFile(os.Args[0])
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(exe, b, 0o700); err != nil {
		t.Fatal(err)
	}
	// The exec error pipe can close before /proc exposes the new image
	// and argv. Wait for this fixture to enter its own TestMain before
	// reading either. Keep all identity checks single-shot.
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	args := []string{"__identity", "a b", "", "-avd", "mas_0", ""}
	start := time.Now()
	p, err := StartDetached(exe, args, StartOptions{Output: writer, Env: []string{"ANDROID_AVD_HOME=one", "ANDROID_AVD_HOME=two", "UNRELATED=ignored"}})
	writer.Close()
	linuxFixture(t, p, err)
	if err := reader.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	var ready string
	if _, err := fmt.Fscanln(reader, &ready); err != nil || ready != "ready" {
		t.Fatalf("identity fixture did not start: %q, %v", ready, err)
	}
	if p.PPID != uint32(os.Getpid()) || p.Created == 0 || p.StartedAt().Before(start.Add(-2*time.Second)) || p.StartedAt().After(time.Now()) {
		t.Fatalf("bad identity %+v", p)
	}
	if found, ok := FindProcess(p.PID); !ok || found != p || ProcessName(p.PID) != filepath.Base(exe) {
		t.Fatalf("found %+v, want %+v", found, p)
	}
	if sid, err := unix.Getsid(int(p.PID)); err != nil || sid != int(p.PID) {
		t.Fatalf("session id = %d, %v", sid, err)
	}
	if got, err := p.CommandLine(); err != nil || !slices.Equal(got, append([]string{exe}, args...)) {
		t.Fatalf("args = %q, %v", got, err)
	}
	if path, err := p.ImagePath(); err != nil || path != exe {
		t.Fatalf("image = %q, %v", path, err)
	}
	if env, err := p.Environment(); err != nil || len(env) != 1 || env["ANDROID_AVD_HOME"] != "two" {
		t.Fatalf("expected only the final AVD home, err = %v", err)
	}
	if _, ok := p.CPUTime(); !ok || !p.Alive() || p.Wait(10*time.Millisecond) {
		t.Fatal("child not running")
	}
	stale := p
	stale.Created++
	if stale.Alive() || !stale.Wait(0) || stale.Kill() != nil || KillTree(stale) != nil || !p.Alive() {
		t.Fatal("a stale PID must not identify or terminate the live child")
	}
	_, pathErr := stale.ImagePath()
	_, cmdErr := stale.CommandLine()
	_, envErr := stale.Environment()
	if _, ok := stale.CPUTime(); ok || pathErr == nil || cmdErr == nil || envErr == nil {
		t.Fatal("stale identity returned process data")
	}
	if unknown := (Process{PID: p.PID}); unknown.Kill() == nil || KillTree(unknown) == nil || !p.Alive() {
		t.Fatal("accepted a PID without a creation identity")
	}
	if err := p.Kill(); err != nil || !p.Wait(3*time.Second) {
		t.Fatalf("kill+wait: %v", err)
	}
	if code, ok := p.ExitCode(); !ok || code != 137 {
		t.Fatalf("signalled child exit = %d, %v", code, ok)
	}
}

func TestLinuxChildExit(t *testing.T) {
	dir := t.TempDir()
	log := filepath.Join(dir, "logs", "child.log")
	opt := StartOptions{Dir: dir, OutputPath: log, Env: []string{"CHECK_ENV=first", "CHECK_ENV=last"}}
	for range 2 {
		p, err := StartDetached(os.Args[0], []string{"__exit"}, opt)
		if err != nil || !p.Wait(3*time.Second) || p.Alive() {
			t.Fatalf("child did not exit: %v", err)
		}
		identity := Process{PID: p.PID, Created: p.Created}
		if code, ok := identity.ExitCode(); !ok || code != 23 || !identity.Wait(0) {
			t.Fatalf("exit = %d, %v", code, ok)
		}
	}
	line := dir + " last\nstderr\n"
	if b, err := os.ReadFile(log); err != nil || string(b) != line+line {
		t.Fatalf("output = %q, %v", b, err)
	}
}

func TestLinuxOrphan(t *testing.T) {
	SetOrphanHelper(os.Args[0])
	defer SetOrphanHelper("")
	dir := t.TempDir()
	if _, err := StartOrphan(os.Args[0], []string{"__hold"}, StartOptions{Dir: filepath.Join(dir, "missing")}); errs.CodeOf(err) != errs.LaunchFailed {
		t.Fatalf("helper did not report launch failure: %v", err)
	}
	p, err := StartOrphan(os.Args[0], []string{"__hold"}, StartOptions{Env: []string{"ANDROID_AVD_HOME=" + dir}})
	linuxFixture(t, p, err)
	if p.PPID == uint32(os.Getpid()) || !p.Alive() || p.Wait(0) {
		t.Fatal("orphan did not detach")
	}
	if env, err := p.Environment(); err != nil || env["ANDROID_AVD_HOME"] != dir {
		t.Fatalf("orphan did not inherit launch environment: %v", err)
	}
	if err := p.Kill(); err != nil || !p.Wait(3*time.Second) {
		t.Fatalf("orphan still alive: %v", err)
	}
	if _, ok := p.ExitCode(); ok {
		t.Fatal("fabricated non-child exit status")
	}
}

func TestLinuxKillTree(t *testing.T) {
	path := filepath.Join(t.TempDir(), "child.json")
	p, err := StartDetached(os.Args[0], []string{"__tree"}, StartOptions{OutputPath: path})
	linuxFixture(t, p, err)
	var child Process
	for deadline := time.Now().Add(3 * time.Second); ; {
		b, _ := os.ReadFile(path)
		if json.Unmarshal(b, &child) == nil && child.PPID == p.PID && child.Alive() {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("no child reported")
		}
		time.Sleep(10 * time.Millisecond)
	}
	linuxFixture(t, child, nil)
	stale := p
	stale.Created++
	if err := KillTree(stale); err != nil || !child.Alive() || !p.Alive() {
		t.Fatalf("stale root affected the tree: %v", err)
	}
	if err := KillTree(p); err != nil || !p.Wait(3*time.Second) || !child.Wait(3*time.Second) {
		t.Fatalf("process tree did not exit: %v", err)
	}
}

// The caller only sees the helper's reply: it has to name the program and carry the system's error.
func TestHelperReportsLaunchCause(t *testing.T) {
	exe := filepath.Join(t.TempDir(), "not-a-program")
	if err := os.WriteFile(exe, []byte{0x7f, 'E', 'L', 'F'}, 0o700); err != nil {
		t.Fatal(err)
	}
	request, err := json.Marshal(map[string]any{"exe": exe})
	if err != nil {
		t.Fatal(err)
	}
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	status := SpawnHelperMain([]string{string(request)}, w)
	w.Close()
	var reply spawnReply
	err = json.NewDecoder(r).Decode(&reply)
	r.Close()
	if err != nil || status != 1 || !strings.Contains(reply.Error, "not-a-program") || !strings.Contains(reply.Error, "exec format error") {
		t.Fatalf("status %d, %+v %v", status, reply, err)
	}
}
