package keymap

import (
	"os"
	"path/filepath"
	"slices"
	"strings"

	"modavd/internal/adb"
	"modavd/internal/engine"
	"modavd/internal/host"
	"modavd/internal/root"
	"modavd/internal/win"
)

// nextWindowProgram is the manager's window program of the new engine. It
// ships next to the classic engine (<sdk>\emulator), see emu.windowProgramDir.
const nextWindowProgram = "fishtank.exe"

func keymapProcess(r *root.Root, index int) (host.Process, string) {
	processes, err := host.ListProcesses()
	if err != nil {
		return host.Process{}, "unknown"
	}
	if kind, ok := engine.Of(r.InstanceMeta(index)); ok && kind == engine.Next {
		return findNextKeymapProcess(processes, root.AvdName(index), host.Process.CommandLine,
			func(p host.Process) (string, error) { return p.ImagePath() },
			filepath.Join(r.RuntimeSDK(), "emulator", nextWindowProgram),
			func(p host.Process) bool { return adb.QemuBelongsToNext(r, p, index) })
	}
	return findKeymapProcess(processes, root.AvdName(index), host.Process.CommandLine, func(p host.Process) (bool, bool) { return adb.QemuInstanceOwnership(r, p, index) })
}

func findKeymapProcess(processes []host.Process, avdName string, command func(host.Process) ([]string, error), ownership func(host.Process) (bool, bool)) (host.Process, string) {
	var live host.Process
	var launchers []host.Process
	foreignChildren := map[uint32]uint64{}
	uncertain := false
	for _, p := range processes {
		name := strings.ToLower(p.Name)
		launcher := name == "emulator.exe"
		if !launcher && !strings.HasPrefix(name, "qemu-system") {
			continue
		}
		args, err := command(p)
		if p.Created == 0 || err != nil {
			uncertain = true
			continue
		}
		if !launcher {
			ours, other := ownership(p)
			if ours {
				if live.PID != 0 {
					return host.Process{}, "unknown"
				}
				live = p
				continue
			}
			if other {
				foreignChildren[p.PPID] = max(foreignChildren[p.PPID], p.Created)
				continue
			}
		}
		i := slices.Index(args, "-avd")
		if i >= 0 && i+1 < len(args) && args[i+1] != avdName {
			continue
		}
		if launcher {
			launchers = append(launchers, p)
		} else {
			uncertain = true
		}
	}
	if live.PID != 0 {
		return live, "live"
	}
	// emulator.exe waits for its QEMU child. A launcher with that PID but
	// born after the confirmed foreign child is a different process.
	for _, p := range launchers {
		if foreignChildren[p.PID] < p.Created {
			uncertain = true
		}
	}
	if uncertain {
		return host.Process{}, "unknown"
	}
	return host.Process{}, "offline"
}

// findNextKeymapProcess finds the keymap target of new-engine instance avdName:
// its window program, nextWindowProgram started with @<avdName> from windowExe.
// The engine's qemu is always headless and its launcher is not the window, so
// neither is ever the target. ownsQemu tells whether a qemu is this instance's
// (its runtime file). The window program does not write a capability report yet
// (E20), so a found one is "unknown"; so is a running engine or one whose
// processes cannot be read, and only an instance with nothing running is
// "offline".
func findNextKeymapProcess(processes []host.Process, avdName string, command func(host.Process) ([]string, error),
	image func(host.Process) (string, error), windowExe string, ownsQemu func(host.Process) bool) (host.Process, string) {
	var window host.Process
	uncertain, running := false, false
	for _, p := range processes {
		name := strings.ToLower(p.Name)
		switch {
		case strings.HasPrefix(name, "qemu-system"):
			if p.Created == 0 {
				uncertain = true
				continue
			}
			if ownsQemu(p) {
				running = true
				continue
			}
			args, err := command(p)
			if err != nil {
				uncertain = true
				continue
			}
			if i := slices.Index(args, "-avd"); i >= 0 && i+1 < len(args) && args[i+1] != avdName {
				continue
			}
			uncertain = true
		case name == "emulator.exe":
			args, err := command(p)
			if p.Created == 0 || err != nil {
				uncertain = true
				continue
			}
			if i := slices.Index(args, "-avd"); i >= 0 && i+1 < len(args) && args[i+1] != avdName {
				continue
			}
			running = true
		case name == nextWindowProgram:
			args, err := command(p)
			if p.Created == 0 || err != nil {
				uncertain = true
				continue
			}
			if !slices.Contains(args, "@"+avdName) {
				continue
			}
			exe, err := image(p)
			if err != nil || !sameWindowExe(exe, windowExe) {
				uncertain = true
				continue
			}
			if window.PID != 0 {
				return host.Process{}, "unknown"
			}
			window = p
		}
	}
	if window.PID != 0 {
		return window, "unknown"
	}
	if running || uncertain {
		return host.Process{}, "unknown"
	}
	return host.Process{}, "offline"
}

// sameWindowExe: a and b name the same executable. Compared case-insensitively
// (Windows); when that fails, by file identity (the root may be reached through
// a junction).
func sameWindowExe(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	if strings.EqualFold(filepath.Clean(a), filepath.Clean(b)) {
		return true
	}
	sa, errA := os.Stat(a)
	sb, errB := os.Stat(b)
	return errA == nil && errB == nil && os.SameFile(sa, sb)
}

func liveWindowSupportsProtocol(p host.Process) bool {
	if p.Created == 0 || !strings.EqualFold(p.Name, root.CurrentPlatform().QEMU) {
		return false
	}
	if !win.EmulatorWindowKeymapProtocol(p.PID) {
		return false
	}
	current, ok := host.FindProcess(p.PID)
	return ok && current.Created == p.Created
}
