//go:build windows

package update

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"modavd/internal/engine"
	"modavd/internal/root"
	"modavd/internal/win"
)

// TestProcessesUsingEngines: both engines' processes and the window program count as "in use" while they run, and a
// root with none of them is unused. The image paths are faked over this test process's live identity.
func TestProcessesUsingEngines(t *testing.T) {
	rootDir := t.TempDir()
	u := &Updater{l: layout{root: rootDir}}
	// A live process that is not this one: the scan skips itself. It stands in for whatever runs.
	exePath, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	image := filepath.Join(t.TempDir(), "stand-in.exe")
	if err := copyFile(exePath, image); err != nil {
		t.Fatal(err)
	}
	child := occupancyChild(t, image)
	live, found := win.FindProcess(uint32(child.Process.Pid))
	if !found {
		t.Fatal("child process not found")
	}
	at := func(rel string) string { return filepath.Join(rootDir, filepath.FromSlash(rel)) }
	for _, c := range []struct {
		name, image, imageName string
		want                   bool
	}{
		{"classic qemu", at("sdk/emulator/qemu/windows-x86_64/qemu-system-x86_64.exe"), "qemu-system-x86_64.exe", true},
		{"next qemu", at("sdk/emulator/engine-next/bin/qemu-system-x86_64.exe"), "qemu-system-x86_64.exe", true},
		{"next launcher", at("sdk/emulator/engine-next/emulator.exe"), "emulator.exe", true},
		{"window program", at("sdk/emulator/fishtank.exe"), "fishtank.exe", true},
		{"unreadable window program", "", "fishtank.exe", true},
		{"unrelated program", at("other/program.exe"), "program.exe", false},
		{"none running", "", "", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			var procs []win.Process
			if c.imageName != "" {
				p := live
				p.Name = c.imageName
				procs = []win.Process{p}
			}
			uses, err := u.scanProcesses(true, func() ([]win.Process, error) { return procs, nil },
				func(win.Process) (string, error) {
					if c.image == "" {
						return "", syscall.ERROR_ACCESS_DENIED
					}
					return c.image, nil
				})
			if err != nil {
				t.Fatal(err)
			}
			if got := len(uses) > 0; got != c.want {
				t.Fatalf("uses = %+v, want in use %v", uses, c.want)
			}
			for _, p := range uses {
				if p.ShutdownHelper {
					t.Fatalf("%s taken for a shutdown helper: %+v", c.name, p)
				}
			}
		})
	}
	// The window program is not a helper: it waits for the user to close it.
	if u.shutdownHelper(at("sdk/emulator/fishtank.exe"), []string{"fishtank.exe", "@mas_1", "-fishtank", "20010", "-verbose"}) {
		t.Error("fishtank.exe counted as a shutdown helper")
	}
}

// TestNotUpdatableWithNextLauncherOnly: a root with only the new engine's launcher is updatable; neither launcher is
// still "no sdk\emulator".
func TestNotUpdatableWithNextLauncherOnly(t *testing.T) {
	dir := t.TempDir()
	u := &Updater{Root: &root.Root{Dir: dir}, l: layout{root: dir}}
	next, _ := engine.For(engine.Next)
	launcher := filepath.Join(u.l.emulator(), next.Dir, next.Launcher)
	if err := os.MkdirAll(filepath.Dir(launcher), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(launcher, []byte("fake launcher"), 0o644); err != nil {
		t.Fatal(err)
	}
	if why := u.notUpdatable(); why != "" {
		t.Fatalf("next launcher only: %q", why)
	}
	if err := os.Remove(launcher); err != nil {
		t.Fatal(err)
	}
	if why := u.notUpdatable(); why == "" {
		t.Fatal("no launcher at all: updatable")
	}
}
