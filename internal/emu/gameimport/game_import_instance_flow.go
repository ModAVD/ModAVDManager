// Copyright 2026 jinghero. SPDX-License-Identifier: AGPL-3.0-or-later
package gameimport

import (
	"context"
	"errors"
	"fmt"
	"modavd/internal/emu/contract"
	"slices"
	"strings"
	"time"

	"modavd/internal/avd"
	"modavd/internal/engine"
	"modavd/internal/errs"
	"modavd/internal/gamesource"
	"modavd/internal/host"
	"modavd/internal/root"
)

// importFromInstance moves selected apps from a classic instance of this root
// into a new-engine instance of this root (ModAVD/ModAVD#576 B12).
func (m *Service) importFromInstance(ctx context.Context, target int, source gamesource.Source, games []ImportGame, progress func(Progress)) (results []GameImportResult, retErr error) {
	unlock, err := m.lockDirectSourceBrowse(ctx, source)
	if err != nil {
		return nil, err
	}
	defer unlock()
	srcIn, err := m.checkLocalSource(source)
	if err != nil {
		return nil, err
	}
	if srcIn == nil {
		return nil, errs.New(errs.InvalidArgument, "请选择本机 ModAVD 实例作为源")
	}
	dstIn, err := m.instance(target)
	if err != nil {
		return nil, err
	}
	if err := importDirection(srcIn, dstIn); err != nil {
		return nil, err
	}
	if err := m.requireBootableEngine(dstIn); err != nil {
		return nil, err
	}
	unlockTarget, err := m.LockSourceBrowse(target)
	if err != nil {
		return nil, err
	}
	defer unlockTarget()
	// The target lock transfers use of a temporary boot from any earlier
	// interrupted import. Keep its exact receipt until this import releases it,
	// even when the old CLI's in-memory timer no longer exists.
	defer func() {
		cleanup, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
		defer cancel()
		if err := m.releaseTemporaryInScope(cleanup, target, cleanupImportTarget); err != nil {
			if retErr == nil {
				retErr = err
			} else {
				retErr = errors.Join(retErr, err)
			}
		}
	}()
	sourceQemu, srcRunning, err := m.qemuOf(source.Index)
	if err != nil {
		return nil, err
	}
	dstRunning, err := m.instanceRunning(target)
	if err != nil {
		return nil, err
	}
	if err := contract.CtxErr(ctx); err != nil {
		return nil, err
	}
	// The destination was admitted and both source and target locks are
	// held. Only now may a standalone import take over a prior CLI browse.
	// Track its exact receipt (or the exact boot we launch below), never
	// release by index on a rejected import.
	managed := sourceBrowseManaged(ctx)
	var ownedSource startedBoot
	if srcRunning {
		if managed {
			m.adoptAbandonedManagerTemporary(source.Index, sourceQemu)
		} else {
			ownedSource = m.adoptTemporaryBrowse(source.Index, sourceQemu, false)
		}
	}
	if !managed {
		defer func() {
			if !ownedSource.known() {
				return
			}
			cleanup, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
			defer cancel()
			if err := m.finishTemporary(cleanup, ownedSource.index, &ownedSource, nil, cleanupOwned); err != nil {
				m.retryTemporary(ownedSource.index, &ownedSource, nil, err)
				retErr = errors.Join(retErr, err)
			}
		}()
	}
	if progress != nil {
		progress(Progress{Step: "precheck", Message: "预检：内存和磁盘"})
	}
	if err := m.precheckImportMemory(srcIn, dstIn, srcRunning, dstRunning); err != nil {
		return nil, err
	}
	if !srcRunning {
		if progress != nil {
			progress(Progress{Step: "start", Message: fmt.Sprintf("正在启动源实例 %d…", source.Index)})
		}
		b, ok, err := m.startTemporary(ctx, source.Index, BootOptions{Headless: true, NoBridge: true})
		if ok {
			// Record immediately even if Start returned an error after launching.
			m.recordTemporary(b, managed)
			if !managed {
				ownedSource = b
			}
		}
		if err != nil {
			return nil, err
		}
		srcRunning = true
	}
	src, err := m.connectInstance(ctx, source.Index)
	if err != nil {
		return nil, err
	}
	defer src.disconnect()
	if err := checkInstanceDevice(ctx, src, source.Index, srcIn.Engine); err != nil {
		return nil, err
	}
	pkgs, err := packageList(ctx, src, "-3")
	if err != nil {
		return nil, err
	}
	plans := make([]instanceGamePlan, 0, len(games))
	var need int64
	for _, g := range games {
		if !slices.Contains(pkgs, g.Package) {
			return nil, errs.New(errs.InvalidArgument, "请选择第三方应用")
		}
		plan, err := planInstanceGame(ctx, src, g.Package, true)
		if err != nil {
			return nil, err
		}
		plan.Overwrite = g.Overwrite
		plans = append(plans, plan)
		need += 2*plan.APKBytes + plan.ResourceBytes + importSpaceSlack
	}
	// The time of the whole import, from here: told once before it goes on, then followed by the job in ctx.
	planned := make([]int64, len(plans))
	var moveBytes int64
	for k, plan := range plans {
		planned[k] = plan.APKBytes + plan.ResourceBytes
		moveBytes += planned[k]
	}
	stopSource := m.hasTemporary(source.Index)
	stopTarget := !dstRunning || m.hasTemporary(target)
	stop := 0.0
	if stopSource {
		stop += importSourceStopSeconds
	}
	if stopTarget {
		stop += importTargetStopSeconds
	}
	reportImportEstimate(progress, EstimateImportTime(ImportEstimateInput{Bytes: moveBytes, Installs: len(plans),
		BootTarget: !dstRunning, StopSource: stopSource, StopTarget: stopTarget, LastSpeed: m.lastImportSpeed(source.Kind)}))
	job := newImportJob(source.Kind, planned, stop)
	ctx = withImportJob(ctx, job)
	var dst *importDevice
	if dstRunning {
		d, err := m.connectInstance(ctx, target)
		if err != nil {
			return nil, err
		}
		dst = &d
	}
	if err := m.precheckImportDisk(ctx, dstIn, dst, need, progress); err != nil {
		return nil, err
	}
	// The source's boot has changed the free memory since the first check.
	if err := m.precheckImportMemory(srcIn, dstIn, srcRunning, dstRunning); err != nil {
		return nil, err
	}
	if !dstRunning {
		if progress != nil {
			progress(Progress{Step: "start", Message: fmt.Sprintf("正在启动目标实例 %d…", target)})
		}
		b, ok, err := m.startTemporary(ctx, target, BootOptions{Headless: true})
		if ok {
			m.recordTemporaryFor(b, false, true)
		}
		if err != nil {
			return nil, err
		}
		dstRunning = true
		d, err := m.connectInstance(ctx, target)
		if err != nil {
			return nil, err
		}
		dst = &d
		// Before boot the configured capacity is only a target. A pending
		// resize (or a failed guest step) must not count as writable space.
		if dstIn.NextPlay() {
			if err := m.precheckImportDisk(ctx, dstIn, dst, need, progress); err != nil {
				return nil, err
			}
		}
	}
	if dst == nil {
		return nil, errs.New(errs.NotReady, "目标实例没有连接上")
	}
	if err := checkInstanceDevice(ctx, *dst, target, dstIn.Engine); err != nil {
		return nil, err
	}
	if err := checkNoLiveImport(ctx, *dst); err != nil {
		return nil, err
	}
	lock, err := m.lockGuestForInstall(ctx, target)
	if err != nil {
		return nil, err
	}
	defer lock.Unlock()
	results = m.importInstanceEach(ctx, src, *dst, plans, progress)
	if err := contract.CtxErr(ctx); err != nil {
		for _, r := range results {
			if r.Incomplete {
				m.Log.Warnf("导入已取消：%s 没有搬完，目标实例里可能留下了它的一部分", r.Package)
				return results, errs.Wrap(errs.Canceled, err, fmt.Sprintf("已取消，%s 没有搬完（目标实例里可能留下了它的一部分）", r.Package))
			}
		}
		return results, err
	}
	failed := 0
	for _, r := range results {
		if r.Error != "" {
			failed++
		}
	}
	if failed > 0 && failed == len(results) {
		return results, errs.Newf(errs.Internal, "%d 个应用都没有导入成功", failed)
	}
	m.recordIfFinished(job, results, nil)
	return results, nil
}

func (m *Service) instanceRunning(i int) (bool, error) {
	_, ok, err := m.qemuOf(i)
	return ok, err
}

func importMemoryMB(in *avd.Instance) int {
	if mb, ok := in.MemoryMB(); ok && mb > 0 {
		return mb
	}
	return avd.DefaultMemoryFor(in.Engine)
}

func (m *Service) precheckImportMemory(srcIn, dstIn *avd.Instance, srcRunning, dstRunning bool) error {
	sys, err := hostSystemMemory()
	if err != nil {
		return errs.Wrap(errs.PrecheckFailed, err, "读不到电脑的内存")
	}
	return planImportMemory(importMemoryMB(srcIn), importMemoryMB(dstIn), srcRunning, dstRunning, sys).check()
}

// hostSystemMemory is host.GetSystemMemory; tests replace it.
var hostSystemMemory = host.GetSystemMemory

// checkInstanceDevice confirms that the device behind d is instance i: its AVD
// name for the classic engine, the boot state for both (the new engine has no
// classic qemu property to ask).
func checkInstanceDevice(ctx context.Context, d importDevice, i int, k engine.Kind) error {
	if k == engine.Next {
		out, err := d.shell(ctx, "getprop sys.boot_completed")
		if err != nil {
			return err
		}
		if strings.TrimSpace(out) != "1" {
			return errs.Newf(errs.NotReady, "目标实例 %d 未就绪", i)
		}
		return nil
	}
	out, err := d.shell(ctx, "getprop ro.boot.qemu.avd_name; getprop sys.boot_completed")
	if err != nil {
		return err
	}
	if !slices.Equal(strings.Fields(out), []string{root.AvdName(i), "1"}) {
		return errs.Newf(errs.NotReady, "实例 %d 未就绪或设备编号不符", i)
	}
	return nil
}

// importInstanceEach moves the plans one by one; a failed app is recorded and
// the next one goes on. A cancel stops the loop.
func (m *Service) importInstanceEach(ctx context.Context, src, dst importDevice, plans []instanceGamePlan, progress func(Progress)) []GameImportResult {
	results := make([]GameImportResult, 0, len(plans))
	for k, plan := range plans {
		if err := contract.CtxErr(ctx); err != nil {
			r := GameImportResult{Package: plan.Package, Name: plan.Name, Incomplete: true, Error: err.Error(), Retry: "safe"}
			for _, res := range plan.Resources {
				r.ResourcesLeft = append(r.ResourcesLeft, res.Path)
			}
			results = append(results, r)
			break
		}
		if progress != nil {
			progress(Progress{Step: "copy", Message: fmt.Sprintf("正在导入 %s（第 %d/%d 个应用）", plan.Package, k+1, len(plans))})
		}
		r, err := importInstanceGameFunc(ctx, src, dst, plan, progress)
		if err != nil {
			r.Error = err.Error()
		}
		results = append(results, r)
		if contract.CtxErr(ctx) != nil {
			break
		}
	}
	if len(results) > 0 {
		results[len(results)-1].Notice = ImportInstanceNotice
	}
	return results
}

// importInstanceGameFunc is replaced in tests.
var importInstanceGameFunc = importInstanceGame

// instanceAPKCompare is how the target's installed APKs compare with the source's: equal (they can be reused),
// different (both sides were hashed and differ) or not compared (a cancel, a timeout or a hash that failed).
// Only "different" justifies asking the user to enable overwrite.
type instanceAPKCompare int

const (
	instanceAPKNotCompared instanceAPKCompare = iota
	instanceAPKSame
	instanceAPKDifferent
)

// importInstanceGame moves one app: installs its APKs, checks their hashes
// against the source, then unpacks its resources as the app's own UID.
func importInstanceGame(ctx context.Context, src, dst importDevice, plan instanceGamePlan, progress func(Progress)) (result GameImportResult, retErr error) {
	result = GameImportResult{
		Package: plan.Package, Name: plan.Name,
		ResourceBytes: plan.ResourceBytes,
		SkippedFiles:  plan.SkippedFiles, SkippedBytes: plan.SkippedBytes, SkippedExample: plan.SkippedExample,
	}
	for _, r := range plan.Resources {
		result.ResourcesLeft = append(result.ResourcesLeft, r.Path)
	}
	var exists bool
	compare := instanceAPKNotCompared
	// A failure or cancel can leave the APK installed and some resource directories published. Say what is
	// there and whether another import can go on: the APK is reused only when it is the same one.
	defer func() {
		if len(result.SkippedDirs) > 0 {
			slices.Sort(result.SkippedDirs)
			dst.m.Log.Warnf("game import: %s skipped %d denied source resource directories", plan.Package, len(result.SkippedDirs))
		}
		if retErr == nil && !result.Incomplete {
			return
		}
		if compare == instanceAPKDifferent && !plan.Overwrite || result.APKHash == "mismatch" {
			result.Retry = "overwrite"
		} else {
			result.Retry = "safe"
		}
	}()
	installed, err := packageList(ctx, dst, "-u")
	if err != nil {
		return result, err
	}
	exists = slices.Contains(installed, plan.Package)
	var sourceHashes []string
	if exists {
		existing, err := apkPaths(ctx, dst, plan.Package)
		if err != nil {
			return result, err
		}
		if sourceHashes, err = apkHashes(ctx, src, plan.APKs); err != nil {
			return result, err
		}
		targetHashes, err := apkHashes(ctx, dst, existing)
		if err != nil {
			return result, err
		}
		if slices.Equal(sourceHashes, targetHashes) {
			compare = instanceAPKSame
		} else {
			compare = instanceAPKDifferent
			if !plan.Overwrite {
				return result, errs.Newf(errs.AlreadyExists, "目标已有不同的 %s 安装包，请启用覆盖导入或另选实例", plan.Package)
			}
		}
	}
	reuse := compare == instanceAPKSame
	p := &importProgress{pkg: plan.Package, total: plan.ResourceBytes, report: progress}
	if !reuse {
		result.APKBytes = plan.APKBytes
		p.total += plan.APKBytes
	}
	p.attach(ctx, !reuse)
	p.update()
	if !reuse {
		if err := removeStaleImportDirs(ctx, dst, []string{"/data/local/tmp"}); err != nil {
			return result, err
		}
		if err := copyAPKs(ctx, src, dst, plan.Package, plan.APKs, exists, plan.APKBytes, p); err != nil {
			result.Incomplete = true
			if e := contract.CtxErr(ctx); e != nil {
				return result, e
			}
			return result, err
		}
		installedAPKs, err := apkPaths(ctx, dst, plan.Package)
		if err != nil {
			result.Incomplete = true
			return result, err
		}
		if sourceHashes == nil {
			if sourceHashes, err = apkHashes(ctx, src, plan.APKs); err != nil {
				return result, err
			}
		}
		targetHashes, err := apkHashes(ctx, dst, installedAPKs)
		if err != nil {
			result.Incomplete = true
			return result, err
		}
		if !slices.Equal(sourceHashes, targetHashes) {
			result.APKHash, result.Incomplete = "mismatch", true
			return result, errs.Newf(errs.Internal, "安装包哈希不一致：源 %s，目标 %s",
				strings.Join(sourceHashes, ","), strings.Join(targetHashes, ","))
		}
		result.APKHash = "match"
		p.resume() // the install and its hash check moved no bytes: the copy goes on
	} else {
		result.APKHash = "reused"
	}
	identity, err := appIdentity(ctx, dst, plan.Package)
	if err != nil {
		return result, err
	}
	resDev := dst.as(identity)
	var resourcePaths []string
	for _, r := range plan.Resources {
		resourcePaths = append(resourcePaths, r.Path)
	}
	if err := removeStaleImportDirs(ctx, resDev, resourceParents(resourcePaths)); err != nil {
		return result, err
	}
	// At the start of resource transfer, entire entries omitted by preflight
	// are already skipped. Report nested exclusions only after their item publishes.
	result.SkippedDirs = slices.Clone(plan.SkippedWholeDirs)
	for _, r := range plan.Resources {
		if err := checkGuestSpace(ctx, resDev, r.Path, r.Size); err != nil {
			result.Incomplete = true
			return result, err
		}
		if err := copyResourceSelected(ctx, src.as(plan.SourceIdentity), resDev, r.Path, r.Size, r.Unreadable, r.Example, plan.Overwrite, p, r.Excluded); err != nil {
			result.Incomplete = true
			if e := contract.CtxErr(ctx); e != nil {
				return result, e
			}
			return result, errs.Newf(errs.CodeOf(err), "导入 %s 失败：%v", r.Path, err)
		}
		result.ResourcesDone = append(result.ResourcesDone, r.Path)
		result.SkippedDirs = append(result.SkippedDirs, r.SkippedDirs...)
		result.ResourcesLeft = result.ResourcesLeft[1:]
	}
	if p.done != p.total {
		result.Incomplete = true
		return result, errs.New(errs.Internal, "源文件大小在导入期间发生变化，请退出游戏后重试")
	}
	p.update()
	return result, nil
}
