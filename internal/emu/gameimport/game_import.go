// Copyright 2026 jinghero. SPDX-License-Identifier: AGPL-3.0-or-later
package gameimport

import (
	"context"
	"fmt"
	"io"
	"math"
	"modavd/internal/emu/contract"
	"path"
	"slices"
	"sort"
	"strconv"
	"strings"

	"modavd/internal/errs"
	"modavd/internal/gamesource"
	"modavd/internal/host"
	"modavd/internal/root"
)

type ImportGame struct {
	Package   string   `json:"package"`
	Data      []string `json:"data,omitempty"`
	Overwrite bool     `json:"overwrite,omitempty"`
}
type GameImportResult struct {
	Package       string `json:"package"`
	APKBytes      int64  `json:"apk_bytes"`
	ResourceBytes int64  `json:"resource_bytes"`
	// Local imports populate the fields below. External imports set Incomplete
	// and Error on cancellation. Direct ADB also reports SkippedFiles.
	Name string `json:"name,omitempty"`
	// APKHash: "match" (installed and the source and target hashes agree),
	// "mismatch" (they do not) or "reused" (the same APKs were already there).
	APKHash        string   `json:"apk_hash,omitempty"`
	SkippedFiles   int      `json:"skipped_files,omitempty"`
	SkippedBytes   int64    `json:"skipped_bytes,omitempty"`
	SkippedExample string   `json:"skipped_example,omitempty"`
	SkippedDirs    []string `json:"skipped_dirs,omitempty"` // relative to /sdcard/Android
	// Incomplete: the app was only partly moved (a failure or a cancel).
	Incomplete bool   `json:"incomplete,omitempty"`
	Error      string `json:"error,omitempty"`
	// ResourcesDone and ResourcesLeft: the resource directories already published in the target and the ones
	// not finished (all of them while the APK step is running). A cancel or failure leaves both.
	ResourcesDone []string `json:"resources_done,omitempty"`
	ResourcesLeft []string `json:"resources_left,omitempty"`
	// Retry, when the app did not finish: what importing it again needs. "safe": the APKs in the target are
	// absent or the same as the source (they are reused), or the comparison did not finish (a retry compares
	// again). "overwrite": the comparison confirmed the target has different APKs, so the import needs 覆盖
	// (it never uninstalls the app that is there).
	Retry string `json:"retry,omitempty"`
	// Notice is a reminder for the user, set on the last result.
	Notice string `json:"notice,omitempty"`
}

func apkPaths(ctx context.Context, d importDevice, pkg string) ([]string, error) {
	out, err := d.shell(ctx, "pm path --user 0 "+pkg)
	if err != nil {
		return nil, err
	}
	files := []string{}
	names := map[string]bool{}
	for _, line := range strings.Fields(out) {
		f, ok := strings.CutPrefix(line, "package:")
		name := path.Base(f)
		if !ok || !strings.HasPrefix(f, "/") || !resourcePath(strings.TrimPrefix(f, "/")) || !strings.HasSuffix(name, ".apk") || names[name] {
			return nil, fmt.Errorf("pm path: %q", line)
		}
		names[name] = true
		files = append(files, f)
	}
	// MuMu installs some games as one /pcgame/game-app/<random>.apk with no base.apk. A single APK is the whole app.
	if !names["base.apk"] && len(files) != 1 {
		return nil, fmt.Errorf("pm path %s: base.apk", pkg)
	}
	sort.Slice(files, func(i, j int) bool { return path.Base(files[i]) < path.Base(files[j]) })
	return files, nil
}

func apkHashes(ctx context.Context, d importDevice, files []string) ([]string, error) {
	var args []string
	for _, f := range files {
		args = append(args, importQuote(f))
	}
	out, err := d.shell(ctx, "sha256sum "+strings.Join(args, " "))
	if err != nil {
		return nil, err
	}
	var sums []string
	for line := range strings.SplitSeq(strings.TrimSpace(out), "\n") {
		f := strings.Fields(line)
		if len(f) < 2 || len(f[0]) != 64 {
			return nil, fmt.Errorf("sha256sum: %q", line)
		}
		sums = append(sums, f[0])
	}
	if len(sums) != len(files) {
		return nil, io.ErrUnexpectedEOF
	}
	sort.Strings(sums)
	return sums, nil
}

func copyAPKs(ctx context.Context, src, dst importDevice, pkg string, files []string, replace bool, want int64, p *importProgress) error {
	dir, cleanup, err := dst.stage(ctx, "/data/local/tmp")
	if err != nil {
		return err
	}
	defer cleanup()
	mode := "-R"
	if replace {
		mode = "-r"
	}
	before := p.done
	args := []string{"pm install", mode, "--user 0 --pkg", pkg}
	for _, f := range files {
		target := importQuote(path.Join(dir, path.Base(f)))
		err := importStreamFunc(ctx, src, dst, "cat "+importQuote(f), "cat > "+target, func(w io.Writer, r io.Reader) error { _, err := io.Copy(io.MultiWriter(w, p), r); return err })
		if err != nil {
			return err
		}
		args = append(args, target)
	}
	if p.done-before != want {
		return errs.New(errs.Internal, "源文件大小在导入期间发生变化，请退出游戏后重试")
	}
	// The install moves no bytes: the caller ends the pause (p.resume) when it is done with the APK.
	p.pause()
	if err := checkGamesStopped(ctx, src, dst, []ImportGame{{Package: pkg}}); err != nil {
		return err
	}
	out, err := dst.shell(ctx, importLive+"chmod 755 "+importQuote(dir)+" && "+strings.Join(args, " "))
	if err != nil {
		return err
	}
	if strings.TrimSpace(out) != "Success" {
		return installRefused(pkg, out).WithOutput(contract.Tail(out, 400))
	}
	return nil
}

func resourcePaths(ctx context.Context, src importDevice, g ImportGame) ([]string, error) {
	var files []string
	for i, s := range g.Data {
		if !resourcePath(s) {
			return nil, errs.New(errs.InvalidArgument, "请选择包内的资源路径")
		}
		for _, v := range g.Data[:i] {
			if v == s || strings.HasPrefix(v, s+"/") || strings.HasPrefix(s, v+"/") {
				return nil, errs.New(errs.InvalidArgument, "资源路径重复或相互包含")
			}
		}
		files = append(files, "/sdcard/Android/data/"+g.Package+"/"+s)
	}
	base := "obb/" + g.Package
	obbs, err := listResourceDir(ctx, src, base, "")
	if err != nil {
		return nil, err
	}
	for _, e := range obbs {
		if !e.Directory && strings.HasSuffix(strings.ToLower(e.Name), ".obb") {
			files = append(files, "/sdcard/Android/"+base+"/"+e.Name)
		}
	}
	return files, nil
}

func importSize(ctx context.Context, d importDevice, files []string) (int64, error) {
	if len(files) == 0 {
		return 0, nil
	}
	var args []string
	for _, f := range files {
		args = append(args, importQuote(f))
	}
	// Older Android find can exceed the guest's exec argument limit with -exec {} +.
	// Read NUL-delimited names and bound each stat invocation to 16 KiB of path bytes.
	out, err := d.shell(ctx, "export LC_ALL=C; set -o pipefail; find "+strings.Join(args, " ")+` -type f -print0 | {
		set --; used=0
		while IFS= read -r -d '' p; do
			size=$((${#p} + 1))
			if [ "$#" -gt 0 ] && [ $((used + size)) -gt 16384 ]; then
				stat -c %s "$@" || exit 1
				set --; used=0
			fi
			set -- "$@" "$p"; used=$((used + size))
		done
		if [ "$#" -gt 0 ]; then stat -c %s "$@"; fi
	}`)
	if err != nil {
		return 0, err // Even a failed find may have written some sizes.
	}
	var total int64
	for line := range strings.Lines(out) {
		n, err := strconv.ParseInt(strings.TrimRight(line, "\r\n"), 10, 64)
		if err != nil || n < 0 || n > math.MaxInt64-total {
			return 0, fmt.Errorf("invalid import size: %q", line)
		}
		total += n
	}
	return total, nil
}

// unreadableFiles lists the ordinary files below file that the shell user cannot read. The source tar skips them,
// so they are neither transferred nor part of the size to expect. The sizes are added up here: mksh arithmetic is 32 bits.
func unreadableFiles(ctx context.Context, d importDevice, file string) (n int, bytes int64, example string, err error) {
	out, err := d.shell(ctx, "set -o pipefail; find "+importQuote(file)+` -type f | { while IFS= read -r p; do [ -r "$p" ] && continue; z=$(stat -c %s "$p") || exit 1; printf '%s\t%s\n' "$z" "$p"; done; }`)
	if err != nil {
		return 0, 0, "", err
	}
	for line := range strings.SplitSeq(out, "\n") {
		line = strings.TrimSuffix(line, "\r")
		if line == "" {
			continue
		}
		size, p, ok := strings.Cut(line, "\t")
		z, e := strconv.ParseInt(size, 10, 64)
		if !ok || e != nil || z < 0 || p == "" {
			return 0, 0, "", fmt.Errorf("unreadable files: %q", line)
		}
		if n++; n == 1 {
			example = p
		}
		bytes += z
	}
	return n, bytes, example, nil
}

// The closest existing ancestor determines the filesystem for a new resource.
func checkGuestSpace(ctx context.Context, dst importDevice, target string, need int64) error {
	out, err := dst.shell(ctx, "p="+importQuote(target)+`; while [ ! -e "$p" ]; do p=${p%/*}; [ -n "$p" ] || exit 1; done; df -Pk "$p"`)
	if err != nil {
		return err
	}
	lines := strings.Split(strings.TrimSpace(out), "\n")
	fields := strings.Fields(lines[len(lines)-1])
	if len(fields) < 6 {
		return fmt.Errorf("df: %q", out)
	}
	kb, err := strconv.ParseInt(fields[3], 10, 64)
	if err != nil {
		return err
	}
	if kb < 0 || need > kb*1024 {
		return errs.Newf(errs.PrecheckFailed, "目标 %s 空间不足，需要 %d MiB", target, (need+(1<<20)-1)>>20)
	}
	return nil
}
func checkImportSpace(ctx context.Context, dst importDevice, need int64) error {
	if err := checkGuestSpace(ctx, dst, "/data", need); err != nil {
		return err
	}
	dir := dst.storageDir
	if dir == "" {
		dir = dst.m.Root.AvdHome()
	}
	free, err := host.DiskFree(dir)
	if err != nil {
		return err
	}
	if uint64(need) > free {
		return errs.Newf(errs.PrecheckFailed, "导入需要 %d MiB，请检查目标数据盘和电脑磁盘的剩余空间", (need+(1<<20)-1)>>20)
	}
	return nil
}

// suIdentity is who a command runs as through su: the app UID (also its primary GID) and its supplementary groups.
// The classic image's AOSP su takes "uid,gid,groups..."; the new engine's KernelSU su takes -g and -G options instead.
type suIdentity struct {
	uid    int
	groups []int
	ksu    bool
}

func (id suIdentity) set() bool { return id.uid != 0 }

// withGroup returns the identity with one more supplementary group; id itself is not changed.
func (id suIdentity) withGroup(g int) suIdentity {
	id.groups = append(slices.Clone(id.groups), g)
	return id
}

// args is what follows "su " on the command line, or empty when no app identity was set.
func (id suIdentity) args() string {
	if !id.set() {
		return ""
	}
	if id.ksu {
		s := fmt.Sprintf("-g %d", id.uid)
		for _, g := range id.groups {
			s += fmt.Sprintf(" -G %d", g)
		}
		return s + fmt.Sprintf(" %d", id.uid)
	}
	s := fmt.Sprintf("%d,%d", id.uid, id.uid)
	for _, g := range id.groups {
		s += fmt.Sprintf(",%d", g)
	}
	return s
}

// KernelSU starts its help with its name, sometimes followed by a version.
// On failure or any other prefix keep the AOSP form.
func probeKernelSU(ctx context.Context, dst importDevice) bool {
	dst.identity = suIdentity{}
	out, err := dst.shell(ctx, "su --help 2>&1 | head -n 1")
	first, _, _ := strings.Cut(out, "\n")
	ksu := err == nil && strings.HasPrefix(strings.TrimSpace(first), "KernelSU")
	if dst.m != nil {
		dst.m.Log.Debugf("game import su probe: KernelSU=%t failed=%t", ksu, err != nil)
	}
	return ksu
}

// appIdentity is the su identity that runs a command as the app's UID, with AID_EVERYBODY so it can traverse /storage.
func appIdentity(ctx context.Context, dst importDevice, pkg string) (suIdentity, error) {
	dst.identity = suIdentity{}
	out, err := dst.shell(ctx, "pm list packages -U --user 0 "+pkg)
	if err != nil {
		return suIdentity{}, err
	}
	for line := range strings.SplitSeq(out, "\n") {
		f := strings.Fields(line)
		if len(f) == 2 && f[0] == "package:"+pkg {
			uid, e := strconv.Atoi(strings.TrimPrefix(f[1], "uid:"))
			if e == nil && uid >= 10000 && uid < 100000 {
				return suIdentity{uid: uid, groups: []int{9997}, ksu: probeKernelSU(ctx, dst)}, nil
			}
		}
	}
	return suIdentity{}, errs.Newf(errs.NotReady, "无法确认 %s 的应用 UID", pkg)
}

func importGame(ctx context.Context, src, dst importDevice, g ImportGame, progress func(Progress)) (GameImportResult, error) {
	result := GameImportResult{Package: g.Package}
	apks, err := apkPaths(ctx, src, g.Package)
	if err != nil {
		return result, err
	}
	resources, err := resourcePaths(ctx, src, g)
	if err != nil {
		return result, err
	}
	installed, err := packageList(ctx, dst, "-u")
	if err != nil {
		return result, err
	}
	exists := slices.Contains(installed, g.Package)
	reuse := false
	if exists {
		existing, err := apkPaths(ctx, dst, g.Package)
		if err != nil {
			return result, err
		}
		a, err := apkHashes(ctx, src, apks)
		if err != nil {
			return result, err
		}
		b, err := apkHashes(ctx, dst, existing)
		if err != nil {
			return result, err
		}
		reuse = slices.Equal(a, b)
		if !reuse && !g.Overwrite {
			return result, errs.Newf(errs.AlreadyExists, "目标已有不同的 %s 安装包，请开启「覆盖已安装的游戏」（命令行加 --overwrite）或另选实例", g.Package)
		}
	}
	// The sizes were counted before the import started (ImportGames counts every game first, import_measure.go);
	// else they are counted here, as they always were.
	counted, ok := importSizesFor(ctx, g.Package, resources)
	if !ok {
		if !reuse {
			if counted.APKBytes, err = importSize(ctx, src, apks); err != nil {
				return result, err
			}
		}
		if counted.Sizes, counted.Skipped, counted.ResourceBytes, err = measureResources(ctx, src, resources); err != nil {
			return result, err
		}
	}
	if !reuse {
		result.APKBytes = counted.APKBytes
	}
	sizes, skipped := counted.Sizes, counted.Skipped
	result.ResourceBytes = counted.ResourceBytes
	// Staging directories left by an interrupted import still hold their data. Remove them before the space check.
	// The package's own directories belong to its app UID, so they wait for the UID unless the app is installed.
	if err := removeStaleImportDirs(ctx, dst, []string{"/data/local/tmp"}); err != nil {
		return result, err
	}
	var identity suIdentity
	if exists && len(resources) > 0 {
		if identity, err = appIdentity(ctx, dst, g.Package); err != nil {
			return result, err
		}
		if err := removeStaleImportDirs(ctx, dst.as(identity), resourceParents(resources)); err != nil {
			return result, err
		}
	}
	// pm holds its own copy of the APKs while installing them. Allow space for small files and dex optimization.
	if err := checkImportSpace(ctx, dst, 2*result.APKBytes+result.ResourceBytes+(64<<20)); err != nil {
		return result, err
	}
	p := importProgress{pkg: g.Package, total: result.APKBytes + result.ResourceBytes, report: progress}
	if job := importJobFrom(ctx); job != nil && !job.hasPlan() {
		// A job nobody planned (ImportGames plans it from the counts it made first): this game is all there is.
		job.setPlan([]int64{p.total})
		est := EstimateImportTime(ImportEstimateInput{Bytes: p.total, Installs: boolInt(!reuse), LastSpeed: dst.m.lastImportSpeed(job.kind)})
		reportImportEstimate(progress, est)
	}
	p.attach(ctx, !reuse)
	p.update()
	if !reuse {
		result.Incomplete = true // from here on the target can have a part of it
		if err := copyAPKs(ctx, src, dst, g.Package, apks, exists, result.APKBytes, &p); err != nil {
			return result, err
		}
		p.resume()
		// Updating the package can start its receivers. Recheck before writing resources.
		if len(resources) > 0 {
			if err := checkGamesStopped(ctx, src, dst, []ImportGame{g}); err != nil {
				return result, err
			}
		}
	}
	if len(resources) > 0 {
		if !identity.set() {
			if identity, err = appIdentity(ctx, dst, g.Package); err != nil {
				return result, err
			}
			if err := removeStaleImportDirs(ctx, dst.as(identity), resourceParents(resources)); err != nil {
				return result, err
			}
		}
		dst.identity = identity
	}
	for _, f := range resources {
		if err := checkGuestSpace(ctx, dst, f, sizes[f]); err != nil {
			return result, err
		}
		result.Incomplete = true
		if err := copyResource(ctx, src, dst, f, sizes[f], skipped[f].n, skipped[f].example, g.Overwrite, &p); err != nil {
			return result, errs.Newf(errs.CodeOf(err), "导入 %s 失败：%v", f, err)
		}
		if src.direct {
			result.SkippedFiles += skipped[f].n + p.skipped
		}
	}
	if p.done != p.total {
		return result, errs.New(errs.Internal, "源文件大小在导入期间发生变化，请退出游戏后重试")
	}
	p.update()
	result.Incomplete = false
	return result, nil
}

func (m *Service) ImportGames(ctx context.Context, target int, source gamesource.Source, games []ImportGame, progress func(Progress)) ([]GameImportResult, error) {
	if err := CheckLocalImportData(source, games); err != nil {
		return nil, err
	}
	runtime, err := m.Root.SnapshotRuntime()
	if err != nil {
		return nil, err
	}
	m = m.withRuntime(runtime)
	if _, err := m.instance(target); err != nil {
		return nil, err
	}
	if len(games) == 0 {
		return nil, errs.New(errs.InvalidArgument, "请选择第三方应用")
	}
	if source.Kind == "modavd" {
		return m.importFromInstance(ctx, target, source, games, progress)
	}
	lock, err := m.lockGuestForInstall(ctx, target)
	if err != nil {
		return nil, err
	}
	defer lock.Unlock()
	// A stop can interrupt an import. The pinned device session then fails, and
	// a retry compares installed APKs and already published resources.
	_, running, err := m.qemuOf(target)
	if err != nil {
		return nil, err
	}
	if !running {
		return nil, errs.New(errs.NotReady, "请先启动目标 ModAVD 实例")
	}
	dst, err := m.connectImportDevice(ctx, m.Root.Ports().Adb(target))
	dst.storageDir = m.Root.InstanceDir(target)
	if err != nil {
		return nil, err
	}
	id, err := dst.shell(ctx, "getprop ro.boot.qemu.avd_name; getprop sys.boot_completed")
	if err != nil {
		return nil, err
	}
	if !slices.Equal(strings.Fields(id), []string{root.AvdName(target), "1"}) {
		return nil, errs.New(errs.NotReady, "目标实例未就绪或设备编号不符")
	}
	// The instance lock went with the manager that held it; a guest command that manager started can still run.
	if err := checkNoLiveImport(ctx, dst); err != nil {
		return nil, err
	}
	src, err := m.gameSource(ctx, source, noImportTarget)
	if err != nil {
		return nil, err
	}
	// The source emulator stays as it was (its own start is not undone); only our connection to it is dropped.
	defer src.disconnect()
	if source.Kind == "adb" && src.bootID == dst.bootID {
		return nil, errs.New(errs.InvalidArgument, "来源和目标是同一台设备，请更换 ADB 端口")
	}
	pkgs, err := packageList(ctx, src, "-3")
	if err != nil {
		return nil, err
	}
	for _, g := range games {
		if !slices.Contains(pkgs, g.Package) {
			return nil, errs.New(errs.InvalidArgument, "请选择第三方应用")
		}
	}
	if err := checkGamesStopped(ctx, src, dst, games); err != nil {
		return nil, err
	}
	// The time of the whole import (all the games) is told before it starts, so the sizes of all of them are counted
	// first; the games then use these counts instead of counting again. The count is made here, when the import
	// starts — never one the estimate kept, as the source may have written files since. The copy itself, its checks
	// and its clean-up are as they were.
	if progress != nil {
		progress(Progress{Step: "precheck", Message: "正在量要搬的大小…"})
	}
	counted, err := m.measureGames(ctx, src, source, games)
	if err != nil {
		return nil, err
	}
	planned := make([]int64, len(games))
	var total int64
	for k, g := range games {
		planned[k] = counted[g.Package].APKBytes + counted[g.Package].ResourceBytes
		total += planned[k]
	}
	reportImportEstimate(progress, EstimateImportTime(ImportEstimateInput{Bytes: total, Installs: len(games), LastSpeed: m.lastImportSpeed(source.Kind)}))
	job := newImportJob(source.Kind, planned, 0)
	ctx = withImportJob(withImportSizes(ctx, counted), job)
	results, err := m.importEach(ctx, src, dst, games, progress)
	m.recordIfFinished(job, results, err)
	return results, err
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

// reportImportEstimate is the line before the bytes start to move.
func reportImportEstimate(progress func(Progress), est ImportEstimate) {
	if progress != nil {
		progress(Progress{Step: "estimate", Message: ImportEstimateText(float64(est.Seconds)), Estimate: est.Seconds})
	}
}

// importGameFunc is replaced in tests.
var importGameFunc = importGame

// importEach imports the games one after another. checkGamesStopped has already looked at all of them; a batch can
// run for a long time, so each later game is looked at again right before its turn.
func (m *Service) importEach(ctx context.Context, src, dst importDevice, games []ImportGame, progress func(Progress)) ([]GameImportResult, error) {
	results := make([]GameImportResult, 0, len(games))
	for k, g := range games {
		if k > 0 {
			if err := checkGamesStopped(ctx, src, dst, games[k:k+1]); err != nil {
				return results, err
			}
		}
		r, err := importGameFunc(ctx, src, dst, g, progress)
		if err == nil { // also when a cancel came just after it
			m.log().Infof("已导入 %s", g.Package)
			results = append(results, r)
		}
		if e := contract.CtxErr(ctx); e != nil {
			if err != nil && r.Incomplete {
				r.Error = e.Error()
				results = append(results, r)
			}
			return results, m.canceledImport(results, e)
		}
		if err != nil {
			return results, err
		}
	}
	return results, nil
}

// canceledImport is the error of a canceled import: it names the app that was only partly moved, if there is one.
func (m *Service) canceledImport(results []GameImportResult, err error) error {
	for _, r := range results {
		if r.Incomplete {
			m.log().Warnf("导入已取消：%s 没有搬完，目标实例里可能留下了它的一部分", r.Package)
			return errs.Wrap(errs.Canceled, err, fmt.Sprintf("已取消，%s 没有搬完（目标实例里可能留下了它的一部分）", r.Package))
		}
	}
	return err
}

// installRefused says why Android did not install an imported game, from the reason in pm install's output.
func installRefused(pkg, out string) *errs.Error {
	has := func(reasons ...string) bool {
		return slices.ContainsFunc(reasons, func(r string) bool { return strings.Contains(out, "INSTALL_FAILED_"+r) })
	}
	switch {
	case has("INSUFFICIENT_STORAGE"):
		return errs.Newf(errs.Internal, "目标实例的存储容量不足，未能安装游戏 %s", pkg).
			WithAdvice("请在目标实例里删除不用的应用，或调高它的存储容量上限后再导入")
	case has("UPDATE_INCOMPATIBLE", "SHARED_USER_INCOMPATIBLE"):
		return errs.Newf(errs.Internal, "目标实例里已有来源不同的游戏 %s，不能覆盖安装", pkg).
			WithAdvice("请换一个没有安装这个游戏的实例再导入")
	case has("VERSION_DOWNGRADE"):
		return errs.Newf(errs.Internal, "目标实例里的游戏 %s 版本更高，不能换成旧版本", pkg).
			WithAdvice("请先把来源里的游戏更新到最新版本再导入")
	case has("OLDER_SDK", "NEWER_SDK", "DEPRECATED_SDK_VERSION", "NO_MATCHING_ABIS", "CPU_ABI_INCOMPATIBLE"):
		return errs.Newf(errs.Internal, "游戏 %s 不支持目标实例的安卓版本", pkg)
	}
	return errs.Newf(errs.Internal, "目标实例未能安装游戏 %s，没能识别原因", pkg)
}
