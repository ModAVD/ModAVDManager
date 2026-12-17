package emu

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestNextServiceLogResult(t *testing.T) {
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("sh unavailable")
	}
	first := strings.Index(nextServiceStart, "record_service() {")
	last := strings.Index(nextServiceStart, "\nverified() {")
	if first < 0 || last <= first {
		t.Fatal("missing generated service recorder")
	}
	const boot = "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee"
	for _, tc := range []struct {
		name, writer, category string
		status                 int
	}{
		{"success", "return 0", "none", 0},
		{"permission", "printf 'Permission denied: secret-value\\n' >&2; return 126", "permission", 126},
		{"missing", "printf 'not found\\n' >&2; return 127", "unavailable", 127},
		{"missing-file", "printf 'No such file\\n' >&2; return 127", "unavailable", 127},
		{"other", "printf 'secret-value\\n' >&2; return 1", "other", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			body := strings.Replace(nextServiceStart[first:last], "/system/bin/log", "test_log", 1)
			script := "boot=" + boot + "\ntest_log() { " + tc.writer + "; }\n" + body +
				"\nrecord_service proxy ready\n"
			cmd := exec.Command(sh, "-c", script)
			cmd.Dir = dir
			out, err := cmd.CombinedOutput()
			status := 0
			if err != nil {
				e, ok := err.(*exec.ExitError)
				if !ok {
					t.Fatal(err)
				}
				status = e.ExitCode()
			}
			if status != tc.status || len(out) != 0 {
				t.Fatalf("exit=%d want=%d; output len=%d", status, tc.status, len(out))
			}
			for name, want := range map[string]string{
				"service-proxy.ready":      boot + ":ready\n",
				"service-proxy.log-result": fmt.Sprintf("%s:%d:%s\n", boot, tc.status, tc.category),
			} {
				got, err := os.ReadFile(filepath.Join(dir, name))
				if err != nil || strings.ReplaceAll(string(got), "\r\n", "\n") != want {
					t.Fatalf("bad %s: %v or contents differ", name, err)
				}
			}
		})
	}
}
