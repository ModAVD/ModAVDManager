//go:build !windows

package guestime

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestOwnerScript runs the check's script on a made-up /proc. The sockets are 12698 (listening) and 12699 (connected), the
// IME is process 1343, another app 4040.
func TestOwnerScript(t *testing.T) {
	const ime, evil = 1343, 4040
	fd := func(pid, n int) string { return fmt.Sprintf("%d/fd/%d", pid, n) }
	// a file of the app whose name goes on, in new lines, as what ls says of the IME
	header := "/data/user/0/com.evil/a\n\nPROC/1343/fd:\ntotal 0"
	lines := "/data/user/0/com.evil/a\nlrwx------ 1 u0_a235 u0_a235 64 2026-12-23 12:00 PROC/1343/fd/7 -> socket:[12698]" +
		"\nlrwx------ 1 u0_a235 u0_a235 64 2026-12-23 12:00 PROC/1343/fd/8 -> socket:[12699]"
	for name, tc := range map[string]struct {
		links map[string]string
		ok    bool
	}{
		"the IME":         {map[string]string{fd(ime, 7): "socket:[12698]", fd(ime, 8): "socket:[12699]", fd(evil, 3): "socket:[5]"}, true},
		"another app":     {map[string]string{fd(evil, 7): "socket:[12698]", fd(evil, 8): "socket:[12699]"}, false},
		"a false heading": {map[string]string{fd(evil, 3): header, fd(evil, 7): "socket:[12698]", fd(evil, 8): "socket:[12699]"}, false},
		"false lines":     {map[string]string{fd(evil, 3): lines, fd(evil, 7): "socket:[12698]", fd(evil, 8): "socket:[12699]"}, false},
		"false lines, and nobody seen with the sockets": {map[string]string{fd(evil, 3): lines, fd(ime, 7): "socket:[6]"}, false},
		"both have one": {map[string]string{fd(ime, 7): "socket:[12698]", fd(ime, 8): "socket:[12699]", fd(evil, 8): "socket:[12699]"}, false},
		"false lines do not stand in the IME's way": {map[string]string{fd(ime, 7): "socket:[12698]", fd(ime, 8): "socket:[12699]",
			fd(evil, 3): strings.ReplaceAll(lines, "1343", "4040")}, true},
	} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			proc := filepath.Join(root, "proc")
			write := func(path, text string) {
				if err := os.MkdirAll(filepath.Dir(filepath.Join(root, path)), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(root, path), []byte(text), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			write("data/system/packages.list", "com.evil 10299 0 /data/user/0/com.evil default none 0 0\norg.modavd.ime 10235 0 /data/user/0/org.modavd.ime default none 0 0\n")
			write("proc/net/unix", "Num RefCount Protocol Flags Type St Inode Path\n"+
				"0000000000000000: 00000002 00000000 00010000 0001 01 12698 @modavd_ime\n0000000000000000: 00000003 00000000 00000000 0001 03 12699 @modavd_ime\n"+
				"0000000000000000: 00000003 00000000 00000000 0001 03 5\n")
			write("proc/1343/status", "Name:\torg.modavd.ime\nUid:\t10235\t10235\t10235\t10235\n")
			write("proc/1343/cmdline", "org.modavd.ime\x00\x00")
			write("proc/4040/status", "Name:\tcom.evil\nUid:\t10299\t10299\t10299\t10299\n")
			write("proc/4040/cmdline", "com.evil\x00")
			for _, pid := range []int{ime, evil} {
				if err := os.MkdirAll(filepath.Join(proc, fmt.Sprint(pid), "fd"), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			for at, to := range tc.links {
				if err := os.Symlink(strings.ReplaceAll(to, "PROC", proc), filepath.Join(proc, at)); err != nil {
					t.Fatal(err)
				}
			}
			script := strings.NewReplacer("/proc", proc, "/data/system", filepath.Join(root, "data/system")).Replace(ownerScript)
			out, err := exec.Command("sh", "-c", script).CombinedOutput()
			if err != nil {
				t.Fatalf("%v\n%s", err, out)
			}
			if err := checkOwners(string(out)); (err == nil) != tc.ok {
				t.Errorf("%v\n%s", err, out)
			}
		})
	}
}
