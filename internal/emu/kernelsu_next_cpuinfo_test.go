package emu

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"modavd/internal/testutil"
)

// Run just the module's CPU section against a synthetic pair of records.
// No system paths, device or real mount; sha256sum stands in for the pinned image.
func TestNextCPUInfoScript(t *testing.T) {
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("no sh")
	}
	records := func(n int) string {
		var parts []string
		for i := 0; i < n; i++ {
			parts = append(parts, fmt.Sprintf("processor\t: %d\nFeatures\t: fp asimd\nCPU architecture: 8\n", i))
		}
		return strings.Join(parts, "\n")
	}
	script := strings.NewReplacer(
		"/system/etc/berberis/cpuinfo.arm64.txt", "template",
		"/proc/cpuinfo", "cpus",
		"/proc/self/mountinfo", "mountinfo",
		"/dev/kmsg", "kmsg",
	).Replace(nextCPUInfo)
	for _, tc := range []struct {
		name     string
		cpus     int
		wantBind bool
	}{
		{"single", 1, true}, {"stock", 2, false}, {"default", 6, true},
		{"empty", 0, false}, {"missing", 6, false}, {"different", 6, false},
		{"mounted", 6, false}, {"no-mountinfo", 6, false}, {"label", 6, false}, {"mount", 6, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := testutil.TempDir(t)
			write := func(name, contents string) {
				t.Helper()
				if err := os.WriteFile(filepath.Join(dir, name), []byte(contents), 0600); err != nil {
					t.Fatal(err)
				}
			}
			if tc.name != "missing" {
				write("template", records(2))
			}
			write("cpus", strings.Repeat("processor\t: 0\n", tc.cpus))
			if tc.name != "no-mountinfo" {
				write("mountinfo", "")
			}
			if tc.name == "mounted" {
				write("mountinfo", "1 2 3:4 / template ro - ext4 /dev/test ro\n")
			}
			const fake = `MODDIR=.
sha256sum() {
  [ "$1" = template ] || return 1
  if [ "$case_name" = different ]; then echo stale; else echo "$pin"; fi
}
chcon() { [ "$case_name" != label ] && [ "$1" = u:object_r:system_file:s0 ]; }
mount() {
  [ "$case_name" != mount ] && [ "$1 $2" = "-o bind" ] && [ "$4" = template ] && cat "$3" > bound
}
`
			cmd := exec.Command(sh, "-c", fake+script)
			cmd.Dir = dir
			cmd.Env = append(os.Environ(), "case_name="+tc.name, "pin="+nextCPUInfoSHA)
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("boot script failed: %v: %s", err, out)
			}
			got, err := os.ReadFile(filepath.Join(dir, "bound"))
			if tc.wantBind {
				if err != nil || string(got) != records(tc.cpus) {
					t.Fatalf("bound records: %q, err=%v", got, err)
				}
			} else if !os.IsNotExist(err) {
				t.Fatalf("unexpected bind: %q, err=%v", got, err)
			}
			if paths, err := filepath.Glob(filepath.Join(dir, ".cpuinfo.*")); err != nil || len(paths) != 0 {
				t.Fatalf("left temporary files: %v, %v", paths, err)
			}
		})
	}
}
