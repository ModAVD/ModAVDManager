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

// systemKeymapSnapshot reads the live process table and binds the real
// identity queries to it. The engine kind is not part of it: the entry reads
// that once from the instance metadata.
func systemKeymapSnapshot(r *root.Root, index int) keymapSnapshot {
	processes, err := host.ListProcesses()
	return keymapSnapshot{
		processes:   processes,
		listErr:     err != nil,
		command:     host.Process.CommandLine,
		image:       host.Process.ImagePath,
		nextQemu:    func(p host.Process) (bool, bool) { return adb.QemuNextOwnership(r, p, index) },
		classicQemu: func(p host.Process) (bool, bool) { return adb.QemuInstanceOwnership(r, p, index) },
	}
}

// findKeymapTarget selects the keymap target of instance index with the engine
// kind the entry read once. The engine decides which finder runs; neither
// finder is a fallback for the other.
func findKeymapTarget(r *root.Root, index int, kind engine.Kind, s keymapSnapshot) (host.Process, string) {
	if kind == engine.Next {
		return findNextKeymapProcess(s.processes, root.AvdName(index), s.command, s.image,
			filepath.Join(r.RuntimeSDK(), "emulator", nextWindowProgram), s.nextQemu)
	}
	return findKeymapProcess(s.processes, root.AvdName(index), s.command, s.classicQemu)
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
// neither is ever the target. qemuOwnership tells whether a qemu is this
// instance's (its runtime file) or confirmed to be another instance's. The
// window program does not write a capability report yet (E20), so a found one
// is "unknown"; so is a running engine or one whose processes cannot be read,
// and only an instance with nothing running is "offline".
func findNextKeymapProcess(processes []host.Process, avdName string, command func(host.Process) ([]string, error),
	image func(host.Process) (string, error), windowExe string, qemuOwnership func(host.Process) (ours, other bool)) (host.Process, string) {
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
			ours, other := qemuOwnership(p)
			if ours {
				running = true
				continue
			}
			if other {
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
			if err != nil || exe == "" {
				uncertain = true
				continue
			}
			same, known := sameWindowExe(exe, windowExe)
			if !known {
				// Cannot tell whether it is this installation through a junction.
				uncertain = true
				continue
			}
			if !same {
				// The window is confirmed to belong to another installation.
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
// a junction). known is false when an identity cannot be read, so the caller
// stays uncertain instead of taking it for another installation.
func sameWindowExe(a, b string) (same, known bool) {
	if a == "" || b == "" {
		return false, false
	}
	if strings.EqualFold(filepath.Clean(a), filepath.Clean(b)) {
		return true, true
	}
	sa, errA := os.Stat(a)
	sb, errB := os.Stat(b)
	if errA != nil || errB != nil {
		return false, false
	}
	return os.SameFile(sa, sb), true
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
