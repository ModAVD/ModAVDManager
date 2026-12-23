//go:build darwin || linux

package game

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"modavd/internal/adb"
)

// Exercise the actual shell guard against a synthetic guest. In particular,
// checking the boot ID in a previous shell would let the second launch run.
func TestLaunchShellRejectsGuestReplacement(t *testing.T) {
	dir := t.TempDir()
	id := testBoot
	g := Session{BootID: testBoot, Alive: func() bool { return true }}
	g.Shell = func(ctx context.Context, cmd string, _ time.Duration) adb.Result {
		executable := filepath.Join(dir, "probe.sh")
		fake := `cat() { [ "$1" = /proc/sys/kernel/random/boot_id ] || exit 2; echo "$GUEST_BOOT"; }
am() { echo "called: $*"; }
`
		if err := os.WriteFile(executable, []byte(fake+cmd), 0600); err != nil {
			t.Fatal(err)
		}
		shell := exec.CommandContext(ctx, "/bin/sh", executable)
		shell.Dir = dir
		shell.Env = []string{"GUEST_BOOT=" + id}
		b, err := shell.CombinedOutput()
		if err != nil && shell.ProcessState == nil {
			t.Fatal(err)
		}
		return adb.Result{Code: shell.ProcessState.ExitCode(), Out: string(b)}
	}
	run := func() adb.Result {
		return g.LaunchShell(t.Context(), "am start -n com.example.game/.Main", time.Second)
	}
	if got := run(); !got.OK() || strings.TrimSpace(got.Out) != "called: start -n com.example.game/.Main" {
		t.Fatal(got)
	}
	id = "639cee7b-b0dc-485e-9996-c8c159b4853f"
	if got := run(); got.Code != 75 || g.LaunchEnd(got) != "rebooted" || strings.Contains(got.Out, "called:") {
		t.Fatal(got)
	}
	id = ""
	if got := run(); got.OK() || g.LaunchEnd(got) != "" || strings.Contains(got.Out, "called:") {
		t.Fatal(got)
	}
}

func TestProbeShellPreservesDumpsysFailure(t *testing.T) {
	dir := t.TempDir()
	script := filepath.Join(dir, "guest.sh")
	g := Session{BootID: testBoot, Alive: func() bool { return true }}
	// Both dumps can fail after printing plausible evidence.
	fail := ""
	g.Shell = func(ctx context.Context, cmd string, _ time.Duration) adb.Result {
		fake := `cat() { echo "$GUEST_BOOT"; }
pidof() { echo 41; }
dumpsys() {
	case "$1" in
	activity)
		echo '  mResumedActivity: ActivityRecord{cd u0 com.other/.Other t4}'
		echo '  topResumedActivity=ActivityRecord{ab u0 com.example.game/.Main t7} mResumedActivity: null' ;;
	window) printf '%s\n' "$WINDOW" ;;
	*) exit 1 ;;
	esac
	[ "$1" != "$FAIL" ]
}
`
		if err := os.WriteFile(script, []byte(fake+cmd), 0600); err != nil {
			t.Fatal(err)
		}
		shell := exec.CommandContext(ctx, "/bin/sh", script)
		shell.Dir = dir
		shell.Env = []string{"GUEST_BOOT=" + testBoot, "FAIL=" + fail, "PATH=/usr/bin:/bin", "WINDOW=" + strings.Replace(sampleWindow, " ty=", "\n        ty=", 1)}
		b, err := shell.CombinedOutput()
		if err != nil {
			t.Fatalf("%v: %s", err, b)
		}
		if strings.Count(string(b), "\ntop: ") != 2 {
			t.Fatalf("expected one top record per activity line: %q", b)
		}
		return adb.Result{Out: string(b)}
	}
	for _, fail = range []string{"", "activity", "window"} {
		s := g.probe(t.Context(), "com.example.game", true)
		if s.drawn != (fail == "") || (s.presence == unknown) != (fail != "") {
			t.Fatalf("failed %q: %+v", fail, s)
		}
	}
}
