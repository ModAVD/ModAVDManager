package emu

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"modavd/internal/testutil"
)

func TestNextConsoleScript(t *testing.T) {
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("no sh")
	}
	dir := testutil.TempDir(t)
	run := func(script string) string {
		t.Helper()
		script = strings.NewReplacer("/proc/sys/kernel/printk", "level", "/dev/kmsg", "kmsg").Replace(script)
		cmd := exec.Command(sh, "-c", script)
		cmd.Dir = dir
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("sh: %v: %s", err, out)
		}
		return string(out)
	}
	if !strings.Contains(nextProbe, nextConsoleProbe) {
		t.Fatal("console level must be read with the existing module probe")
	}
	if out := run(nextConsoleProbe); out != "" {
		t.Fatalf("missing file: %q", out)
	}
	if err := os.WriteFile(filepath.Join(dir, "level"), []byte("7\t4\t1\t7\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if out := run(nextConsoleProbe); out != "printk=7\n" {
		t.Fatalf("original kernel level: %q", out)
	}
	run(nextBootCompleted)
	if out := run(nextConsoleProbe); out != "printk=3\n" {
		t.Fatalf("kernel level after boot: %q", out)
	}
}
