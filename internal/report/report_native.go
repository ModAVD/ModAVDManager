package report

// The report of the hosts that have no package scripts to follow: macOS and Linux. It has no build tag so that its
// tests run everywhere; report_darwin.go and host_linux.go select it.

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"modavd/internal/adb"
	"modavd/internal/engine"
	"modavd/internal/errs"
	"modavd/internal/instsettings"
	"modavd/internal/jsonord"
	"modavd/internal/root"
)

const (
	nativeTextLimit  = 2 << 20
	nativeTotalLimit = 20 << 20
)

// nativeReport is what one system puts into the shared report.
type nativeReport struct {
	title       string // the first line of summary.txt
	privacyNote string
	progress    string // while the computer's part is read
	identity    nativeIdentity
	// open opens relative below rootDir and follows no link there.
	open         func(rootDir, relative string, directory bool) (*os.File, error)
	system       func(OSInfo) string
	gpu          func(VideoController) string
	noGPU        string
	details      []string                           // lines after the graphics cards
	acceleration func(context.Context, Host) string // fixed words: it is not sanitized
}

// readText has a bounded source and never follows links below the chosen
// root. A growing log cannot expand the planned read or move its tail snapshot.
func (n nativeReport) readText(rootDir, relative string, tail bool) ([]byte, error) {
	f, err := n.open(rootDir, relative, false)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !tail && info.Size() > nativeTextLimit {
		return nil, errors.New("诊断文件超过 2 MiB")
	}
	start := int64(0)
	if tail && info.Size() > nativeTextLimit {
		start = info.Size() - nativeTextLimit
	}
	data, err := io.ReadAll(io.NewSectionReader(f, start, min(info.Size()-start, nativeTextLimit)))
	if err != nil {
		return nil, err
	}
	if bytes.IndexByte(data, 0) >= 0 {
		return nil, errors.New("跳过二进制诊断文件")
	}
	if start > 0 {
		// A tail can begin inside a credential-bearing line. Drop that partial
		// line so its missing field name cannot bypass the line filter.
		boundary := bytes.IndexByte(data, '\n')
		if boundary < 0 {
			return nil, nil
		}
		data = data[boundary+1:]
	}
	return data, nil
}

type nativeSettings struct {
	object  *jsonord.Obj
	runtime *root.Root
	problem string
}

func (n nativeReport) settings(r *root.Root) nativeSettings {
	data, err := n.readText(r.Dir, root.MetadataFile, false)
	if os.IsNotExist(err) {
		data, err = []byte("{}"), nil
	}
	if err != nil {
		return nativeSettings{problem: "实例元数据不可读或存在链接"}
	}
	v, err := jsonord.Parse(bytes.TrimPrefix(data, []byte{0xef, 0xbb, 0xbf}))
	if err != nil || v.Obj() == nil {
		return nativeSettings{problem: "实例元数据格式不支持"}
	}
	cfg := v.Obj()
	plan, problem := root.PortPlanOf(cfg)
	if problem != "" {
		return nativeSettings{object: cfg, problem: "实例端口配置不合规"}
	}
	private, script := root.DefaultAdbServerPort, root.DefaultScriptAdbServerPort
	for _, item := range []struct {
		key   string
		value *int
	}{{"adbServerPort", &private}, {"scriptAdbServerPort", &script}} {
		if cfg.Has(item.key) {
			p, ok := cfg.Get(item.key).Int()
			if !ok || p < 1024 || p > 65535 || p == 5037 || plan.InstancePorts()[int(p)] {
				return nativeSettings{object: cfg, problem: "私有 ADB 端口配置不合规"}
			}
			*item.value = int(p)
		}
	}
	if private == script && !cfg.Has("scriptAdbServerPort") {
		script = root.FallbackScriptAdbServerPort
	}
	sdk := sdkRootOf(cfg)
	if cfg.Has("sdkRoot") && cfg.Get("sdkRoot").Kind() != jsonord.Null {
		if _, ok := cfg.Get("sdkRoot").Str(); !ok {
			return nativeSettings{object: cfg, problem: "运行 SDK 配置不合规"}
		}
	}
	if sdk != "" {
		sdk = absUnder(r.Dir, sdk)
	}
	frozen, err := r.WithRuntime(root.RuntimeConfig{SDKRoot: sdk, PortBase: plan.Base, AdbServerPort: private, ScriptAdbServerPort: script})
	if err != nil {
		return nativeSettings{object: cfg, problem: "无法固定本目录的运行目标"}
	}
	return nativeSettings{object: cfg, runtime: frozen}
}

// Only normalized identities from the report's bounded, no-follow reader reach
// the summary. Do not copy raw metadata, a plist version, or an SDK build as B.
func (n nativeReport) packageVersion(dir, buildID string) string {
	build, ok := root.ParseEmuBuild(buildID)
	if !ok {
		return ""
	}
	data, err := n.readText(dir, root.ManifestFile, false)
	if err != nil {
		return ""
	}
	v, err := jsonord.Parse(bytes.TrimPrefix(data, []byte{0xef, 0xbb, 0xbf}))
	if err != nil {
		return ""
	}
	version, ok := root.MatchingManifestVersion(v.Obj(), build)
	if !ok {
		return ""
	}
	return version.Display()
}

// Probe with the same SDK and private port as the report snapshot. No user
// profile, ADB credentials or runtime directories in the workspace are needed.
func nativeAccel(ctx context.Context, h Host, runtimeRoot *root.Root, core string) (RunResult, error) {
	exe := filepath.Join(core, "emulator-check")
	args := []string{"accel"}
	native, ok := h.(interface {
		RunEnv(ctx context.Context, exe string, args []string, timeout time.Duration, env []string) (RunResult, error)
	})
	if !ok {
		return h.Run(ctx, exe, args, 20*time.Second)
	}
	tmp, err := os.MkdirTemp("", "modavd-accel-")
	if err != nil {
		return RunResult{}, err
	}
	defer os.RemoveAll(tmp)
	sdk := runtimeRoot.RuntimeSDK()
	env := []string{
		"HOME=" + tmp, "CFFIXED_USER_HOME=" + tmp, "TMPDIR=" + tmp + "/",
		"ANDROID_SDK_HOME=" + tmp, "ANDROID_USER_HOME=" + tmp, "ANDROID_EMULATOR_HOME=" + tmp, "ANDROID_AVD_HOME=" + tmp,
		"ANDROID_HOME=" + sdk, "ANDROID_SDK_ROOT=" + sdk, "ANDROID_EMU_ENABLE_CRASH_REPORTING=0",
		"ANDROID_ADB_SERVER_PORT=" + strconv.Itoa(runtimeRoot.AdbServerPort()), "PATH=/usr/bin:/bin:/usr/sbin:/sbin",
	}
	return native.RunEnv(ctx, exe, args, 20*time.Second, env)

}

// probeText is the output of emulator-check. Without access to KVM it goes on with the members of the kvm group and
// with advice.
func probeText(check RunResult) string {
	text, _, _ := strings.Cut(string(check.Stdout)+"\n"+string(check.Stderr), "The KVM line in /etc/group")
	return text
}

func (n nativeReport) config(ctx context.Context, r *root.Root, h Host, instances []int, opt CollectOptions) *ConfigResult {
	sanitize := nativeSanitizer(r.Dir, n.identity)
	res := &ConfigResult{VersionInfo: reportVersions(""), CPUs: []string{}, GPUs: []string{}, Instances: []ConfigInstance{}, EmulatorBuild: "读不到"}
	lines := []string{configTitle}
	if info, err := h.OS(ctx); err == nil {
		res.System = n.system(info)
		res.Memory = fmt.Sprintf("%.0f GiB（可回收及空闲 %.1f GiB）", info.TotalVisibleKB/(1<<20), info.FreePhysicalKB/(1<<20))
	} else {
		res.System, res.Memory = "读不到（"+errText(err)+"）", "读不到"
	}
	lines = append(lines, "系统："+res.System)
	if cpus, err := h.Processors(ctx); err == nil {
		for _, cpu := range cpus {
			res.CPUs = append(res.CPUs, fmt.Sprintf("%s（%s 物理核，%s 逻辑核）", cpu.Name, optInt(cpu.Cores), optInt(cpu.Threads)))
		}
	} else {
		res.CPUs = append(res.CPUs, "读不到（"+errText(err)+"）")
	}
	for _, cpu := range res.CPUs {
		lines = append(lines, "CPU："+cpu)
	}
	lines = append(lines, "内存："+res.Memory)
	if gpus, err := h.VideoControllers(ctx); err == nil {
		for _, gpu := range gpus {
			res.GPUs = append(res.GPUs, n.gpu(gpu))
		}
		if len(gpus) == 0 {
			res.GPUs = append(res.GPUs, n.noGPU)
		}
	} else {
		res.GPUs = append(res.GPUs, "读不到（"+errText(err)+"）")
	}
	for _, gpu := range res.GPUs {
		lines = append(lines, "显卡："+gpu)
	}
	lines = append(lines, n.details...)
	res.Acceleration = n.acceleration(ctx, h)

	settings := n.settings(r)
	if settings.runtime != nil {
		runtimeRoot := settings.runtime
		// Keep the core directory inside the no-follow portion of the read.
		core := runtimeRoot.EngineEmulatorDir()
		container := filepath.Dir(core)
		propsPath := filepath.Join(filepath.Base(container), filepath.Base(core), "source.properties")
		if props, err := n.readText(filepath.Dir(container), propsPath, false); err == nil {
			_, values := root.ReadKeyValues(props, false)
			res.EmulatorBuild = values["Pkg.BuildId"]
			if values["Pkg.Path"] == root.StockPreviewPackage {
				res.EmulatorBuild = strings.TrimPrefix(root.StockPreviewPackage, "emulators;")
			}
			if res.EmulatorBuild == "" {
				res.EmulatorBuild = "读不到"
			}
			res.PackageVersion = n.packageVersion(r.Dir, res.EmulatorBuild)
			res.Emulator = "Pkg.Revision=" + values["Pkg.Revision"] + "，Build=" + res.EmulatorBuild
		} else {
			res.Emulator = "组件版本读不到"
		}
		if check, err := nativeAccel(ctx, h, runtimeRoot, core); err == nil {
			if check.TimedOut {
				res.Acceleration += "；模拟器检查超时"
			} else {
				res.Acceleration += fmt.Sprintf("；模拟器检查退出码 %d：%s", check.ExitCode, strings.TrimSpace(collapseSpace(sanitize(probeText(check)))))
			}
		} else {
			res.Acceleration += "；模拟器检查未完成"
		}
	} else {
		res.Emulator = "读不到（" + settings.problem + "）"
	}
	lines = append(lines, res.VersionInfo.lines()...)
	lines = append(lines, "模拟器："+res.Emulator, "硬件加速："+res.Acceleration)
	acceleration := len(lines) - 1
	for _, index := range instances {
		if !opt.includes(index) {
			continue
		}
		instance := ConfigInstance{Index: index, Games: []string{}}
		if settings.object != nil {
			if value := getCI(getCI(settings.object, "instances").Obj(), strconv.Itoa(index)); value != nil {
				instance.MemoryMB, _ = psDouble(getCI(value.Obj(), "memoryMb"))
			}
		}
		if settings.runtime != nil {
			frozen := settings.runtime
			p, owned := adb.QemuOnAdbPort(frozen, frozen.Ports().Console(index))
			instance.Running = owned
			if owned && adb.ExistingServerOwned(frozen) {
				instance.Games = nativeGames(ctx, frozen, index, p.PID, p.Created)
			}
		}
		state := "未运行或归属未确认"
		if instance.Running {
			state = "运行中"
		}
		if len(instance.Games) > 0 {
			state += "；" + strings.Join(instance.Games, "、")
		}
		lines = append(lines, fmt.Sprintf("实例 %d（%.0f MiB）：%s", index, instance.MemoryMB, state))
		res.Instances = append(res.Instances, instance)
	}
	if len(instances) == 0 {
		lines = append(lines, "实例：没有找到本目录的有效实例配置")
	}
	lines = append(lines, "效果（能跑 / 有问题，问题是…）：")
	for i := range lines {
		if i != acceleration { // its probe output is sanitized already, and must not take the verdict with it
			lines[i] = sanitize(lines[i])
		}
	}
	res.Lines, res.Text = lines, strings.Join(lines, "\n")
	// Structured fields are exposed by --json and must follow the same filtering.
	res.System, res.Memory, res.Emulator, res.EmulatorBuild = sanitize(res.System), sanitize(res.Memory), sanitize(res.Emulator), sanitize(res.EmulatorBuild)
	for i := range res.CPUs {
		res.CPUs[i] = sanitize(res.CPUs[i])
	}
	for i := range res.GPUs {
		res.GPUs[i] = sanitize(res.GPUs[i])
	}
	for i := range res.Instances {
		for g := range res.Instances[i].Games {
			res.Instances[i].Games[g] = sanitize(res.Instances[i].Games[g])
		}
	}
	return res
}

func (n nativeReport) instances(r *root.Root) []int {
	var out []int
	for i := 0; i <= root.MaxIndex; i++ {
		if !root.ValidIndex(i) {
			continue
		}
		data, err := n.readText(r.Dir, filepath.Join("avd", root.AvdName(i)+".avd", "config.ini"), false)
		if err != nil {
			continue
		}
		_, values := root.ReadKeyValues(data, false)
		if values["avd.id"] == root.AvdName(i) {
			out = append(out, i)
		}
	}
	return out
}

var nativePackage = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]*(?:\.[A-Za-z][A-Za-z0-9_]*)+$`)

func nativeGames(ctx context.Context, r *root.Root, index int, pid uint32, created uint64) []string {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	query := func(command string) (string, error) {
		p, owned := adb.QemuOnAdbPort(r, r.Ports().Console(index))
		if !owned || p.PID != pid || p.Created != created || !adb.ExistingServerOwned(r) {
			return "", errors.New("运行归属已变化")
		}
		a, err := dialAdb(ctx, r.AdbServerPort())
		if err != nil {
			return "", err
		}
		defer a.Close()
		if err := a.request("host:transport:" + r.Ports().Serial(index)); err != nil {
			return "", err
		}
		if err := a.request("shell:" + command); err != nil {
			return "", err
		}
		data, err := io.ReadAll(io.LimitReader(a, nativeTextLimit+1))
		if err != nil || len(data) > nativeTextLimit {
			return "", errors.New("安卓状态不可读或超过限制")
		}
		p, owned = adb.QemuOnAdbPort(r, r.Ports().Console(index))
		if !owned || p.PID != pid || p.Created != created || !adb.ExistingServerOwned(r) {
			return "", errors.New("运行归属已变化")
		}
		return strings.TrimSpace(string(data)), nil
	}
	boot, err := query("getprop sys.boot_completed")
	if err != nil || boot != "1" {
		return []string{"游戏列表读不到或尚未开完机"}
	}
	packages, err := query("pm list packages -3")
	if err != nil {
		return []string{"游戏列表读不到"}
	}
	var result []string
	for _, line := range strings.Split(packages, "\n") {
		pkg, ok := strings.CutPrefix(strings.TrimSpace(line), "package:")
		if !ok || len(pkg) > 255 || !nativePackage.MatchString(pkg) || containsFold(notGames, pkg) {
			continue
		}
		if len(result) == 100 {
			result = append(result, "[其余应用已省略]")
			break
		}
		name := pkg
		if label, ok := GameName(pkg); ok {
			name = label
		}
		version, err := query("dumpsys package " + pkg + " 2>/dev/null | grep -m1 versionName=")
		if err != nil {
			return []string{"游戏列表读取期间归属变化或查询失败"}
		}
		if _, value, ok := strings.Cut(version, "versionName="); ok {
			value = strings.TrimSpace(value)
			if len(value) <= 128 {
				name += " " + value
			}
		}
		result = append(result, name)
	}
	if len(result) == 0 {
		result = []string{"没装"}
	}
	sort.Strings(result)
	return result
}

var nativeConfigKeys = map[string]bool{
	"avd.id": true, "abi.type": true, "hw.cpu.arch": true, "tag.id": true, "PlayStore.enabled": true,
	"hw.cpu.ncore": true, "hw.ramSize": true, "hw.lcd.width": true, "hw.lcd.height": true,
	"hw.lcd.density": true, "hw.gpu.enabled": true, "hw.gpu.mode": true, "hw.keyboard": true,
	"hw.mainKeys": true, "hw.initialOrientation": true, "disk.dataPartition.size": true,
	"showDeviceFrame": true, "skin.dynamic": true, "fastboot.forceColdBoot": true, "fastboot.forceFastBoot": true,
	"disk.cachePartition.size": true, "hw.audioInput": true, "hw.audioOutput": true,
}

// nativeConfigValue says whether a config.ini line goes into the report. The graphics backend of 0.61.x still counts
// while modavd.toml says nothing (avd.Instance.GraphicsChoice); anything but the two values stays out.
func nativeConfigValue(key, value string) bool {
	return nativeConfigKeys[key] || key == "modavd.graphicsBackend" && (value == engine.GraphicsVulkan || value == engine.GraphicsOpenGL)
}

func (n nativeReport) collect(ctx context.Context, r *root.Root, h Host, opt CollectOptions) (result *CollectResult, err error) {
	if err := ctx.Err(); err != nil {
		return nil, errs.Wrap(errs.Canceled, err, "已取消")
	}
	stageParent := opt.StageDir
	if stageParent == "" {
		stageParent = os.TempDir()
	}
	if err := os.MkdirAll(stageParent, 0700); err != nil {
		return nil, err
	}
	stage, err := os.MkdirTemp(stageParent, "modavd-collect-")
	if err != nil {
		return nil, err
	}
	keep := opt.KeepStage
	defer func() {
		if err != nil && ctx.Err() != nil {
			e := errs.Wrap(errs.Canceled, ctx.Err(), "已取消")
			if keep {
				e.WithAdvice("收集到的文件留在：" + stage)
			}
			err = e
		}
		if !keep {
			_ = os.RemoveAll(stage)
		}
	}()
	sanitize := nativeSanitizer(r.Dir, n.identity)
	var problems, entries []string
	used := 0
	writeClean := func(name string, clean []byte) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if len(clean) > nativeTextLimit || used+len(clean) > nativeTotalLimit {
			return errors.New("诊断文本预算已用完")
		}
		if err := os.MkdirAll(filepath.Dir(filepath.Join(stage, name)), 0700); err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(stage, name), clean, 0600); err != nil {
			return err
		}
		used += len(clean)
		return nil
	}
	write := func(name, text string) error {
		clean := []byte(sanitize(text))
		if len(clean) > nativeTextLimit {
			clean = bytes.ToValidUTF8(clean[:nativeTextLimit-128], []byte("�"))
			clean = append(clean, []byte("\n[脱敏输出达到 2 MiB，已截断]\n")...)
		}
		return writeClean(name, clean)
	}
	progress := func(message string) {
		if opt.Progress != nil {
			opt.Progress(message)
		}
	}
	progress(n.progress)
	available := n.instances(r)
	config := n.config(ctx, r, h, available, opt)
	lines := opt.selectionSummary(available)
	if drive, err := h.Drive(r.Dir); err == nil {
		lines = append(lines, fmt.Sprintf("实例所在卷：%s，剩余 %s / 共 %s", drive.Format, formatSize(float64(drive.Free)), formatSize(float64(drive.Total))))
	}
	settings := n.settings(r)
	if settings.problem != "" {
		problems = append(problems, settings.problem)
	}
	if settings.runtime != nil {
		progress("正在收集：组件版本")
		for _, component := range root.SDKComponents() {
			name := filepath.Join(component.Target, "source.properties")
			data, err := n.readText(settings.runtime.RuntimeSDK(), name, false)
			if err != nil {
				lines = append(lines, "组件 "+component.ID+"：未安装或元数据不可读")
				continue
			}
			_, props := root.ReadKeyValues(data, false)
			var values []string
			for _, key := range []string{"Pkg.Revision", "Pkg.BuildId", "AndroidVersion.ApiLevel", "SystemImage.Abi", "SystemImage.TagId"} {
				if value := props[key]; value != "" {
					values = append(values, key+"="+value)
				}
			}
			lines = append(lines, "组件 "+component.ID+"："+strings.Join(values, "，"))
		}
	}
	instances := config.Instances
	progress("正在收集：实例配置白名单")
	for _, instance := range instances {
		for _, name := range []string{"config.ini", "hardware-qemu.ini", "emulator-user.ini"} {
			rel := filepath.Join("avd", root.AvdName(instance.Index)+".avd", name)
			data, err := n.readText(r.Dir, rel, false)
			if err != nil {
				continue
			}
			_, props := root.ReadKeyValues(data, false)
			var allowed []string
			for key, value := range props {
				if nativeConfigValue(key, value) {
					allowed = append(allowed, key+"="+value)
				}
			}
			sort.Strings(allowed)
			if err := write(filepath.ToSlash(rel)+".txt", strings.Join(allowed, "\n")); err != nil {
				return nil, err
			}
		}
		// Its switches go before config.ini (the render mode does). A hand-edited file can hold anything, so only the
		// tidied version is taken: known switches, no notes and no CPU or GPU names.
		dir := filepath.Join("avd", root.AvdName(instance.Index)+".avd")
		if _, err := n.readText(r.Dir, filepath.Join(dir, instsettings.FileName), false); err == nil {
			summary := instsettings.Summary(filepath.Join(r.Dir, dir), engine.Next, nil)
			if err := write(filepath.ToSlash(filepath.Join(dir, instsettings.EffectiveFileName)), strings.Join(summary, "\n")); err != nil {
				return nil, err
			}
		}
	}
	progress("正在收集：本目录模拟器日志（脱敏文本）")
	type logCandidate struct {
		index    int
		path     string
		modified time.Time
	}
	var candidates []logCandidate
	var found, packed [root.MaxIndex + 1]int
	addLog := func(index int, relative string) {
		f, err := n.open(r.Dir, relative, false)
		if os.IsNotExist(err) {
			return
		}
		if err != nil {
			problems = append(problems, "一个模拟器日志因类型、链接或权限被跳过")
			return
		}
		info, err := f.Stat()
		f.Close()
		if err == nil {
			found[index]++
			candidates = append(candidates, logCandidate{index, relative, info.ModTime()})
		}
	}
	for _, instance := range instances {
		for _, name := range []string{"emulator.log", "qemu.log", "launch.log"} {
			addLog(instance.Index, filepath.Join("avd", root.AvdName(instance.Index)+".avd", name))
		}
	}
	if dir, err := n.open(r.Dir, "logs", true); err == nil {
		files, readErr := dir.ReadDir(4096)
		dir.Close()
		if readErr != nil && !errors.Is(readErr, io.EOF) {
			problems = append(problems, "日志目录无法完整读取")
		}
		for _, file := range files {
			if file.Type().IsRegular() && strings.HasSuffix(file.Name(), ".log") {
				for _, instance := range instances {
					if strings.HasPrefix(file.Name(), root.AvdName(instance.Index)+"-") {
						addLog(instance.Index, filepath.Join("logs", file.Name()))
						break
					}
				}
			}
		}
	}
	sort.Slice(candidates, func(i, j int) bool {
		if candidates[i].modified.Equal(candidates[j].modified) {
			return candidates[i].path < candidates[j].path
		}
		return candidates[i].modified.After(candidates[j].modified)
	})
	copied := 0
	for i := 0; i < len(candidates) && copied < 8; i++ {
		if err := ctx.Err(); err != nil {
			return nil, errs.Wrap(errs.Canceled, err, "已取消")
		}
		data, err := n.readText(r.Dir, candidates[i].path, true)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			problems = append(problems, "一个模拟器日志因类型、链接或权限被跳过")
			continue
		}
		index := candidates[i].index
		name := fmt.Sprintf("logs/emulator-%02d.txt", copied)
		if opt.Instances != nil {
			name = fmt.Sprintf("logs/%s/emulator-%02d.txt", root.AvdName(index), packed[index])
		}
		if err := write(name, string(data)); err != nil {
			return nil, err
		}
		packed[index]++
		copied++
	}
	lines = append(lines, fmt.Sprintf("已收集本目录模拟器日志：%d 份（每份最多 2 MiB，最多 8 份）", copied))
	if opt.Instances != nil {
		for index := range found {
			if opt.includes(index) {
				lines = append(lines, fmt.Sprintf("%s：找到模拟器日志 %d 份，已打包 %d 份", root.AvdName(index), found[index], packed[index]))
			}
		}
	}
	if len(problems) > 0 {
		lines = append(lines, "未完成项目："+strings.Join(problems, "；"))
	}
	summary := n.title + "\n" + n.privacyNote + "\n" + sanitize(proxyTypeSummary()) + "\n" + config.Text + "\n" + sanitize(strings.Join(lines, "\n")) + "\n"
	if err := writeClean("summary.txt", []byte(summary)); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, errs.Wrap(errs.Canceled, err, "已取消")
	}
	out := opt.OutDir
	if out == "" {
		out, err = desktopDir()
		if err != nil {
			return nil, err
		}
	}
	home, _ := os.UserHomeDir()
	if err := os.MkdirAll(out, 0700); err != nil {
		return nil, err
	}
	reserved, err := os.CreateTemp(out, collectZipStart+time.Now().Format("20060102-150405")+"-*.zip")
	if err != nil {
		return nil, err
	}
	zipPath := reserved.Name()
	reservedInfo, err := reserved.Stat()
	if err != nil {
		reserved.Close()
		os.Remove(zipPath)
		return nil, err
	}
	progress("正在打包：已脱敏的本地问题信息")
	entries, err = zipStageWithFile(ctx, zipPath, stage, reserved)
	if err != nil {
		os.Remove(zipPath)
		return nil, err
	}
	info, err := os.Lstat(zipPath)
	if err != nil || !info.Mode().IsRegular() || !os.SameFile(reservedInfo, info) {
		return nil, errors.New("问题包在生成过程中发生替换")
	}
	res := &CollectResult{ZipPath: zipPath, Folder: otherFolder(opt.OutDir, out, home), ZipBytes: info.Size(), ZipSize: formatSize(float64(info.Size())), Entries: entries,
		Stage: stage, StageKept: keep, Problems: problems, Summary: summary, PrivacyNote: n.privacyNote}
	if !keep {
		if err := os.RemoveAll(stage); err != nil {
			keep, res.StageKept, res.StageError = true, true, err.Error()
		}
	}
	if !opt.NoExplorer {
		_ = openExplorer(zipPath)
	}
	return res, nil
}

// otherFolder is where the zip is when that is not the desktop: the folder that was asked for, or the home folder,
// which linux.DesktopDir gives when there is no desktop folder.
func otherFolder(asked, out, home string) string {
	if asked == "" && filepath.Clean(out) != filepath.Clean(home) {
		return ""
	}
	return out
}
