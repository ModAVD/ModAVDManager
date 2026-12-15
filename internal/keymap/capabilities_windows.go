package keymap

import (
	"path/filepath"
	"slices"
	"strings"

	"modavd/internal/adb"
	"modavd/internal/engine"
	"modavd/internal/host"
	"modavd/internal/root"
	"modavd/internal/win"
	"modavd/internal/windowrec"
)

// nextWindowProgram is the manager's window program of the new engine. It
// ships next to the classic engine (<sdk>\emulator), see emu.windowProgramDir.
const nextWindowProgram = windowrec.ProgramName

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
		return findNextKeymapProcess(r, index, s.processes, s.command, s.image, s.nextQemu)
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

// nextLauncherExe is the new engine's launcher: <sdk>\emulator\engine-next\emulator.exe
// (engine.Spec.Dir, .Launcher), not the classic <sdk>\emulator\emulator.exe.
func nextLauncherExe(r *root.Root) string {
	spec, _ := engine.For(engine.Next)
	return filepath.Join(r.RuntimeSDK(), "emulator", spec.Dir, spec.Launcher)
}

// findNextKeymapProcess finds the keymap target of new-engine instance index of
// root r: its window program, the fishtank.exe recorded in r's own
// <avd>\.mas_<index>.window (windowrec), started with @mas_<index> from r's
// <sdk>\emulator. The record is what tells the same-numbered instance of
// another root apart: the window path and @mas_<i> are the same when two roots
// share one SDK. The engine's qemu is always headless and its launcher is not
// the window, so neither is ever the target. qemuOwnership tells whether a qemu
// is this instance's (its runtime file) or confirmed to be another instance's.
// The window program does not write a capability report yet (E20), so a found
// one is "unknown"; so is a running engine or one whose processes cannot be
// read, and only an instance with nothing running is "offline".
func findNextKeymapProcess(r *root.Root, index int, processes []host.Process,
	command func(host.Process) ([]string, error), image func(host.Process) (string, error),
	qemuOwnership func(host.Process) (ours, other bool)) (host.Process, string) {
	avdName := root.AvdName(index)
	rec, recOK := windowrec.Read(r, index)
	var window host.Process
	var launchers []host.Process
	foreignChildren := map[uint32]uint64{}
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
				// Its runtime file confirms it is not this instance. Keep its
				// launcher from passing for this root's.
				foreignChildren[p.PPID] = max(foreignChildren[p.PPID], p.Created)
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
			launchers = append(launchers, p)
		case name == nextWindowProgram:
			switch windowrec.Check(r, index, rec, recOK, p,
				windowrec.Queries{Image: image, Command: command}, nil) {
			case windowrec.Match:
				if window.PID != 0 {
					return host.Process{}, "unknown"
				}
				window = p
			case windowrec.Uncertain:
				uncertain = true
			}
		}
	}
	// A launcher is attributed like the qemu it waits for: the parent of a
	// confirmed foreign qemu is not this root's launcher, whatever SDK the two
	// roots share. Without such a child its executable decides: only this
	// root's new-engine launcher counts, not the classic one (another root's
	// classic emulator with the same AVD name is not this instance).
	for _, p := range launchers {
		if child := foreignChildren[p.PID]; child != 0 {
			if child < p.Created {
				uncertain = true // the PID was reused after that qemu
			}
			continue
		}
		exe, err := image(p)
		if err != nil || exe == "" {
			uncertain = true
			continue
		}
		if windowrec.SamePath(exe, nextLauncherExe(r)) {
			running = true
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
