// Copyright 2026 jinghero. SPDX-License-Identifier: AGPL-3.0-or-later
package gameimport

// Importing games from a classic ModAVD instance into a new-engine instance
// (ModAVD/ModAVD#576 B12). Only the APKs and the public game resources move;
// the app's private data and the login state stay behind.

import (
	"context"
	"fmt"
	"modavd/internal/emu/contract"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"

	"modavd/internal/avd"
	"modavd/internal/engine"
	"modavd/internal/errs"
	"modavd/internal/gamesource"
	"modavd/internal/host"
)

const (
	// importMemoryMarginMB is what each instance that still has to start gets
	// above its configured memory: the emulator, adb and the manager need room
	// too, and a computer at its last few hundred MB swaps the boot to death.
	importMemoryMarginMB = 1024
	// ImportInstanceNotice is the result's reminder: the move copies no login state.
	ImportInstanceNotice = "登录状态没有搬，请在新实例里重新登录。"
	// importSpaceSlack covers tar and pm metadata, small files and dex
	// optimization on top of the counted bytes.
	importSpaceSlack = int64(64) << 20
)

// ImportApp is one movable app of a source instance, as the import dialog lists it.
type ImportApp struct {
	Package        string   `json:"package"`
	Name           string   `json:"name,omitempty"`
	APKBytes       int64    `json:"apk_bytes"`
	ResourceBytes  int64    `json:"resource_bytes"`
	SkippedFiles   int      `json:"skipped_files,omitempty"`
	SkippedExample string   `json:"skipped_example,omitempty"`
	SkippedDirs    []string `json:"skipped_dirs,omitempty"` // relative to /sdcard/Android
	// EstimateSeconds is how long importing this app alone is expected to take, as things stand when it is listed
	// (EstimateImportGames has the same for a choice of apps).
	EstimateSeconds int `json:"estimate_seconds,omitempty"`
}

func isClassicEngine(k engine.Kind) bool { return k == "" || k == engine.Classic }

func importEngineName(k engine.Kind) string {
	switch {
	case isClassicEngine(k):
		return "经典实例"
	case k == engine.Next:
		return "新类型实例"
	}
	return fmt.Sprintf("引擎 %q 的实例", string(k))
}

// importDirection is the one allowed direction: classic source, new-engine target.
func importDirection(source, target *avd.Instance) error {
	if source.Index == target.Index {
		return errs.New(errs.InvalidArgument, "源实例和目标实例不能是同一台")
	}
	if !isClassicEngine(source.Engine) {
		return errs.Newf(errs.Unsupported, "只能从经典实例导入：源实例 %d 是%s", source.Index, importEngineName(source.Engine))
	}
	if target.Engine != engine.Next {
		return errs.Newf(errs.Unsupported, "只能导入到新类型实例：目标实例 %d 是%s", target.Index, importEngineName(target.Engine))
	}
	return nil
}

// noImportTarget is "no target instance named": a local ModAVD source is never
// listed or browsed without one.
const noImportTarget = -1

// listExternalSources lists the MuMu and LDPlayer sources. A variable for tests.
var listExternalSources = gamesource.List

// SourcePlayers is /api/game-sources and `modavd game-sources`: the external
// emulators, plus this root's classic instances when the import's target is a
// new-engine instance of this root (see importSourceList) and the new engine is
// offered (see newEngineOffered). A classic target, or none, gets the external
// emulators only, so the page never offers a source the import would refuse
// after starting it. The target's engine is read strictly.
func (m *Service) SourcePlayers(ctx context.Context, target int) ([]gamesource.Player, error) {
	players, err := listExternalSources(ctx)
	if err != nil {
		return nil, err
	}
	if target < 0 || !newEngineOffered() {
		return players, nil
	}
	if _, err := m.instance(target); err != nil {
		return nil, err
	}
	kind, err := m.readInstanceEngine(target, "没有列出本机来源")
	if err != nil {
		return nil, err
	}
	var instances []InstanceSummary
	if kind == engine.Next { // only a new-engine target lists this root's instances
		instances, err = m.listInstances(ctx)
		if err != nil {
			return nil, err
		}
	}
	return importSourceList(kind, players, instances), nil
}

// importSourceList is the source list of an import into a target of engine
// targetKind, given the external emulators and this root's instances: the
// external ones always, plus this root's classic instances (the only local
// source an import accepts) when the target is a new-engine instance. It never
// changes its arguments and does not look at the platform, the root or the
// preview mechanism: those are checked by its caller.
func importSourceList(targetKind engine.Kind, external []gamesource.Player, instances []InstanceSummary) []gamesource.Player {
	players := slices.Clone(external)
	if targetKind != engine.Next {
		return players
	}
	for _, in := range instances {
		if in.Engine != "" { // classic only: an instance without the key
			continue
		}
		players = append(players, gamesource.Player{
			Source:  gamesource.Source{Kind: "modavd", Index: in.Index},
			Name:    in.Title,
			Running: in.Running,
			Ready:   in.Booted,
			Port:    in.AdbPort,
		})
	}
	return players
}

// checkImportTarget is the direction check of a local source for browsing, run
// before the source instance is started: the same importDirection the import
// itself ends with, against the target's engine read strictly (an unreadable or
// unknown engine is refused, never taken for classic or new).
func (m *Service) checkImportTarget(srcIn *avd.Instance, target int) error {
	if target < 0 {
		return errs.New(errs.InvalidArgument, "请选择要导入到的目标实例")
	}
	if _, err := m.instance(target); err != nil {
		return err
	}
	kind, err := m.readInstanceEngine(target, "没有启动源实例")
	if err != nil {
		return err
	}
	return importDirection(srcIn, &avd.Instance{Index: target, Engine: kind})
}

// newEngineOffered reports whether the new engine, the only target of an
// instance import, is open: with no preview mechanism in front of it (this
// version) it always is. Whether the host can run it is checked where an
// instance is created or started.
func newEngineOffered() bool {
	spec, _ := engine.For(engine.Next)
	return engine.Offered(spec)
}

// previewOff is the one error of a new-engine entry point while the preview
// mechanism, when one is in front of the engine, keeps it closed.
func previewOff() error {
	return errs.New(errs.Unsupported, "新引擎还是预览功能，还没有打开").
		WithAdvice("设置环境变量 " + engine.PreviewEnv + "=1 后再试")
}

// CheckLocalImportData refuses a per-game data list for a local instance source:
// such an import moves each app's whole Android/data/<pkg> and
// Android/obb/<pkg> directories, so a list of subdirectories cannot be honored.
// The CLI (through ImportGames) and the manager's HTTP entry share it, and it
// runs before anything is started or written.
func CheckLocalImportData(source gamesource.Source, games []ImportGame) error {
	if source.Kind != "modavd" {
		return nil
	}
	for _, g := range games {
		if len(g.Data) > 0 {
			return errs.New(errs.InvalidArgument, "从本机实例导入时会复制整个游戏，不能只选部分目录")
		}
	}
	return nil
}

// checkLocalSource is the one gate of a local (modavd) source, shared by listing
// apps, browsing files and importing, and always before anything may start the
// source: the new engine must be offered (see newEngineOffered), the instance
// must exist in this root,
// and it must be a classic one. An external emulator's source is not this
// root's: it passes untouched, with a nil instance.
func (m *Service) checkLocalSource(source gamesource.Source) (*avd.Instance, error) {
	if source.Kind != "modavd" {
		return nil, nil
	}
	if !newEngineOffered() {
		return nil, previewOff()
	}
	in, err := m.instance(source.Index)
	if err != nil {
		return nil, err
	}
	if !isClassicEngine(in.Engine) {
		return nil, errs.Newf(errs.Unsupported, "源实例 %d 是%s，只能从经典实例搬", source.Index, importEngineName(in.Engine))
	}
	return in, nil
}

// SourceApps lists a classic instance's third-party apps with the bytes they take
// (APK plus the public data and OBB directories), starting the instance if needed.
// target is the instance the import would go into: a target the import could not
// go into is refused before the source is started.
func (m *Service) SourceApps(ctx context.Context, source gamesource.Source, target int) ([]ImportApp, error) {
	return m.sourceApps(ctx, source, target, appNames)
}

func (m *Service) sourceApps(ctx context.Context, source gamesource.Source, target int, names appNameLookup) ([]ImportApp, error) {
	if source.Kind != "modavd" {
		return nil, errs.New(errs.Unsupported, "只有本机 ModAVD 实例能列出可搬的应用")
	}
	d, err := m.gameSource(ctx, source, target)
	if err != nil {
		return nil, err
	}
	apps, err := listImportAppsWith(ctx, d, names)
	if err != nil {
		return nil, err
	}
	for k := range apps {
		apps[k].EstimateSeconds = m.importEstimate(source, target, apps[k:k+1]).Seconds
	}
	return apps, nil
}

// importEstimate is the time of importing apps from a local source into target as things are now: the instances
// that are not running still have to start, and the ones this import starts or takes over from browsing are shut
// down at the end. The bytes are the ones the source counted for the listing; nothing is scanned again.
func (m *Service) importEstimate(source gamesource.Source, target int, apps []ImportApp) ImportEstimate {
	var bytes int64
	for _, a := range apps {
		bytes += max(0, a.APKBytes) + max(0, a.ResourceBytes)
	}
	srcRunning, _ := m.instanceRunning(source.Index)
	dstRunning, _ := m.instanceRunning(target)
	return estimateLocalImport(bytes, len(apps), srcRunning, dstRunning, m.hasTemporary(source.Index), m.hasTemporary(target), m.lastImportSpeed(source.Kind))
}

// estimateLocalImport is the estimate from what the state of the two instances says: the ones that are not running are
// started and shut down by the import, and so are the ones browsing started (srcBrowse, dstBrowse: the import takes
// their boot over).
func estimateLocalImport(bytes int64, apps int, srcRunning, dstRunning, srcBrowse, dstBrowse bool, lastSpeed float64) ImportEstimate {
	return EstimateImportTime(ImportEstimateInput{
		Bytes: bytes, Installs: apps,
		BootSource: !srcRunning, BootTarget: !dstRunning,
		StopSource: !srcRunning || srcBrowse,
		StopTarget: !dstRunning || dstBrowse,
		LastSpeed:  lastSpeed,
	})
}

// EstimateImportGames is POST /api/game-sources/estimate: the time of importing the chosen apps from a source into
// target, before the user confirms. A local ModAVD source: the sizes are the ones the listing gave (the dialog
// passes them back), so nothing is scanned and nothing is started; a source or target an import could not use is
// refused as the listing refuses it. MuMu and LDPlayer: the sizes are counted on the running source (estimateExternal).
func (m *Service) EstimateImportGames(ctx context.Context, target int, source gamesource.Source, games []ImportEstimateGame) (ImportEstimate, error) {
	if source.Kind != "modavd" {
		return m.estimateExternal(ctx, source, games)
	}
	apps := make([]ImportApp, len(games))
	for k, g := range games {
		if len(g.Data) > 0 {
			return ImportEstimate{}, errs.New(errs.InvalidArgument, "从本机实例导入时会复制整个游戏，不能只选部分目录")
		}
		apps[k] = g.ImportApp
	}
	srcIn, err := m.checkLocalSource(source)
	if err != nil {
		return ImportEstimate{}, err
	}
	if err := m.checkImportTarget(srcIn, target); err != nil {
		return ImportEstimate{}, err
	}
	if len(apps) == 0 {
		return ImportEstimate{}, errs.New(errs.InvalidArgument, "请选择第三方应用")
	}
	for _, a := range apps {
		if a.APKBytes < 0 || a.ResourceBytes < 0 {
			return ImportEstimate{}, errs.New(errs.InvalidArgument, "应用的大小不能是负数")
		}
	}
	return m.importEstimate(source, target, apps), nil
}

// ensureInstanceRunning starts instance i headless when it is off. false: it was already running.
// A boot started here is recorded (game_import_boot.go), so a browse end or an import can shut that boot down.
func (m *Service) ensureInstanceRunning(ctx context.Context, i int) (bool, error) {
	if _, ok, err := m.qemuOf(i); err != nil {
		return false, err
	} else if ok {
		return false, nil
	}
	b, ok, err := m.startTemporary(ctx, i, BootOptions{Headless: true, NoBridge: true})
	if ok {
		// Even a canceled start may have left the launcher (or qemu) running: the record lets the browse end
		// or the idle timer shut exactly that boot down.
		m.rememberTemporary(b)
	}
	if err != nil {
		return false, err
	}
	return true, nil
}

// connectInstance connects to instance i's own adb port and waits for Android.
func (m *Service) connectInstance(ctx context.Context, i int) (importDevice, error) {
	return m.connectBooted(ctx, m.Root.Ports().Adb(i))
}

// connectBooted waits until the device at port answers as a booted Android.
// It gives up after a minute, keeping the connection only when it succeeded.
func (m *Service) connectBooted(ctx context.Context, port int) (importDevice, error) {
	deadline, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	var opened importDevice
	created := false
	var last error
	for {
		d, err := m.connectImportDevice(deadline, port)
		if d.serial != "" {
			opened, created = d, created || d.fresh
		}
		if err == nil {
			var state string
			state, err = d.shell(deadline, "getprop sys.boot_completed; pm path --user 0 android")
			if err == nil && strings.HasPrefix(strings.ReplaceAll(strings.TrimSpace(state), "\r", ""), "1\npackage:") {
				d.fresh = created
				return d, nil
			}
		}
		if err != nil {
			last = err
		}
		if deadline.Err() != nil {
			opened.fresh = created
			opened.disconnect()
			if ctx.Err() != nil {
				return importDevice{}, contract.CtxErr(ctx)
			}
			msg := errs.Newf(errs.Timeout, "等待实例的 Android 服务超时（端口 %d）", port)
			if last != nil {
				msg.WithAdvice(last.Error())
			}
			return importDevice{}, msg
		}
		select {
		case <-deadline.Done():
		case <-time.After(2 * time.Second):
		}
	}
}

// listImportApps lists the third-party apps of d, sizes included.
func listImportApps(ctx context.Context, d importDevice) ([]ImportApp, error) {
	return listImportAppsWith(ctx, d, appNames)
}

type appNameLookup func(context.Context, importDevice, []string) (map[string]string, error)

func listImportAppsWith(ctx context.Context, d importDevice, lookup appNameLookup) ([]ImportApp, error) {
	pkgs, err := packageList(ctx, d, "-3")
	if err != nil {
		return nil, err
	}
	names, err := lookup(ctx, d, pkgs)
	if err != nil {
		return nil, err
	}
	apps := make([]ImportApp, 0, len(pkgs))
	for _, pkg := range pkgs {
		plan, err := planInstanceGame(ctx, d, pkg, false)
		if err != nil {
			return nil, err
		}
		apps = append(apps, ImportApp{
			Package: pkg, Name: names[pkg],
			APKBytes: plan.APKBytes, ResourceBytes: plan.ResourceBytes,
			SkippedFiles: plan.SkippedFiles, SkippedExample: plan.SkippedExample, SkippedDirs: plan.plannedSkippedDirs(),
		})
	}
	return apps, nil
}

// parseAppNames reads the records "name\x1f...nonLocalizedLabel=..." of appNames.
func parseAppNames(out string, pkgs []string) map[string]string {
	names := make(map[string]string, len(pkgs))
	for _, pkg := range pkgs {
		names[pkg] = pkg
	}
	for _, record := range strings.Split(out, "\x1e") {
		pkg, body, ok := strings.Cut(record, "\x1f")
		pkg = strings.TrimSpace(pkg)
		if !ok {
			continue
		}
		if _, known := names[pkg]; !known {
			continue
		}
		for line := range strings.SplitSeq(body, "\n") {
			label, ok := strings.CutPrefix(strings.TrimSpace(line), "nonLocalizedLabel=")
			if !ok || label == "" || label == "null" {
				continue
			}
			names[pkg] = label
			break
		}
	}
	return names
}

// appNames asks the package service for each app's non-localized label. A
// localized label needs the app's resources, which the shell cannot resolve;
// the package name is the fallback.
func appNames(ctx context.Context, d importDevice, pkgs []string) (map[string]string, error) {
	if len(pkgs) == 0 {
		return map[string]string{}, nil
	}
	var quoted []string
	for _, pkg := range pkgs {
		if !validPackageName(pkg) {
			return nil, errs.New(errs.Internal, "源实例返回了无效的应用标识").WithOutput(fmt.Sprintf("package name: %q", pkg))
		}
		quoted = append(quoted, importQuote(pkg))
	}
	// A package without a label is ordinary data: grep exits 1 then, and that must not end the listing. The
	// loop's own status is 0; only a failed dumpsys is kept and returned as the command's failure.
	out, err := d.shell(ctx, "st=0; for p in "+strings.Join(quoted, " ")+
		"; do printf '\\036%s\\037' \"$p\"; o=$(dumpsys package \"$p\" 2>/dev/null) || { r=$?; [ \"$st\" -ne 0 ] || st=$r; }; "+
		"printf '%s\\n' \"$o\" | grep 'nonLocalizedLabel=' || :; done; exit \"$st\"")
	if err != nil {
		return nil, err
	}
	return parseAppNames(out, pkgs), nil
}

// instanceResource is one top-level entry of an app's public data or OBB
// directory, counted on the source.
type instanceResource struct {
	Path            string
	Size            int64 // readable bytes
	Unreadable      int
	UnreadableBytes int64
	Example         string
	Excluded        []string // confirmed entries not in the source transfer, relative to this item's parent
	SkippedDirs     []string // denied directories in this item, relative to /sdcard/Android
}

// instanceGamePlan is everything one app needs: its APKs and its resources,
// counted once before the target boots and used again by the move.
type instanceGamePlan struct {
	Package          string
	Name             string
	APKs             []string
	APKBytes         int64
	Resources        []instanceResource
	ResourceBytes    int64
	SkippedFiles     int
	SkippedBytes     int64
	SkippedExample   string
	SkippedWholeDirs []string // entries entirely omitted by preflight, relative to /sdcard/Android
	Overwrite        bool
	// SourceIdentity is the app's own UID on the source, when it could be used there. Resources are listed, counted
	// and packed as it, so a directory the shell cannot enter is still read. Zero: read as the shell.
	SourceIdentity suIdentity
}

// Browsing shows every planned omission. The result only reports completed omissions.
func (p instanceGamePlan) plannedSkippedDirs() []string {
	dirs := slices.Clone(p.SkippedWholeDirs)
	for _, res := range p.Resources {
		dirs = append(dirs, res.SkippedDirs...)
	}
	slices.Sort(dirs)
	return dirs
}

func instanceResourceRoots(pkg string) []string {
	return []string{"/sdcard/Android/data/" + pkg, "/sdcard/Android/obb/" + pkg}
}

// planInstanceGame counts an app's APKs and resources on the source. asApp reads them as the app's own UID when
// that works; false reads as the shell only, with no su at all.
func planInstanceGame(ctx context.Context, src importDevice, pkg string, asApp bool) (instanceGamePlan, error) {
	plan := instanceGamePlan{Package: pkg}
	if !validPackageName(pkg) {
		return plan, errs.New(errs.InvalidArgument, "请选择第三方应用")
	}
	apks, err := apkPaths(ctx, src, pkg)
	if err != nil {
		return plan, err
	}
	plan.APKs = apks
	if plan.APKBytes, err = importSize(ctx, src, apks); err != nil {
		return plan, err
	}
	// Only the game the user picked is read as its own UID. Listing every app reads as the shell: what it cannot
	// read is shown as partial, and picking the game reads it again with the app's identity.
	if asApp {
		plan.SourceIdentity = sourceAppIdentity(ctx, src, pkg)
	}
	reader := src.as(plan.SourceIdentity)
	for _, dir := range instanceResourceRoots(pkg) {
		resources, skippedWhole, err := planResources(ctx, reader, dir)
		if err != nil {
			return plan, err
		}
		plan.Resources = append(plan.Resources, resources...)
		plan.SkippedWholeDirs = append(plan.SkippedWholeDirs, skippedWhole...)
		for _, res := range resources {
			plan.ResourceBytes += res.Size
			plan.SkippedFiles += res.Unreadable
			plan.SkippedBytes += res.UnreadableBytes
			if plan.SkippedExample == "" {
				plan.SkippedExample = res.Example
			}
		}
	}
	return plan, nil
}

// sourceAppIdentity is the su identity of the app's UID on the source, or the zero identity when there is none to
// use (no su, no such app, the app's UID unknown). Reading as the shell is the fallback then.
func sourceAppIdentity(ctx context.Context, src importDevice, pkg string) suIdentity {
	id, err := appIdentity(ctx, src, pkg)
	if err != nil {
		src.m.Log.Debugf("game import: %s has no usable app identity on the source (%v), reading as shell", pkg, err)
		return suIdentity{}
	}
	if _, err := src.as(id).shell(ctx, "cd /sdcard/Android && true"); err != nil {
		src.m.Log.Debugf("game import: su as the app of %s failed on the source (%v), reading as shell", pkg, err)
		return suIdentity{}
	}
	return id
}

// planResources counts the top-level entries of one resource root. The move
// copies each entry, so the package directory itself can be the staging
// parent: it belongs to the app, while the root's parent does not.
// Size leaves out the files the shell cannot read: the tar stream skips them.
// The separate list identifies only entire entries omitted during preflight.
func planResources(ctx context.Context, d importDevice, dir string) ([]instanceResource, []string, error) {
	base := strings.TrimPrefix(dir, "/sdcard/Android/")
	entries, err := listResourceDir(ctx, d, base, "")
	if err != nil {
		if resourcePermissionDenied(err) {
			dirs, probeErr := deniedImportDirs(ctx, d, dir)
			if probeErr != nil {
				return nil, nil, probeErr
			}
			if slices.Contains(dirs, "./"+path.Base(dir)) {
				return nil, []string{base}, nil
			}
		}
		return nil, nil, err
	}
	var out []instanceResource
	var skippedWhole []string
	for _, e := range entries {
		full := path.Join(dir, e.Name)
		res, err := countInstanceResource(ctx, d, full)
		if resourcePermissionDenied(err) && e.Directory {
			replanned, dirs, probeErr := planRestrictedResource(ctx, d, full)
			if probeErr != nil {
				return nil, nil, probeErr
			}
			if len(dirs) > 0 {
				paths := skippedImportDirs(full, dirs)
				if replanned.Path != "" {
					replanned.SkippedDirs = paths
					out = append(out, replanned)
				} else {
					skippedWhole = append(skippedWhole, paths...)
				}
				continue
			}
		}
		if err != nil {
			return nil, nil, err
		}
		out = append(out, res)
	}
	return out, skippedWhole, nil
}

func countInstanceResource(ctx context.Context, d importDevice, full string) (instanceResource, error) {
	total, err := importSize(ctx, d, []string{full})
	if err != nil {
		return instanceResource{}, err
	}
	n, unreadable, example, err := unreadableFiles(ctx, d, full)
	if err != nil {
		return instanceResource{}, err
	}
	return instanceResource{Path: full, Size: total - unreadable, Unreadable: n, UnreadableBytes: unreadable, Example: example}, nil
}

// importMemoryPlan is the memory two instances need together and what the
// computer has now. Only instances that still have to start are counted.
type importMemoryPlan struct {
	SourceMB, TargetMB           int
	SourceRunning, TargetRunning bool
	MarginMB                     int
	NeedMB                       int
	AvailPhysMB, AvailCommitMB   int
	ShortMB                      int
}

func planImportMemory(sourceMB, targetMB int, sourceRunning, targetRunning bool, sys host.SystemMemory) importMemoryPlan {
	p := importMemoryPlan{
		SourceMB: sourceMB, TargetMB: targetMB,
		SourceRunning: sourceRunning, TargetRunning: targetRunning,
		AvailPhysMB: int(sys.AvailPhys >> 20),
	}
	limit, committed := int64(sys.CommitLimit>>20), int64(sys.Committed>>20)
	if committed > limit {
		committed = limit
	}
	p.AvailCommitMB = int(max(0, limit-committed))
	if !sourceRunning {
		p.NeedMB += sourceMB
		p.MarginMB += importMemoryMarginMB
	}
	if !targetRunning {
		p.NeedMB += targetMB
		p.MarginMB += importMemoryMarginMB
	}
	p.NeedMB += p.MarginMB
	if short := p.NeedMB - min(p.AvailPhysMB, p.AvailCommitMB); short > 0 {
		p.ShortMB = short
	}
	return p
}

func (p importMemoryPlan) check() error {
	if p.NeedMB <= p.AvailPhysMB && p.NeedMB <= p.AvailCommitMB {
		return nil
	}
	state := func(running bool) string {
		if running {
			return "（已开着，不重复算）"
		}
		return ""
	}
	return errs.Newf(errs.PrecheckFailed,
		"内存不够：需要 %d MB（源 %d MB%s + 目标 %d MB%s + 余量 %d MB），现在可用物理内存 %d MB、可用提交 %d MB，差 %d MB",
		p.NeedMB, p.SourceMB, state(p.SourceRunning), p.TargetMB, state(p.TargetRunning),
		p.MarginMB, p.AvailPhysMB, p.AvailCommitMB, p.ShortMB)
}

// importSpaceError is the disk check of one place: what is needed, what is there.
func importSpaceError(what string, need, free int64) error {
	if free < 0 {
		return errs.Newf(errs.PrecheckFailed, "读不到%s的剩余空间", what)
	}
	if need <= free {
		return nil
	}
	return errs.Newf(errs.PrecheckFailed, "%s空间不够：需要 %s，现在只有 %s，差 %s", what, gib(need), gib(free), gib(need-free))
}

// dfAvailableKB reads the available KB of a POSIX df -Pk output.
func dfAvailableKB(out string) (int64, error) {
	lines := strings.Split(strings.TrimSpace(out), "\n")
	fields := strings.Fields(lines[len(lines)-1])
	if len(fields) < 4 {
		return 0, errs.New(errs.Internal, "无法确认目标实例还有多少可用空间").WithOutput(fmt.Sprintf("df: %q", out))
	}
	kb, err := strconv.ParseInt(fields[3], 10, 64)
	if err != nil || kb < 0 {
		return 0, errs.New(errs.Internal, "无法确认目标实例还有多少可用空间").WithOutput(fmt.Sprintf("df: %q", out))
	}
	return kb, nil
}

// targetDataFree is the free space of the target's /data before the move: the
// guest's own answer when it runs, the last boot's reading when it belongs to
// the configured size, or else the partition size minus what the data disk
// files already take on the host (a sparse disk grows with what the guest writes).
func (m *Service) targetDataFree(ctx context.Context, in *avd.Instance, dev *importDevice) (free int64, from string, err error) {
	if dev != nil {
		out, e := dev.shell(ctx, "df -Pk /data")
		if e == nil {
			if kb, e := dfAvailableKB(out); e == nil && kb <= (1<<62)/1024 {
				return kb * 1024, "客体现在", nil
			}
		}
		if in.NextPlay() {
			return 0, "", errs.Newf(errs.PrecheckFailed, "读不到%s的剩余空间", "目标实例的数据盘")
		}
	}
	configured := avd.AutoDataPartitionGB
	if gb, ok := in.DataPartitionGB(); ok && gb > 0 {
		configured = gb
	}
	if rec, ok := m.readDataSpace(in.Index); ok && rec.SizeGB == configured {
		from := "上次开机时"
		if rec.At > 0 {
			from += " " + time.Unix(rec.At, 0).Format("2006-01-02 15:04")
		}
		return rec.FreeBytes, from, nil
	}
	hostBytes := m.hostDataBytes(in.Dir, in.Engine)
	if hostBytes < 0 {
		hostBytes = 0
	}
	free = int64(configured)<<30 - dataSizeSlack - hostBytes
	return max(0, free), "按数据盘大小估算", nil
}

// TargetDataFreeWithShell runs targetDataFree against a custom guest shell (for integration tests).
func (m *Service) TargetDataFreeWithShell(ctx context.Context, in *avd.Instance, exec func(context.Context, ...string) (string, error)) (int64, string, error) {
	dev := importDevice{m: m, exec: exec}
	return m.targetDataFree(ctx, in, &dev)
}

// precheckImportDisk checks the target's data disk and the host volume of its
// data disk against need, before the target boots.
func (m *Service) precheckImportDisk(ctx context.Context, in *avd.Instance, dev *importDevice, need int64, report func(Progress)) error {
	free, from, err := m.targetDataFree(ctx, in, dev)
	if err != nil {
		return err
	}
	if report != nil {
		report(Progress{Step: "precheck", Message: fmt.Sprintf("预检：目标实例数据盘需要 %s，现在可用 %s（%s）", gib(need), gib(free), from)})
	}
	if err := importSpaceError("目标实例的数据盘", need, free); err != nil {
		return err
	}
	hostFree, err := m.diskFree(in.Dir)
	if err != nil {
		return errs.Wrap(errs.PrecheckFailed, err, "无法读取电脑磁盘的剩余空间")
	}
	hostFreeBytes := int64(min(hostFree, uint64(1)<<62))
	if report != nil {
		report(Progress{Step: "precheck", Message: fmt.Sprintf("预检：宿主盘需要 %s，现在可用 %s", gib(need), gib(hostFreeBytes))})
	}
	return importSpaceError("宿主盘", need, hostFreeBytes)
}
