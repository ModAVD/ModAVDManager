package emu

// The automatic trim of the data disk after boot (ModAVD/ModAVD#2, design §3.3 / §3.6): once the boot setup is done
// and the emulator advertises discard on /data, request reclamation of freed clusters (the same guest request as
// `modavd disk <i> trim`), at most once per 24 hours per instance, so nobody has to run it by hand.
//
// Strictly best effort and never in the boot's way: every problem (no discard, su failed, mas-avd.json unreadable or
// unwritable) is one log line and the step returns; nothing is returned to the start, nothing can panic out of it, and
// the guest commands have short timeouts of their own.

import (
	"context"
	"fmt"
	"time"

	"modavd/internal/avd"
	"modavd/internal/engine"
	"modavd/internal/jsonord"
	"modavd/internal/root"
)

const (
	// autoTrimInterval is the least time between two automatic trims of an instance.
	autoTrimInterval = 24 * time.Hour
	// autoTrimProbeTimeout bounds the read of the discard limit.
	autoTrimProbeTimeout = 10 * time.Second
	// autoTrimTimeout bounds the sm request, which the start waits for. It does not
	// bound or await vold's asynchronous FITRIM. See autoTrim for retry scheduling.
	autoTrimTimeout = 30 * time.Second
)

// diskTrimAtKey is instances.<i>.diskTrimAt in mas-avd.json: the Unix time in seconds of the last automatic trim
// attempt (an integer; absent or anything else: never).
const diskTrimAtKey = "diskTrimAt"

// shouldAutoTrim: an automatic trim is due when none has run yet (lastUnix <= 0), the interval has passed since the
// last one, or the clock stands before it (it was set back: waiting for the future would never end).
func shouldAutoTrim(lastUnix, nowUnix int64) bool {
	if lastUnix <= 0 || nowUnix < lastUnix {
		return true
	}
	return time.Duration(nowUnix-lastUnix)*time.Second >= autoTrimInterval
}

func (m *Manager) writeDiskTrimAt(ctx context.Context, i int, unix int64) error {
	return m.Root.EditInstanceMetaContext(ctx, i, func(meta *jsonord.Obj) error {
		meta.Set(diskTrimAtKey, jsonord.NewInt(unix))
		return nil
	})
}

// autoTrim is the boot step: trim instance i's data disk when it is due. It only logs. An instance this start merely
// adopted (setupAdopted) is left alone: a game may be running there, and a trim can stall the guest's disk for a
// moment (design §3.6: only after boot, before a game is up).
//
// The time is stored after the attempt whatever came of it (unless the start was canceled): a trim that fails or times
// out is retried after the interval, not at every boot, so the most a boot ever waits for it is autoTrimProbeTimeout +
// autoTrimTimeout once a day.
// noAutoTrimKey marks a boot whose caller trims itself (disk reclaim): the boot's automatic trim is left out.
type noAutoTrimKey struct{}

// withoutAutoTrim is the context of a boot that leaves the automatic trim to its caller.
func withoutAutoTrim(ctx context.Context) context.Context {
	return context.WithValue(ctx, noAutoTrimKey{}, true)
}

// autoTrimOff: this boot's automatic trim is the caller's.
func autoTrimOff(ctx context.Context) bool {
	off, _ := ctx.Value(noAutoTrimKey{}).(bool)
	return off
}

func (m *Manager) autoTrim(ctx context.Context, i int, mode bootSetup) {
	if autoTrimOff(ctx) {
		return
	}
	if mode != setupAdopted {
		m.tryAutoTrim(ctx, i, false)
	}
}

// autoTrimSkipped: this boot leaves the automatic trim out. The first setup of an instance: its disk is fresh and has
// nothing to reclaim yet, and a create's final check shares that boot's deadline. Every boot of a create: the whole
// setup runs under one deadline, and a bridge setup trims after its final check with a budget of its own
// (trimAfterBridge). firstBoot is afterBootResult.FirstBoot.
func (m *Manager) autoTrimSkipped(i int, firstBoot bool) bool {
	return firstBoot || m.Root != nil && m.creationRecorded(i) == creationCreating
}

// afterBridge is true only after create has checked the final boot.
func (m *Manager) tryAutoTrim(ctx context.Context, i int, afterBridge bool) {
	defer func() {
		if r := recover(); r != nil {
			m.Log.Warnf("实例 %d 开机后自动回收磁盘空间出错，已跳过: %v", i, r)
		}
	}()
	if ctx.Err() != nil || m.Root == nil {
		return
	}
	in, err := avd.Get(m.Root, i)
	if err != nil {
		return
	}
	meta := m.Root.InstanceMeta(i)
	if m.skipDiskStep(in, func(d engine.DiskOps) bool { return d.Trim }, "开机后自动回收磁盘空间") {
		return
	}
	last, _ := meta.Get(diskTrimAtKey).Int()
	if !shouldAutoTrim(last, time.Now().Unix()) {
		return
	}
	state := metaText(meta.Get("creationState"))
	if afterBridge {
		if state != creationCreating || last > 0 {
			return
		}
	} else if last <= 0 && root.CurrentPlatform().Windows() && (state == creationCreating || state == creationFailed) {
		// Reserve the first attempt for the verified installation. Both the
		// boot watch and installer recovery can run before create --resume,
		// even with the writable marker temporarily removed.
		cfg, _ := avd.ReadIni(avd.ConfigPath(m.Root, i))
		if m.bridgeWanted(i, cfg) {
			return
		}
	}
	maxBytes, ok := m.probeDiscardMax(ctx, i, in.Engine, autoTrimProbeTimeout)
	if ctx.Err() != nil {
		return
	}
	if !ok || maxBytes <= 0 {
		if in.Engine == engine.Next {
			m.Log.Debugf("实例 %d 的 /data 未报告可用的 discard，跳过自动回收", i)
		} else {
			m.Log.Debugf("实例 %d 数据盘没有 discard（旧版模拟器），不自动回收磁盘空间", i)
		}
		return
	}
	started := time.Now()
	res := m.runIdleMaint(ctx, i, autoTrimTimeout)
	if ctx.Err() != nil {
		return
	}
	if res.Code == 0 {
		m.Log.Infof("实例 %d 开机后自动回收磁盘空间完成：命令往返 %.1f 秒，客体回收在后台继续", i, time.Since(started).Seconds())
	} else {
		m.Log.Warnf("实例 %d 开机后自动回收磁盘空间失败：%.0f 小时后再试；%s", i, autoTrimInterval.Hours(),
			orText(tail(res.Out, 200), fmt.Sprintf("退出码 %d", res.Code)))
	}
	// Keep the normal boot's write policy. After bridge setup, even waiting
	// for the metadata lock must fit within the optional trim's deadline.
	writeCtx := context.Background()
	if afterBridge {
		writeCtx = ctx
	}
	if err := m.writeDiskTrimAt(writeCtx, i, time.Now().Unix()); err != nil {
		m.Log.Warnf("实例 %d 记不下这次自动回收的时间（下次开机会再回收一次）: %v", i, err)
	}
}
