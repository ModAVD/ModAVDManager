package emu

import (
	"context"
	"errors"
	"strings"
	"sync"
	"time"

	"modavd/internal/avd"
	"modavd/internal/engine"
	"modavd/internal/guest"
	"modavd/internal/guestctl"
	"modavd/internal/instsettings"
)

// The work after a boot that the guest program does by itself (ModAVD/ModAVD#1079): the launch asks for it with a
// kernel argument, and the setup only reads how it went. Whatever is not in the answer is done through adb as before.

type (
	launchAppKey struct{} // the package a start will open, for the launch plan
	guestWorkKey struct{} // the guestctl.WorkPlan of the instance this start has launched
)

// guestWorkPlan is what the launch of inst asks the guest program for. A first boot asks for nothing: its setup saves
// the Wi-Fi network and may restart the instance before any of this is due.
func (m *Manager) guestWorkPlan(ctx context.Context, inst *avd.Instance, settings instsettings.Settings) guestctl.WorkPlan {
	i := inst.Index
	spec, ok := engine.For(inst.Engine)
	if !ok || len(guestProgram()) == 0 || !m.initialized(i) || m.creationAttempt().IsCreating(i) {
		return guestctl.WorkPlan{}
	}
	p := guestctl.WorkPlan{Prefetch: m.prefetcher().GuestPlan(inst, settings)}
	// The disk has to wait until the host has grown /data, and the watch comes after the disk.
	if !m.diskService().DataGrowthDue(inst) {
		p.ResourceWatch = guestctl.Switch(settings.ResourceWatch)
		if spec.Disk.DownloadDisk {
			p.DownloadDisk = guestctl.Switch(settings.DownloadDisk)
		}
	}
	if captivePortalFallback(true, inst.NextPlay(), settings) {
		p.NetProbe = guestctl.Switch(true)
	}
	p.App, _ = ctx.Value(launchAppKey{}).(string)
	return p
}

// guestProgram is replaced in tests: a modavd built without build.ps1 has none.
var guestProgram = guest.Preinit

const (
	// guestWorkSilence is how long the guest program may take for a first answer. It has the port seconds before Android
	// is up, but another client can be connected.
	guestWorkSilence = 10 * time.Second
	// guestWorkLimit is what the slowest part may take through adb, too: the download disk.
	guestWorkLimit = 90 * time.Second
	// guestProgramProbe finds the program by its name. It is anchored: the shell of the command itself has it as well.
	guestProgramProbe = "su 0 pgrep -f ^" + guestctl.HelperName
)

// guestWork returns a function that says how a part went. mine is false for a part that has to be done through adb. It
// waits for the whole answer the first time, and says nothing about a part that is still pending then.
func (m *Manager) guestWork(ctx context.Context, i int, mode bootSetup) func(name string) (part guestctl.WorkPart, mine bool) {
	none := func(string) (guestctl.WorkPart, bool) { return guestctl.WorkPart{}, false }
	plan, _ := ctx.Value(guestWorkKey{}).(guestctl.WorkPlan)
	path := guestSocket(m.Root.Dir, i)
	if mode != setupLaunched {
		if path == "" {
			return none
		}
		// Another start has launched it, maybe with other settings and an older modavd. The steps through adb are for an
		// instance that runs already, too; they only have to come after the guest program is done.
		wait := sync.OnceFunc(func() { _, _ = readGuestWork(ctx, path, 0, guestWorkLimit) })
		return func(name string) (guestctl.WorkPart, bool) { wait(); return none(name) }
	}
	if plan.Arg() == "" {
		return none
	}
	read := sync.OnceValue(func() guestctl.WorkResult {
		r, err := readGuestWork(ctx, path, guestWorkSilence, guestWorkLimit)
		if ctx.Err() != nil {
			return nil
		}
		if err != nil {
			// Never both ways at once: only without the program it is the host's again.
			res := m.shell(ctx, i, guestProgramProbe, 0)
			if errors.Is(err, guestctl.ErrUnknown) || res.Code != 0 || strings.TrimSpace(res.Out) == "" {
				m.Log.Infof("实例 %d 的客体程序没有应答（%v），开机后的脚本改经 adb 启动", i, err)
				return nil
			}
			r = plan.Unread()
		}
		if names := r.PendingNames(); names != "" {
			m.Log.Warnf("实例 %d 的客体程序还没有报告这些开机后的步骤: %s", i, names)
		}
		return r
	})
	return func(name string) (guestctl.WorkPart, bool) {
		part, mine := read()[name]
		return part, mine
	}
}

// Replaced in tests.
var (
	guestSocket   = guestctl.Find
	readGuestWork = guestctl.ReadWork
)
