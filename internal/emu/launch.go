package emu

import (
	"context"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"modavd/internal/adb"
	"modavd/internal/avd"
	emuboot "modavd/internal/emu/boot"
	"modavd/internal/emu/contract"
	emudisk "modavd/internal/emu/disk"
	"modavd/internal/emu/hostlaunch"
	emuinstallerx "modavd/internal/emu/installerx"
	"modavd/internal/emu/ksu"
	"modavd/internal/emu/precheck"
	"modavd/internal/emu/sharedisk"
	"modavd/internal/engine"
	"modavd/internal/errs"
	"modavd/internal/guestctl"
	"modavd/internal/host"
	"modavd/internal/hostdns"
	"modavd/internal/instsettings"
	"modavd/internal/root"
)

// adbServerStartTimeout is how long a launch waits for the private server (AUTO-MAS ensure_adb_server default).
const adbServerStartTimeout = 20 * time.Second

type translatorPlanKey struct{}
type installerPlanKey struct{}
type stockModulesKey struct{}

func translatorPlanOf(ctx context.Context) *ksu.TranslatorPlan {
	t, _ := ctx.Value(translatorPlanKey{}).(*ksu.TranslatorPlan)
	return t
}

func installerPlanOf(ctx context.Context) *emuinstallerx.NextPlan {
	p, _ := ctx.Value(installerPlanKey{}).(*emuinstallerx.NextPlan)
	return p
}

// launchPlan is what prepareLaunch settled before emulator.exe is started.
type launchPlan struct {
	nextRuntime  *root.Root // one SDK and port selection for the arguments, ADB and slirp
	stock        ksu.StockModules
	engine       engine.Kind
	args         []string
	env          []string // added to emulatorEnv: KeepGuestTimeZoneEnv (regionalLaunch), modavd.toml's (EmulatorEnv), the keymap's
	logPath      string
	dir          string // working folder of the launcher when it is not its own (the control socket's)
	bootReport   *emuboot.PackagedBootReport
	memoryMB     int
	nextServices *nextServiceExpect // snapshot of the rooted Next launch, not its later settings
	presentPipe  *hostlaunch.PresentPipePair
	work         guestctl.WorkPlan // what the guest program does after the boot
}

// prepareLaunch is AUTO-MAS _launch up to the Popen: the root's ports, components, another root's instance on our
// ports, host checks against the memory -memory will get, then launchPlanFor. Errors stop the start.
func (m *Manager) prepareLaunch(ctx context.Context, inst *avd.Instance, settings instsettings.Settings, window bool,
	kernelSURamdisk ...string) (*launchPlan, error) {
	i := inst.Index
	// One strict engine read for the whole boot path: an unknown engine is
	// refused before ports, files, overlays or state are touched, and every
	// step below uses this result instead of judging inst.Engine again.
	spec, err := strictEngine(inst)
	if err != nil {
		return nil, err
	}
	k := spec.Kind
	if spec.Disk.Compact {
		if err := emudisk.CheckCompactRecovery(emudisk.CompactTempPath(inst, spec)); err != nil {
			return nil, err
		}
	}
	if k == engine.Next && filepath.Dir(inst.Dir) == m.Root.AvdHome() {
		if err := sharedisk.Recover(inst.Dir); err != nil {
			return nil, err
		}
	}
	object, err := sharedisk.Current(filepath.Join(inst.Dir, spec.DataDiskOverlay()))
	if err != nil {
		return nil, err
	}
	// Asked while everything below is prepared, so that a server that stays silent costs the start little or nothing.
	dns, stopDNS := m.beginNextDNS(ctx, spec.Process, settings)
	defer stopDNS()
	// mas-avd.json's portBase and adb server ports (root.CheckPorts): nothing is started on ports that are not this
	// root's to use. Every boot comes through here: start, create's setup, the bridge's cold boot.
	if err := m.Root.CheckPorts(); err != nil {
		return nil, err
	}
	if err := m.prepareBridgeBackings(ctx, inst); err != nil {
		if errs.CodeOf(err) == errs.PrecheckFailed && errs.BootResultOf(err) == "" {
			return nil, errs.WithBootResult(err, errs.BootResultPrecheckDiskBacking)
		}
		return nil, err
	}
	if missing := precheck.MissingFor(m.Root, k); len(missing) > 0 {
		return nil, m.Root.MissingErrorFor(string(k), missing)
	}
	ports := m.Root.Ports()
	// The same-numbered instance of another root without a port plan of its own (production D:\ModAVD next to a test
	// root that sets no portBase) runs on exactly our ports. Said before the host checks, which would otherwise fail
	// first with a message that does not name the real cause.
	if p, where, found := m.otherRootInstance(ports, i); found {
		return nil, emuboot.OtherRootBusy(i, p, where)
	}
	nextGrow := object == "" && k == engine.Next && inst.NextPlay() && settings.NextKernelSU != "off" && spec.Disk.Grow
	if err := m.precheckBeforeLaunch(ctx, k, func() CheckItem {
		return m.launchDiskItem(inst, spec)
	}); err != nil {
		return nil, err
	}
	if k == engine.Next {
		if err := m.prepareNextKeyDisk(ctx, inst, spec, false); err != nil {
			return nil, err
		}
	}
	if repaired, err := avd.RepairMovedRegistration(m.Root, i); err != nil {
		return nil, errs.WrapCause(errs.CodeOf(err), err, "无法核对或更新实例 %d 的文件夹位置：%s", i)
	} else if repaired {
		m.Log.Infof("根目录已移动，实例 %d 的登记路径已更新为 %s", i, inst.Dir)
	}
	// Classic grows its own image at launch. Next only reads the size on first creation;
	// an existing disk needs a checked offline rewrite before handing it to the launcher.
	if k == engine.Next {
		if nextGrow {
			m.applyAutoDisk(i)
			if err := m.prepareNextDataDisk(ctx, i, spec); err != nil {
				return nil, errs.WrapCause(errs.CodeOf(err), err, "未能扩大数据盘：%s")
			}
		}
	} else if object == "" {
		m.applyAutoDisk(i)
	}
	// -memory is the instance's own setting, not one guessed per game
	var memoryMB int
	if k == engine.Next {
		meta, err := m.Root.ReadInstanceMeta(i)
		if err != nil {
			return nil, err
		}
		memoryMB = avd.NextMemoryMB(meta)
	} else {
		memoryMB = avd.MemoryFor(m.Root, i)
	}
	if err := ctxErr(ctx); err != nil {
		return nil, err
	}
	plan, err := m.launchPlanFor(ctx, inst, settings, memoryMB, window, kernelSURamdisk...)
	if err != nil {
		return nil, err
	}
	if k == engine.Next {
		images := hostlaunch.SystemImages{Root: m.Root, Log: m.Log}
		plan.args, err = images.ApplyDataEncryptionSystemImage(ctx, inst, plan.args)
		if err != nil {
			return nil, err
		}
		plan.args = hostlaunch.InsertLauncherArgs(plan.args, m.nextDNSArgs(i, settings, dns)...)
	}
	return plan, nil
}

// launchPlanFor is the rest of prepareLaunch, once the checks passed: the instance's ports in the root's plan (free?),
// the private adb server, the selected display preset, old logs, the log file name, the emulator's arguments and the
// variables settings (the instance's modavd.toml) adds to its environment.
func (m *Manager) launchPlanFor(ctx context.Context, inst *avd.Instance, settings instsettings.Settings, memoryMB int, window bool,
	kernelSURamdisk ...string) (*launchPlan, error) {
	i := inst.Index
	// The strict engine read again: callers outside prepareLaunch (tests, the
	// bridge's own plan) must not be able to launch an unknown engine either.
	spec, err := strictEngine(inst)
	if err != nil {
		return nil, err
	}
	k := spec.Kind
	var nextRuntime *root.Root
	if k == engine.Next {
		if err := inst.CheckNextResources(memoryMB); err != nil {
			return nil, err
		}
		// Keep legacy port defaults, but never guess a plan from a read
		// failure. Metadata may change before the launcher process starts.
		nextRuntime, err = m.Root.PreviewLaunchRuntime()
		if err != nil {
			return nil, err
		}
		if err := nextRuntime.CheckPorts(); err != nil {
			return nil, err
		}
		m = m.withRuntime(nextRuntime)
	}
	var ramdisk, serviceID string
	var nextServices *nextServiceExpect
	modules := spec.Setup == engine.SetupModules && inst.NextPlay()
	if modules {
		profile, err := m.readNextServices(i)
		if err != nil {
			return nil, err
		}
		if settings.NextKernelSU == "off" && len(profile.proxy) != 0 {
			return nil, errs.New(errs.NotReady, "按应用代理已开启，请先开启 KernelSU 或关闭按应用代理再启动实例")
		}
		if settings.NextKernelSU != "off" {
			serviceID = profile.id()
			expect := profile.expect()
			nextServices = &expect
		}
	}
	translator := translatorPlanOf(ctx)
	if translator != nil && translator.Err != nil {
		return nil, translator.Err
	}
	var stock ksu.StockModules
	if spec.Process == engine.LinuxNextProcess {
		stock, ramdisk, err = m.ksuService().PlanStockModules(inst, settings)
		if settings.NextLinkerAlias && !stock.Linker && !stock.Withheld {
			m.Log.Warnf("实例 %d 已跳过 linker64 符号别名，需要 API 37 x86_64 Play 镜像并明确设置 next_kernelsu = \"on\"", i)
		}
	} else if modules && settings.NextKernelSU != "off" {
		ramdisk, err = launchRamdisk(m, m.guestADBKey(ctx, i, spec.Process, settings))
	}
	if err != nil {
		return nil, err
	}
	port := m.Root.Ports().Console(i)
	busy, err := host.BusyPorts([]int{port, port + 1, port + 2})
	if err != nil {
		return nil, errs.Wrap(errs.Internal, err, fmt.Sprintf("无法检查实例 %d 的连接端口是否可用", i)).WithOutput(err.Error())
	}
	if len(busy) > 0 {
		return nil, errs.WithDetails(errs.Newf(errs.Busy, "ModAVD 实例 %d 要用的端口 %s 已被占用，请先关闭占用它们的程序",
			i, joinInts(busy, ", ")), map[string]string{errs.Reason: "port_in_use"})
	}

	// The emulator registers with the private server once, at the end of its boot: it has to be up first.
	if ok, err := ensurePrivateAdb(ctx, m); err != nil {
		return nil, err
	} else if !ok {
		m.Log.Warnf("私有 adb server（端口 %d）%.0f 秒内没起来，照常开机", m.Root.AdbServerPort(),
			adbServerStartTimeout.Seconds())
	}
	if err := ctxErr(ctx); err != nil {
		return nil, err
	}

	presentation, err := hostlaunch.ApplyPresentation(m.Root, inst, settings, k, window, m.Log, picturesDir)
	if err != nil {
		return nil, err
	}
	o := presentation.ArgsOptions
	o.NextRamdisk = ramdisk
	o.NextServiceID = serviceID
	if spec.Process == engine.WindowsNextProcess || stock.Profile {
		o.NextDeviceProfile = inst.DeviceProfile()
		o.NextDeviceNames = inst.BootDeviceNames(settings)
		if err := o.NextDeviceNames.Validate(); err != nil {
			return nil, err
		}
	}
	o.NextGraphics = m.launchGraphics(inst, settings, stock)
	o.NextLinkerAlias = stock.Linker
	if stock.Digitalis {
		o.NextDigitalis = stock.DigitalisDigest()
	} else if digest := translator.Digest(); digest != "" {
		o.NextDigitalis = digest
		o.PreviousDigitalis = translator.PreviousDigest()
	}
	o.NextInstaller = installerPlanOf(ctx).IDs()
	o.NextHostComposerOff = m.nextHostComposerOff(i, spec.Process, settings)
	o.NextSystemGPUMemory = settings.NextSystemGPUMemory == "on"
	span := bootTiming(ctx).Begin("balloon-launch-plan")
	o.NextBalloon = m.nextBalloonEnabled(settings, ramdisk)
	if o.NextBalloon {
		span.End("configured")
	} else {
		span.End("omitted")
	}
	o.NextMinitouch = m.nextMinitouchEnabled(modules, settings, ramdisk)
	o.NextWiFi = m.nextWiFiEnabled(modules, settings, ramdisk)
	var dir, socket string
	var work guestctl.WorkPlan
	if modules && ramdisk != "" && spec.Process == engine.WindowsNextProcess && settings.NextControl == "on" {
		o.NextDigitalisTry = m.ksuService().TranslatorTry(inst, translator)
		var err error
		if socket, err = guestctl.Prepare(m.Root.Dir, i); err != nil {
			m.Log.Infof("实例 %d 这次开机没有不经 adb 的关机通道: %v", i, err)
		} else {
			dir, o.NextControl = filepath.Split(socket)
			if GuestPrepares(m.Root, i, spec.Process, settings) {
				work = m.guestWorkPlan(ctx, inst, settings)
				o.NextWork = work.Arg()
			}
		}
	} else {
		guestctl.Clear(m.Root.Dir, i)
	}
	args, err := launchArgsFor(k, inst, port, memoryMB, o, m.qemuPassthroughArgs(k, inst, settings)...)
	if err != nil {
		return nil, err
	}
	// Both engines get regionalLaunch: it writes this boot's language/time-zone
	// receipts, which the after-boot setup consumes (applyRegional, applyZoneOnce),
	// and returns the -timezone argument. Keep launcher options before -qemu.
	regionalArgs, regionalEnv, err := m.regionalLaunch(i)
	if err != nil {
		return nil, err
	}
	args = hostlaunch.InsertLauncherArgs(args, regionalArgs...)
	if k != engine.Next {
		if len(kernelSURamdisk) > 0 && kernelSURamdisk[0] != "" {
			args = hostlaunch.InsertLauncherArgs(args, "-ramdisk", kernelSURamdisk[0])
		} else if ksuArgs := m.kernelSULaunchArgsFor(inst); len(ksuArgs) > 0 {
			args = hostlaunch.InsertLauncherArgs(args, ksuArgs...)
		}
	}
	m.pruneLogs(i)
	logPath, err := hostlaunch.LogPath(m.Root.LogsDir(), inst.Name)
	if err != nil {
		return nil, errs.Wrap(errs.Internal, err, "无法创建模拟器日志").WithOutput(err.Error())
	}

	env := presentation.LogAndEnvironment(inst, k, memoryMB, settings, regionalEnv, args, m.Log)
	env = append(env, m.hostGPULaunchEnv(ctx, settings.HostGPU)...)
	if socket != "" {
		env = append(env, guestctl.EnvSocket+"="+socket)
	}
	return &launchPlan{engine: k, args: args, env: env, logPath: logPath, dir: dir, memoryMB: memoryMB,
		nextRuntime: nextRuntime, nextServices: nextServices, stock: stock, work: work}, nil
}

// guestADBKey is the key Android is to trust from the start (ModAVD/ModAVD#1079), "" to leave that to the engine, which
// only hands over its own key, on the first boot, and to the dialog.
func (m *Manager) guestADBKey(ctx context.Context, i int, process engine.ProcessModel, settings instsettings.Settings) string {
	if !GuestPrepares(m.Root, i, process, settings) {
		return ""
	}
	key := signingKey()
	if key == "" {
		// A new computer, or somebody deleted the key pair: adb makes one when its server first starts, right after the
		// port opens. The launch needs the server anyway, and says there why it does not start.
		if up, err := ensurePrivateAdb(ctx, m); err == nil && up {
			pollUntil(ctx, signingKeyWait, 50*time.Millisecond, func() bool { key = signingKey(); return key != "" })
		}
	}
	return key
}

// GuestPrepares: the guest program does part of the setup of instance i, a Google Play one, by itself: it has Android
// trust this computer's adb and starts the scripts that run after a boot. An encrypted /data stays as it is.
func GuestPrepares(r *root.Root, i int, process engine.ProcessModel, settings instsettings.Settings) bool {
	if process != engine.WindowsNextProcess || settings.NextKernelSU == "off" || settings.NextControl != "on" {
		return false
	}
	mode, err := hostlaunch.DataEncryptionMode(r.InstanceMeta(i))
	return err == nil && mode == avd.DataEncryptionNone
}

// signingKeyWait: making a key pair takes a fraction of a second.
const signingKeyWait = 2 * time.Second

// Replaced in tests.
var (
	signingKey       = adb.SigningKey
	launchRamdisk    = (*Manager).nextRamdisk
	ensurePrivateAdb = func(ctx context.Context, m *Manager) (bool, error) {
		return m.ADB.EnsureServer(ctx, adbServerStartTimeout)
	}
)

// The macOS engine takes only its default devices. The setting may come with a modavd.toml from another computer, and
// must not keep the instance from starting there.
func (m *Manager) nextHostComposerOff(i int, process engine.ProcessModel, settings instsettings.Settings) bool {
	if settings.NextHostComposer != "off" {
		return false
	}
	if process == engine.DarwinNextProcess {
		m.Log.Warnf("实例 %d 的 next_host_composer 在 macOS 上不起作用，本次由宿主拼合画面", i)
		return false
	}
	return true
}

// Only the Play KernelSU module can load the guest driver. Even a
// pinned "on" cannot add a device the packaged QEMU does not support.
func (m *Manager) nextBalloonEnabled(settings instsettings.Settings, ramdisk string) bool {
	return ramdisk != "" && settings.NextBalloon == "on" && m.Root.NextBalloonSupported()
}

// launchGraphics is the chosen graphics backend as this boot gets it. OpenGL is a KernelSU module: without it the boot
// uses Vulkan and says so, unless PlanStockModules left KernelSU out and has said both.
func (m *Manager) launchGraphics(inst *avd.Instance, settings instsettings.Settings, stock ksu.StockModules) string {
	choice := inst.GraphicsChoice(settings)
	if choice != engine.GraphicsOpenGL || stock.OpenGL {
		return choice
	}
	if !stock.Withheld {
		m.Log.Warnf("实例 %d 的 OpenGL 图形后端需要 KernelSU，请检查 modavd.toml 的 next_kernelsu，本次使用 Vulkan", inst.Index)
	}
	return ""
}

// Only the Play KernelSU modavd module loads the scoped touch SELinux policy
// and relabels the primary touchscreen node during post-fs-data.
func (m *Manager) nextMinitouchEnabled(modules bool, settings instsettings.Settings, ramdisk string) bool {
	return modules && ramdisk != "" && settings.NextKernelSU != "off" && settings.NextMinitouch == "on"
}

// Only the Play KernelSU modavd module makes wlan0 from the second NIC.
func (m *Manager) nextWiFiEnabled(modules bool, settings instsettings.Settings, ramdisk string) bool {
	return modules && ramdisk != "" && settings.NextKernelSU != "off" && settings.NextWiFi == "on"
}

// qemuPassthroughArgs keeps the classic engine's synchronous-I/O globals
// and ACPI idle table out of Next's fixed device list. k comes from
// strictEngine, so an unknown engine never reaches the classic branch.
func (m *Manager) qemuPassthroughArgs(k engine.Kind, inst *avd.Instance, settings instsettings.Settings) []string {
	if k == engine.Next {
		return nil
	}
	return hostlaunch.SyncIOArgs(m.Root, m.Log, inst, settings.SyncIO)
}

// launchArgsFor is the per-engine dispatcher: the classic branch calls
// hostlaunch.SDKArgs for SDK runtimes and hostlaunch.NextArgs for bundled Next.
// k comes from strictEngine; opsFor still keeps its nil check for the day a
// known engine has no ops yet.
func launchArgsFor(k engine.Kind, inst *avd.Instance, console, memoryMB int, o hostlaunch.ArgsOptions, qemuExtra ...string) ([]string, error) {
	ops := opsFor(k)
	if ops == nil {
		return nil, errs.Newf(errs.Unsupported, "实例 %d 用的是未知引擎 %q，不能开机", inst.Index, k)
	}
	if k == engine.Next {
		o.NextPlay = inst.NextPlay()
	}
	return ops.LaunchArgs(inst.Name, console, memoryMB, o, qemuExtra...)
}

// startEmulator binds the private ADB environment and existing runner to this launch.
func (m *Manager) startEmulator(ctx context.Context, i int, plan *launchPlan, newStop func() bool,
	spawn func(string, []string, host.StartOptions) (host.Process, error)) (host.Process, error) {
	if plan.nextRuntime != nil && plan.nextRuntime != m.Root {
		m = m.withRuntime(plan.nextRuntime)
	}
	if plan.engine.Runtime().Process == engine.DarwinNextProcess {
		spawn = emuboot.WithNextLease(ctx, m.Root, i, m.admitMacNext, spawn)
	}
	if plan.engine.Runtime().Process == engine.WindowsNextProcess {
		start := spawn
		spawn = func(exe string, args []string, opt host.StartOptions) (host.Process, error) {
			// hostlaunch holds the launch locks and has just checked stop/cancel.
			plan.bootReport = emuboot.NewPackagedBootReport(opt.OutputPath)
			return start(exe, args, opt)
		}
	}
	return hostlaunch.Spawn(ctx, m.Root, i, hostlaunch.SpawnPlan{
		Engine: plan.engine, Args: plan.args, Env: plan.env, LogPath: plan.logPath, Dir: plan.dir, PresentPipe: plan.presentPipe,
	}, hostlaunch.SpawnEffects{
		Executable: launcherExe,
		Environment: func(r *root.Root, selected bool, k engine.Kind, index int, cache string, env ...string) ([]string, error) {
			mm := m
			if selected {
				mm = m.withRuntime(r)
			}
			return mm.emulatorEnv(k, index, cache, env...)
		},
		Stopped: newStop, Start: spawn,
	})
}

func joinInts(v []int, sep string) string {
	s := make([]string, len(v))
	for k, n := range v {
		s[k] = strconv.Itoa(n)
	}
	return strings.Join(s, sep)
}

// outputLines splits like Python's str.splitlines for the separators adb output has (\r\n, \n, \r); no trailing
// empty element.
func outputLines(s string) []string {
	return contract.OutputLines(s)
}

func regularFile(path string) bool { return contract.RegularFile(path) }

// bootSettings binds the settings module to a Manager log and one instance.
func (m *Manager) bootSettings(inst *avd.Instance) instsettings.Settings {
	return instsettings.BootSettings(inst.Index, inst.Dir, inst.Engine, m.Log)
}

// Supply the selected root's existing ownership check and discovery layout.
func (m *Manager) otherRootInstance(plan root.PortPlan, i int) (host.Process, string, bool) {
	return emuboot.OtherRootInstance(plan, i, func(q host.Process) bool { return claimProcess(m.Root, i, q) }, func() string {
		kind, _ := instanceEngine(m.Root, i)
		return discoveryDirFor(m.Root, kind)
	})
}

func (m *Manager) emulatorEnv(k engine.Kind, i int, shaderCache string, extra ...string) ([]string, error) {
	return hostlaunch.Environment(m.Root, m.ADB.Env(), k, i, shaderCache, extra...)
}

// Tests supply a temporary Pictures directory without touching the real one.
var picturesDir = hostlaunch.PicturesDir

// chooseDNS is replaced in tests, which must not ask real servers.
var chooseDNS = hostdns.Choose

type dnsChoice struct {
	plan hostdns.Plan
	err  error
}

// beginNextDNS starts checking the computer's DNS servers for a new-engine start on Windows (ModAVD/ModAVD#1021). The
// channel is nil when next_dns is pinned or off, and on the other platforms.
func (m *Manager) beginNextDNS(ctx context.Context, process engine.ProcessModel, settings instsettings.Settings) (<-chan dnsChoice, context.CancelFunc) {
	if process != engine.WindowsNextProcess || settings.NextDNS != instsettings.AutoValue {
		return nil, func() {}
	}
	ctx, cancel := context.WithCancel(ctx)
	out, choose := make(chan dnsChoice, 1), chooseDNS
	go func() {
		p, err := choose(ctx)
		out <- dnsChoice{p, err}
	}()
	return out, cancel
}

// nextDNSArgs is the engine's -dns-server argument, if this start needs one. No DNS trouble stops a start.
func (m *Manager) nextDNSArgs(i int, settings instsettings.Settings, checked <-chan dnsChoice) []string {
	if checked == nil {
		if settings.NextDNS == "" || settings.NextDNS == instsettings.AutoValue || settings.NextDNS == "off" ||
			engine.Next.Runtime().Process != engine.WindowsNextProcess {
			return nil
		}
		m.Log.Infof("实例 %d 使用 modavd.toml 里固定的 DNS：%s", i, settings.NextDNS)
		return []string{"-dns-server", settings.NextDNS}
	}
	c := <-checked
	if c.err != nil {
		m.Log.Warnf("实例 %d 读不到电脑的 DNS，交给模拟器自己选: %v", i, c.err)
		return nil
	}
	var silent []string
	for _, r := range c.plan.System {
		if !r.OK {
			silent = append(silent, r.Addr.String())
		}
	}
	failed := strings.Join(silent, ", ")
	switch {
	case c.plan.Source == hostdns.System:
		m.Log.Infof("实例 %d 使用电脑自带的 DNS：%s。跳过没有回应或模拟器用不了的：%s", i, c.plan.Arg(), failed)
	case c.plan.Source == hostdns.Public:
		m.Log.Warnf("实例 %d 改用公共 DNS：%s。电脑自带的都没有回应或模拟器用不了：%s", i, c.plan.Arg(), failed)
	case c.plan.Healthy():
		m.Log.Infof("实例 %d 使用电脑自带的 DNS，检查正常", i)
		return nil
	default:
		m.Log.Warnf("实例 %d 开机时，电脑自带的 DNS 和常用的公共 DNS 都没有回应，安卓里可能没有网络。电脑自带的：%s", i, failed)
		return nil
	}
	return []string{"-dns-server", c.plan.Arg()}
}

// Next may replace the key overlay when its recorded backing is missing.
// Check it before clearing boot markers or changing the AVD registration.
func (m *Manager) prepareNextKeyDisk(ctx context.Context, in *avd.Instance, spec engine.Spec, afterCreate bool) error {
	for _, layer := range spec.SharedOverlays {
		if !layer.CheckBacking {
			continue
		}
		name := strings.TrimSuffix(layer.Name, ".qcow2")
		key := emudisk.KeyOverlay{
			Path:   filepath.Join(in.Dir, layer.Name),
			Base:   filepath.Join(m.Root.RuntimeSDK(), in.Config.Value("image.sysdir.1"), name),
			SHA256: root.NextSystemImageComponent().UnpackedHashes[name],
			Run:    m.runQemuImg,
		}
		if err := m.diskService().PrepareKeyOverlay(ctx, in, spec, key, afterCreate); err != nil {
			if ctx.Err() != nil {
				return ctxErr(ctx)
			}
			if afterCreate {
				return err
			}
			return errs.WithBootResult(
				errs.WrapCause(errs.PrecheckFailed, err, "实例 %d 的磁盘检查未通过，已停止开机以保留原文件：%s", in.Index).
					WithAdvice("请确认整个 ModAVD 文件夹和原系统镜像都已移到新位置。不要删除实例磁盘，缺少原盘时请从完整备份恢复"),
				errs.BootResultPrecheckDiskBacking)
		}
	}
	return nil
}
