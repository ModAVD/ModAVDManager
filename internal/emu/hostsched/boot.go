package hostsched

import (
	"fmt"

	emuboot "modavd/internal/emu/boot"
	"modavd/internal/emu/diag"
	"modavd/internal/host"
	"modavd/internal/instsettings"
	"modavd/internal/logx"
	"modavd/internal/root"
)

// LaunchChild checks the QEMU process already selected by this start. A PID
// alone cannot associate a child with a particular launch after PID reuse.
func LaunchChild(launcher, q host.Process) bool {
	return launcher.PID != 0 && launcher.Created != 0 && q.PID != 0 && q.PID != launcher.PID &&
		q.PPID == launcher.PID && q.Created >= launcher.Created
}

// BootSession is the host scheduling context of one already observed boot.
// It never selects a target of its own or modifies a neighbouring process.
type BootSession struct {
	Next    bool
	Root    *root.Root
	Index   int
	LogPath string
	Log     *logx.Logger
}

// Tune returns the spare capacity that the same boot uses to size its guest
// idlepoll step. An unobserved process only gets a computed budget, not a write.
func (session BootSession) Tune(p host.Process, running bool, cores int, settings instsettings.Settings) int {
	// 1) host scheduling: priority, X3D pinning; what the host has left sizes the busy loops of 8b
	if !running {
		return PlanAffinity(nil, CPUCount(host.L3Groups()), OtherProcesses(session.Root, p, cores, emuboot.IsQemu, emuboot.CommandNamesInstance), cores).Spare
	}
	if !session.Next {
		settings.CCDAffinity = instsettings.AutoValue
	}
	note, plan := Apply(p, cores, settings, func() []OtherQemu {
		return OtherProcesses(session.Root, p, cores, emuboot.IsQemu, emuboot.CommandNamesInstance)
	})
	if root.CurrentPlatform().Windows() {
		if actual := Readback(p); actual != "" {
			note += "；" + actual
		}
	}
	// also into the emulator log: the CLI's logger ends with the command, the emulator log stays for a later
	// problem package
	tuning := fmt.Sprintf("实例 %d 宿主调度: %s", session.Index, note)
	session.Log.Infof("%s", tuning)
	diag.AppendEmulatorLog(session.LogPath, tuning)
	if root.CurrentPlatform().Windows() {
		// hybrid cores or not (ModAVD/ModAVD#290): whether the line above matters on this host
		coresText := fmt.Sprintf("实例 %d 宿主处理器核: %s", session.Index, host.CoreClassesText(host.CoreClasses()))
		session.Log.Infof("%s", coresText)
		diag.AppendEmulatorLog(session.LogPath, coresText)
	}
	return plan.Spare
}
