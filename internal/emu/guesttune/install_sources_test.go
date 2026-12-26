package guesttune

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"modavd/internal/testutil"
)

// findPosixShell locates a POSIX sh that supports `set -o pipefail`.
func findPosixShell(t *testing.T) string {
	t.Helper()
	testutil.SkipGuestShellOnWindows(t)
	for _, c := range []string{"bash", "sh"} {
		p, err := exec.LookPath(c)
		if err != nil {
			continue
		}
		if err := exec.Command(p, "-c", "set -o pipefail; command -v awk >/dev/null && command -v grep >/dev/null && command -v sort >/dev/null").Run(); err == nil {
			return p
		}
	}
	t.Skip("no POSIX shell with pipefail, awk, grep and sort available")
	return ""
}

func runInstallSourcesFixture(t *testing.T, shPath, dumpsysScript, appopsScript string) (int, string, string) {
	t.Helper()
	binDir := testutil.TempDir(t)
	logFile := filepath.Join(binDir, "appops.log")

	writeExec := func(name, body string) {
		p := filepath.Join(binDir, name)
		if err := os.WriteFile(p, []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	writeExec("dumpsys", dumpsysScript)
	writeExec("appops", appopsScript)

	script := `PATH="$FAKE_BIN:$PATH"; export PATH; ` + AllowInstallSourcesScript
	cmd := exec.Command(shPath, "-c", script)
	cmd.Env = append(os.Environ(), "APPOPS_LOG="+logFile, "FAKE_BIN="+binDir)
	out, err := cmd.CombinedOutput()
	code := 0
	if err != nil {
		if ee, ok := err.(*exec.ExitError); ok {
			code = ee.ExitCode()
		} else {
			t.Fatalf("exec shell: %v", err)
		}
	}
	logBytes, _ := os.ReadFile(logFile)
	return code, strings.TrimSpace(string(out)), strings.TrimSpace(string(logBytes))
}

func TestAllowInstallSourcesScriptAndroid17AppOpPermissions(t *testing.T) {
	sh := findPosixShell(t)
	dumpsys := `if [ "$1" = "package" ] && [ "$2" = "perm" ]; then
cat <<'EOF'
Permissions:
  Permission [android.permission.REQUEST_INSTALL_PACKAGES] (cd4c7b4):
    sourcePackage=android
AppOp Permissions:
  AppOp Permission android.permission.WRITE_SETTINGS:
    com.example.other
  AppOp Permission android.permission.REQUEST_INSTALL_PACKAGES:
    android
    com.android.chrome
    com.example.defaulted
    com.example.allowed
    com.example.denied
    com.example.uiddenied
    com.example.uiddefault
    com.example.uiddefaultonly
  AppOp Permission android.permission.TURN_SCREEN_ON:
    com.example.unrelated
EOF
exit 0
fi
exit 1`

	appops := `case "$1" in
  get)
    case "$2" in
      com.android.chrome) printf 'No operations.\nDefault mode: default\n' ;;
      com.example.defaulted) printf 'REQUEST_INSTALL_PACKAGES: default\n' ;;
      com.example.allowed) printf 'REQUEST_INSTALL_PACKAGES: allow\n' ;;
      com.example.denied) printf 'REQUEST_INSTALL_PACKAGES: deny\n' ;;
      com.example.uiddenied) printf 'Uid mode: REQUEST_INSTALL_PACKAGES: deny\nREQUEST_INSTALL_PACKAGES: default\n' ;;
      com.example.uiddefault) printf 'Uid mode: REQUEST_INSTALL_PACKAGES: default\nREQUEST_INSTALL_PACKAGES: default\n' ;;
      com.example.uiddefaultonly) printf 'Uid mode: REQUEST_INSTALL_PACKAGES: default\nDefault mode: default\n' ;;
      *) exit 1 ;;
    esac ;;
  set)
    printf 'set %s %s %s\n' "$2" "$3" "$4" >> "$APPOPS_LOG" ;;
  write-settings)
    printf 'write-settings\n' >> "$APPOPS_LOG" ;;
  *) exit 1 ;;
esac`

	code, out, log := runInstallSourcesFixture(t, sh, dumpsys, appops)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0; out=%q log=%q", code, out, log)
	}
	gotFields := strings.Join(strings.Fields(out), " ")
	wantFields := "com.android.chrome(unset) com.example.defaulted(default) com.example.uiddefault(default) com.example.uiddefaultonly(default)"
	if gotFields != wantFields {
		t.Fatalf("out = %q, want %q", gotFields, wantFields)
	}
	wantLog := strings.Join([]string{
		"set com.android.chrome REQUEST_INSTALL_PACKAGES allow",
		"set com.example.defaulted REQUEST_INSTALL_PACKAGES allow",
		"set com.example.uiddefault REQUEST_INSTALL_PACKAGES allow",
		"set com.example.uiddefaultonly REQUEST_INSTALL_PACKAGES allow",
		"write-settings",
	}, "\n")
	if log != wantLog {
		t.Fatalf("appops calls:\n%s\nwant:\n%s", log, wantLog)
	}
}

func TestAllowInstallSourcesScriptFallbackToPackages(t *testing.T) {
	sh := findPosixShell(t)
	dumpsys := `if [ "$1" = "package" ] && [ "$2" = "perm" ]; then
printf 'Permissions:\n  Permission [android.permission.INTERNET] (1):\n'
exit 0
fi
if [ "$1" = "package" ] && [ "$2" = "packages" ]; then
cat <<'EOF'
Packages:
  Package [android] (1):
    requested permissions:
      android.permission.REQUEST_INSTALL_PACKAGES
  Package [com.android.chrome] (2):
    requested permissions:
      android.permission.REQUEST_INSTALL_PACKAGES
EOF
exit 0
fi
exit 1`

	appops := `case "$1" in
  get) printf 'No operations.\n' ;;
  set) printf 'set %s %s %s\n' "$2" "$3" "$4" >> "$APPOPS_LOG" ;;
  write-settings) printf 'write-settings\n' >> "$APPOPS_LOG" ;;
esac`

	code, out, log := runInstallSourcesFixture(t, sh, dumpsys, appops)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0; out=%q", code, out)
	}
	if out != "com.android.chrome(unset)" {
		t.Fatalf("out = %q, want %q", out, "com.android.chrome(unset)")
	}
	if !strings.Contains(log, "set com.android.chrome REQUEST_INSTALL_PACKAGES allow") || !strings.Contains(log, "write-settings") {
		t.Fatalf("unexpected appops log:\n%s", log)
	}
}

func TestAllowInstallSourcesScriptMissingServiceAndWriteFailure(t *testing.T) {
	sh := findPosixShell(t)

	// Missing package service: dumpsys exits 0 with empty output.
	code, out, log := runInstallSourcesFixture(t, sh, `exit 0`, `printf 'unexpected %s\n' "$*" >> "$APPOPS_LOG"`)
	if code != 2 || out != "dumpsys package failed" || log != "" {
		t.Fatalf("missing service: code=%d out=%q log=%q", code, out, log)
	}

	// All packages already configured: no write-settings call.
	dumpsys := `printf 'Permissions:\nAppOp Permissions:\n  AppOp Permission android.permission.REQUEST_INSTALL_PACKAGES:\n    com.android.chrome\n'`
	appopsNoChange := `case "$1" in
  get) printf 'REQUEST_INSTALL_PACKAGES: allow\n' ;;
  *) printf 'unexpected %s\n' "$*" >> "$APPOPS_LOG"; exit 1 ;;
esac`
	code, out, log = runInstallSourcesFixture(t, sh, dumpsys, appopsNoChange)
	if code != 0 || out != "" || log != "" {
		t.Fatalf("no-op boot: code=%d out=%q log=%q", code, out, log)
	}

	// Unexpected appops get output (exit 0) must not blindly run appops set.
	appopsBadGet := `case "$1" in
  get) printf 'Error: unknown package\n' ;;
  set) printf 'set %s\n' "$2" >> "$APPOPS_LOG" ;;
esac`
	code, out, log = runInstallSourcesFixture(t, sh, dumpsys, appopsBadGet)
	if code != 1 || out != "failed: com.android.chrome" || log != "" {
		t.Fatalf("unexpected get output: code=%d out=%q log=%q", code, out, log)
	}

	// appops write-settings failure must report "write-settings failed" and exit 1.
	appopsWriteFail := `case "$1" in
  get) printf 'No operations.\n' ;;
  set) printf 'set %s %s %s\n' "$2" "$3" "$4" >> "$APPOPS_LOG" ;;
  write-settings) exit 1 ;;
esac`
	code, out, log = runInstallSourcesFixture(t, sh, dumpsys, appopsWriteFail)
	if code != 1 || strings.Join(strings.Fields(out), " ") != "com.android.chrome(unset) write-settings failed" || log != "set com.android.chrome REQUEST_INSTALL_PACKAGES allow" {
		t.Fatalf("write-settings failure: code=%d out=%q log=%q", code, out, log)
	}
}

func TestInstallSourcesScriptStructure(t *testing.T) {
	for _, want := range []string{
		"dumpsys package perm",
		"AppOp Permission android\\.permission\\.REQUEST_INSTALL_PACKAGES:",
		"dumpsys package packages",
		"Uid mode: REQUEST_INSTALL_PACKAGES:",
		`echo "$p($prev)"`,
		"appops write-settings",
	} {
		if !strings.Contains(AllowInstallSourcesScript, want) {
			t.Errorf("AllowInstallSourcesScript missing %q", want)
		}
	}
}
