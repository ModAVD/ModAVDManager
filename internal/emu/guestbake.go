package emu

import (
	"context"
	"time"

	"modavd/internal/adb"
	"modavd/internal/avd"
	"modavd/internal/emu/guestfix"
	"modavd/internal/guest"
	"modavd/internal/guestpatch"
	"modavd/internal/host"
	"modavd/internal/instsettings"
)

// The guest library fixes written into the instance's own overlay (ModAVD/ModAVD#520). Mounting them (guestfix.go)
// costs every boot a zygote restart, and init starts the second zygote no sooner than 5 s after the first
// (restart_period): about 3 s more per boot (12-11, a 4-core instance: 28.0 -> 24.7 s headless, 29.8 -> 26.6 s with
// the window together with -no-boot-anim). An instance with the execution bridge (the default for x86_64 guests)
// boots with a writable system image: /system and /vendor are overlays whose upper directories live in the instance's
// own system.img.qcow2. After a boot that mounted the fixes, libfix.sh bake writes the same patched files there; the
// next boots find the image's files patched (IMAGE_PATCHED) and neither mount nor restart.
//
//   - Only where the instance has the bridge's boot marker and both its overlays are recorded in
//     modavd-bridge-backings.json: their SHA-256s make the image id the guest's record keeps with each file. A start
//     on another base image is refused there already (prepareBridgeBackings); should one get through, libfix.sh mount
//     finds the id changed and takes our files away (unbake).
//   - A fix that changes (a manager update, ndk_table_patch switched) is found by mount (BAKED_OLD), mounted over the
//     old one with the restart, and bake rewrites the file after that boot. When this host has no copy of the new
//     fix, the guest library can not be pulled to make one (it is the old fix now): that one is unbaked, and the next
//     boot, with the image's own file again, makes and mounts it as on a new instance.
//   - modavd.toml's guest.bake_lib_patches = false, or a fix switched off there (gfx_watchdog_patch): our files are
//     deleted from the upper directory (unbake). That boot still runs them (it has them open); the next one is the
//     image's own, with the mount and restart as before for what is still switched on.
//   - Nothing is baked in a boot that only adopts a running instance, nor while another modavd holds the bridge lock.
//   - Direct chaining (guestfix.go) needs its master switch set before zygote starts, which the restart gave it.
//     With the fixes baked there is no restart, so the switch goes into the overlay too: an init script
//     (chainSwitchRC) that sets modavd.chain=1 at post-fs-data, before the first zygote. It is baked while
//     ndk_direct_chain names a game and unbaked when the list is empty or baking is off; the boot where the list
//     changes runs without it (directChainReport says so), the next one with it.
//
// Taking the bridge off (modavd-bridge.ps1 uninstall) ends the writable boots: the overlays, and our files in them,
// are no longer used. Should the bridge come back, the records come back with them and mount checks them again.

// bakeGuestFixes is afterBoot's step after the guest library fixes: on a writable instance, write this boot's fixes
// into the overlay, and take away the ones not wanted any more (see above). Results only go to the log.
func (m *Manager) bakeGuestFixes(ctx context.Context, inst *avd.Instance, settings instsettings.Settings, mode bootSetup) {
	if !bakeApplies(mode, inst.Dir) {
		return
	}
	profiles, err := m.guestLibFixes(inst, settings)
	if err != nil {
		return // the fix step said why
	}
	i := inst.Index
	m.bakeWith(i, inst.Dir, guestfix.ImageOf(inst), inst.Config.Value("abi.type"), profiles, settings,
		func() (string, bool) { return m.pushGuestScript(ctx, i, guest.LibFix) }, m.guestIO(ctx, i).shell)
}

// bakeApplies: the boot is no plain adopt, and the instance boots with a writable system image.
func bakeApplies(mode bootSetup, dir string) bool {
	return mode != setupAdopted && guestfix.BakeWritable(dir)
}

// bakeWith is bakeGuestFixes for the instance i in dir (guest image image, ABI abi, this boot's fixes profiles) with
// its guest I/O: push puts libfix.sh into the guest, shell runs a command there.
func (m *Manager) bakeWith(i int, dir string, image guestpatch.Image, abi string, profiles []guestpatch.Profile,
	settings instsettings.Settings, push func() (string, bool), shell func(string, time.Duration) adb.Result) {
	imageID := guestfix.BakeImageID(dir)
	bake, unbake := guestfix.BakePlan(image, abi, profiles, settings.BakeLibPatches)
	chainTarget, _, _ := directChainTargets(settings.NDKDirectChain)
	bake, unbake = guestfix.ChainSwitchPlan(image, abi, bake, unbake, settings.BakeLibPatches, chainTarget)
	if imageID == "" {
		if bake != nil {
			m.Log.Infof("实例 %d 客体库补丁不写进覆盖层: 没有系统镜像的核对记录（%s），每次开机照旧挂", i, bridgeBackingFile)
		}
		bake = nil
	}
	if !settings.BakeLibPatches {
		m.Log.Infof("实例 %d 客体库补丁不写进覆盖层: 已按 %s 关闭；写过的这次删掉，下次开机起照旧挂", i,
			settings.Origin(instsettings.KeyBakeLibPatches))
	}
	if len(bake) == 0 && len(unbake) == 0 {
		return
	}
	lock, free, err := host.TryLock(m.lockPath(i, "bridge"))
	if err != nil || !free {
		m.Log.Infof("实例 %d 执行桥正由另一次 modavd 在动，这次不改覆盖层里的客体库补丁", i)
		return
	}
	defer lock.Unlock()
	if m.lockHeld(i, unityRefreshLock) {
		return
	}
	remote, ok := push()
	if !ok {
		return
	}
	cmd := guestfix.BakeCommand(remote, imageID, bake, unbake)
	for _, p := range bake {
		if p.GuestPath == guestfix.ChainSwitchProfile.GuestPath {
			cmd = guestfix.ChainSwitchWrite() + "; " + cmd
		}
	}
	res := shell(cmd, guestFixScriptTimeout)
	for _, r := range guestfix.BakeReports(i, res.Out, bake, unbake) {
		m.logReport(r)
	}
}

// unbakeStale takes away, right after the first libfix.sh run, the baked files mount found outdated (BAKED_OLD) whose
// new fix could not be had (uploadFailed): this host had no copy, and the guest library it would be made from is the
// old fix. The next boot then has the image's own file again.
func (m *Manager) unbakeStale(i int, fx guestFixIO, profiles []guestpatch.Profile, first string, uploadFailed map[string]bool) {
	old := guestfix.BakedOld(first)
	var targets []string
	for _, p := range profiles {
		if old[p.GuestPath] && uploadFailed[p.GuestPath] {
			targets = append(targets, p.GuestPath)
		}
	}
	if len(targets) == 0 {
		return
	}
	res := fx.shell(guestfix.BakeCommand(fx.remote, "", nil, targets), guestFixScriptTimeout)
	status := guestfix.Status(res.Out, profiles)
	for _, target := range targets {
		switch status[target] {
		case "UNBAKED":
			m.Log.Infof("实例 %d 覆盖层里的旧版客体库补丁（%s）换不了新版，已删掉，下次开机按原版重新挂", i, target)
		case "NOT_BAKED":
			// No record to remove.
		case "FAILED delete":
			m.Log.Warnf("实例 %d 没能从覆盖层删掉旧版客体库补丁（%s），下次开机再试", i, target)
		default:
			m.Log.Warnf("实例 %d 未收到旧版客体库补丁（%s）的有效撤回结果，下次开机再试（%s）", i, target, orText(status[target], "无输出"))
		}
	}
}
