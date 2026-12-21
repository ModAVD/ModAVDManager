package appproxy

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	ap "modavd/internal/appproxy"
	"modavd/internal/testutil"
)

func TestReplaceDaemonScriptSh(t *testing.T) {
	for _, s := range []string{ReplaceDaemonScript(ProxyExe), RootDaemonScript(ProxyExe, strings.Repeat("a", 64), "start")} {
		if strings.Contains(s, "'") {
			t.Fatalf("a single quote (Manager.su puts the script inside single quotes): %s", s)
		}
	}
	testutil.SkipGuestShellOnWindows(t)
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("no sh")
	}
	sleep, err := exec.LookPath("sleep")
	if err != nil {
		t.Skip("no sleep")
	}
	dir := testutil.TempDir(t)
	if strings.ContainsAny(dir, " \t") {
		t.Skip("the temporary directory has a space in its path (the guest's never do)")
	}
	d := filepath.ToSlash(dir)
	exe := d + "/" + ap.DaemonName
	lock := d + "/" + ap.LockName
	run := func(start string) string {
		t.Helper()
		b, err := os.ReadFile(sleep)
		if err != nil {
			t.Skip(err)
		}
		if err := os.WriteFile(filepath.Join(dir, ap.DaemonName), b, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, ap.DaemonName+".new"), []byte("#!/bin/sh\necho new\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		os.Remove(filepath.Join(dir, ap.LockName))
		script := start + ReplaceDaemonScript(exe) + "\nrc=$?\nsleep 1\n" +
			`if [ -s ` + lock + ` ] && kill -0 "$(cat ` + lock + `)" 2>/dev/null; then echo alive; else echo gone; fi` + "\n" +
			`echo "rc=$rc"; ` + exe + "\n" +
			`[ -s ` + lock + ` ] && kill "$(cat ` + lock + `)" 2>/dev/null; true` + "\n"
		out, err := exec.Command(sh, "-c", script).CombinedOutput()
		if err != nil {
			t.Fatalf("sh: %v\n%s", err, out)
		}
		return string(out)
	}
	probe := exe + " 30 & p=$!; echo $p > " + lock + "; " +
		`case "$(readlink /proc/$p/exe)" in "` + exe + `"|"` + exe + ` (deleted)") ;; *) kill $p; echo noproc; exit 0;; esac` + "\n"
	out := run(probe)
	if strings.Contains(out, "noproc") {
		t.Skip("this sh's /proc does not show a program's path")
	}
	if !strings.Contains(out, "gone") || !strings.Contains(out, "rc=0") || !strings.Contains(out, "new") {
		t.Errorf("with the old daemon running:\n%s", out)
	}
	if out := run(sleep + " 30 & echo $! > " + lock + "\n"); !strings.Contains(out, "alive") || !strings.Contains(out, "rc=0") ||
		!strings.Contains(out, "new") {
		t.Errorf("with another program's pid in the lock file:\n%s", out)
	}
	if out := run(""); !strings.Contains(out, "rc=0") || !strings.Contains(out, "new") {
		t.Errorf("with no daemon:\n%s", out)
	}
	if _, err := os.Stat(filepath.Join(dir, ap.DaemonName+".new")); err == nil {
		t.Error("the .new file is still there")
	}
}
