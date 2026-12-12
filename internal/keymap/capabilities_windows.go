package keymap

import (
	"slices"
	"strings"

	"modavd/internal/adb"
	"modavd/internal/host"
	"modavd/internal/root"
	"modavd/internal/win"
)

func keymapProcess(r *root.Root, index int) (host.Process, string) {
	processes, err := host.ListProcesses()
	if err != nil {
		return host.Process{}, "unknown"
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
