package report

// collect-info: port of collect-info.ps1, the diagnostics zip. Section by section in the script's order, each one on
// its own: a section that fails is written into summary.txt ("[本节出错] …") and the next one runs.

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"modavd/internal/adb"
	"modavd/internal/appproxy"
	"modavd/internal/avd"
	"modavd/internal/components"
	"modavd/internal/diagnostics"
	"modavd/internal/emu"
	"modavd/internal/engine"
	"modavd/internal/enginetmp"
	"modavd/internal/errs"
	"modavd/internal/hostproxy"
	"modavd/internal/instsettings"
	"modavd/internal/jsonord"
	"modavd/internal/root"
)

// The script's limits. Variables so tests can lower them.
var (
	logCapBytes     int64 = 300 * mb // emulator logs, logcats and bridge logs together
	masLogTailBytes int64 = 30 * mb  // $MasLogTailBytes: only the end of a longer AUTO-MAS log
	dumpMaxBytes    int64 = 100 * mb // $DumpMaxBytes: larger crash dumps are listed, not taken
	// modavd's own: the failed boots' directories (bootDiagDirs); not in the script
	bootDiagCapBytes       int64 = 100 * mb
	diagnosticLogCapBytes  int64 = diagnostics.CollectLogBytes
	diagnosticBootCapBytes int64 = diagnostics.CollectBootBytes
)

const (
	nativeTimeout   = 20 * time.Second // Invoke-Native -TimeoutSec default
	accelTimeout    = 30 * time.Second
	collectZipStart = "ModAVD-问题信息-"
)

// IsReportZip reports whether a file name matches the problem report naming convention.
func IsReportZip(name string) bool {
	return hasPrefixFold(name, collectZipStart) && strings.EqualFold(filepath.Ext(name), ".zip")
}

// CollectOptions for Collect; the first three are the script's -OutDir, -StageDir and -KeepStage.
type CollectOptions struct {
	OutDir     string // where the zip goes; "" = the desktop
	StageDir   string // parent of the stage directory; "" = %TEMP%
	KeepStage  bool   // keep the stage directory
	NoExplorer bool   // do not open Explorer on the zip (tests, automation)
	Instances  []int  // nil collects every instance; an empty list collects only shared information
	// BugReport adds a full report for each selected running instance (Windows only; slow, tens of MB,
	// no root needed). Off by default.
	BugReport bool
	// Progress gets the lines the script prints while it works ("正在收集：…").
	Progress func(msg string)
	Host     Host // nil: this computer

	// tests
	now               func() time.Time
	getenv            func(string) string
	pid               int
	explorer          func(path string) error
	beforeLogCopy     func()
	beforeBoundedOpen func()
	beforeBoundedRead func()
}

// CollectResult describes the zip that was written.
type CollectResult struct {
	ZipPath  string   `json:"zip_path"`
	Folder   string   `json:"folder,omitempty"` // macOS and Linux: its folder, when that is not the desktop
	ZipBytes int64    `json:"zip_bytes"`
	ZipSize  string   `json:"zip_size"` // as printed: 6.8 MB
	Entries  []string `json:"entries"`  // in zip order
	Stage    string   `json:"stage"`
	// StageKept: the stage directory is still there (KeepStage, or it could not be removed: StageError).
	StageKept  bool   `json:"stage_kept"`
	StageError string `json:"stage_error"`
	// Problems are the sections (and instances) that failed, "名称：原因", as in summary.txt.
	Problems    []string `json:"problems"`
	MasFound    bool     `json:"mas_found"` // the AUTO-MAS installation was found (its logs are in mas/)
	Summary     string   `json:"summary"`   // summary.txt (CRLF, without the BOM)
	PrivacyNote string   `json:"privacy_note"`
}

// CheckBugReport is shared by the manager's preflight and Collect. The report of
// macOS and Linux does not run adb bugreport.
func CheckBugReport(p root.Platform) error {
	if !p.Windows() {
		return errs.New(errs.Unsupported, "附带完整系统报告目前只支持 Windows")
	}
	return nil
}

// Collect is collect-info.ps1: collects into a stage directory, writes summary.txt, zips the stage into OutDir and
// opens Explorer on the zip. Read-only apart from the stage directory (its own, removed afterwards) and the zip.
func Collect(ctx context.Context, r *root.Root, opt CollectOptions) (*CollectResult, error) {
	platform := root.CurrentPlatform()
	if !platform.Capabilities().Reports {
		return nil, errs.New(errs.Unsupported, "这台电脑不支持收集问题信息，需要 Windows、Linux x64 或 Apple Silicon macOS")
	}
	if opt.BugReport {
		if err := CheckBugReport(platform); err != nil {
			return nil, err
		}
	}
	for _, i := range opt.Instances {
		if !root.ValidIndex(i) {
			return nil, errs.Newf(errs.InvalidArgument, "无效的实例编号：%d", i)
		}
	}
	h := opt.Host
	if h == nil {
		var err error
		if h, err = newHost(); err != nil {
			return nil, err
		}
	}
	if native, ok := h.(nativeReporter); ok {
		return native.collect(ctx, r, opt)
	}
	return collect(ctx, r.Dir, h, opt)
}

// liveTarget is a running instance to take the live state of.
type liveTarget struct {
	name        string
	pid         uint32
	consolePort int
	inferred    bool // from the adb device list, the qemu command line being unreadable
}

// livePermit is the only source of live collection permission: a qemu process, never an auxiliary one, with the
// device endpoints it serves. It comes from one of two evidences:
//   - A (registration): the runtime registration names this root's instance directory, was written after that
//     process started (PID and creation time match) and gives port.serial / port.adb. The new engine's instances
//     take only this one.
//   - B (classic engine, run lock held): the qemu holds this root's instance run lock (adb.RunLockHeldBy, the
//     check QemuBelongsTo uses), the command line is readable, names this root's instance and gives the console
//     port this root assigns it, and no registration of the process exists. Where its executable is does not
//     decide ownership. The adb port is the console port + 1, as the classic launcher passes -ports
//     <console>,<adb>.
//
// pid and started are the qemu's identity when the permit was issued: live rechecks it before reading anything,
// so a permit does not outlive its process or move to another qemu that took over the endpoint.
type livePermit struct {
	name        string
	pid         uint32
	started     time.Time
	consolePort int  // port.serial (A) or the command line's -ports (B): the console port the emulator-<port> serial uses
	adbPort     int  // port.adb (A), or the classic console+1 (B): the guest adb port
	inferred    bool // the qemu command line was unreadable: the adb device list must confirm the endpoint
	byCommand   bool // evidence B: run lock held and the command line, with no registration
}

// rank orders permits for one instance: evidence A over evidence B over the device-list fallback.
func (p livePermit) rank() int {
	switch {
	case p.inferred:
		return 0
	case p.byCommand:
		return 1
	default:
		return 2
	}
}

type collector struct {
	ctx   context.Context
	root  string
	h     Host
	opt   CollectOptions
	stage string
	start time.Time

	lines          []string
	problems       []string
	problemDetails []string
	timings        []string

	instances         []string            // every <name>.ini in avd\
	engines           map[int]engine.Kind // instances.<i>.engine; a missing index is classic
	nextPlay          map[int]bool        // verified against the instance config
	sdkDir            string              // as mas-avd.json / the root gives it (shown)
	sdkSource         string
	adbPort           int
	plan              root.PortPlan // mas-avd.json's portBase (ModAVD/ModAVD#75); the script's PORT_BASE otherwise
	running           []liveTarget
	liveSerials       []liveSerial // the instances live() reached, for the frame rate sample (extra.go)
	liveMu            sync.Mutex
	liveStopped       map[string]bool // instances whose live reads stopped: the identity recheck failed
	cmdlineUnreadable bool
	owners            map[int]emulatorOwnership // per instance; also processes whose command line is unreadable
	permits           map[int]livePermit        // live collection allowed: verified qemu identity and its endpoints
	masFound          bool
	diagnostics       map[int]diagnostics.State
	diagnosticBytes   map[int]int64
	selectedMetadata  *jsonord.Value // filtered snapshot, used only for scoped reports
	stagedLogcats     []stagedLogcat // the logcats in the package (emulatorLogs' copies and the fresh live snapshots), for arknightsLaunches
	sharedLogBytes    int64          // bytes staged in the ordinary log pool, including live snapshots
	stageError        error          // a partial file could not be removed; do not pack it
}

func (c *collector) L(s string) { c.lines = append(c.lines, s) }

// proxyTypeSummary identifies the selected proxy path without exposing its address, port or credentials.
func proxyTypeSummary() string {
	return fmt.Sprintf("代理类型：%s", hostproxy.CurrentMode().Label())
}

// recordProblem keeps the public warning separate from the troubleshooting section in summary.txt.
func (c *collector) recordProblem(detail, message string) {
	c.problemDetails = append(c.problemDetails, detail)
	c.problems = append(c.problems, message)
}

func (c *collector) section(title string) {
	c.L("")
	c.L("== " + title + " ==")
}

func (c *collector) progress(msg string) {
	if c.opt.Progress != nil {
		c.opt.Progress(msg)
	}
}

// step is Invoke-Step: runs one section, records its failure and how long it took.
func (c *collector) step(name string, fn func() error) {
	if c.ctx.Err() != nil {
		return
	}
	c.progress("正在收集：" + name)
	t0 := c.opt.now()
	err := func() (err error) {
		defer func() {
			if p := recover(); p != nil {
				err = fmt.Errorf("内部错误：%v", p)
			}
		}()
		return fn()
	}()
	if err != nil {
		c.L("[本节出错] " + name + "：" + errText(err))
		c.recordProblem(name+"："+errText(err), name+"：本项信息未能收集，详情见问题包")
	}
	c.timings = append(c.timings, fmt.Sprintf("%s：%s 秒", name, formatN(c.opt.now().Sub(t0).Seconds(), 1)))
}

// errText is the message of an error as summary.txt shows it.
func errText(err error) string {
	var e *errs.Error
	if errors.As(err, &e) {
		return e.Message
	}
	return err.Error()
}

// sdk is the SDK directory for reading files: sdkDir made absolute against the root.
func (c *collector) sdk() string { return absUnder(c.root, c.sdkDir) }

func collect(ctx context.Context, rootDir string, h Host, opt CollectOptions) (result *CollectResult, err error) {
	if opt.now == nil {
		opt.now = time.Now
	}
	if opt.getenv == nil {
		opt.getenv = os.Getenv
	}
	if opt.pid == 0 {
		opt.pid = os.Getpid()
	}
	if opt.explorer == nil {
		opt.explorer = openExplorer
	}
	rootDir = longPath(rootDir)
	start := opt.now()
	stamp := start.Format("20060102-150405")
	outDir := opt.OutDir
	if outDir == "" {
		d, err := desktopDir()
		if err != nil {
			return nil, err
		}
		outDir = d
	}
	stageDir := opt.StageDir
	if stageDir == "" {
		if stageDir = opt.getenv("TEMP"); stageDir == "" {
			stageDir = os.TempDir()
		}
	}
	stageDir, err = filepath.Abs(stageDir)
	if err != nil {
		return nil, errs.Wrap(errs.InvalidArgument, err, "问题信息的临时文件夹路径无效").WithOutput(opt.StageDir + "\n" + err.Error())
	}
	if err := os.MkdirAll(stageDir, 0o755); err != nil {
		return nil, errs.Wrap(errs.Internal, err, "无法创建收集问题信息所需的临时文件夹").WithOutput(err.Error())
	}
	stageDir = longPath(stageDir)
	stage := filepath.Join(stageDir, "modavd-collect-"+stamp+"-"+strconv.Itoa(opt.pid))
	if err := os.Mkdir(stage, 0o755); err != nil {
		return nil, errs.Wrap(errs.Internal, err, "无法创建收集问题信息所需的临时文件夹").WithOutput(err.Error())
	}
	defer func() {
		// Cancellation before the ZIP is complete follows the same cleanup policy in every phase. Once zipStage
		// succeeds, the complete result stands even if Ctrl+C arrives while it is being printed.
		if err == nil || ctx.Err() == nil {
			return
		}
		e := errs.Wrap(errs.Canceled, ctx.Err(), "已取消")
		if opt.KeepStage {
			e.WithAdvice("收集到的文件留在：" + stage)
		} else {
			_ = os.RemoveAll(stage)
		}
		result, err = nil, e
	}()

	c := &collector{ctx: ctx, root: rootDir, h: h, opt: opt, stage: stage, start: start, adbPort: root.DefaultAdbServerPort}
	c.progress("ModAVD 问题信息收集")
	c.progress("ModAVD 目录：" + rootDir)
	c.L("ModAVD 问题信息")
	note := PrivacyNote
	if opt.Instances != nil {
		note = scopedPrivacyNote
	}
	c.L(note)
	c.L("生成时间：" + start.Format("2006-01-02 15:04:05 -07:00"))
	// Keep the runtime and engine details separate from the package and manager identities.
	for _, line := range reportVersions((&root.Root{Dir: c.root}).ReportVersionText()).lines() {
		c.L(line)
	}
	c.L("Go：" + runtime.Version())
	c.L(proxyTypeSummary())

	metadata, diagErr := opt.metadata(&root.Root{Dir: c.root})
	if diagErr == nil {
		c.diagnostics, diagErr = diagnostics.Parse(metadata.Obj())
	}
	if opt.Instances != nil {
		c.selectedMetadata = metadata
	}
	if diagErr != nil {
		msg := "诊断模式状态未知，按普通规则收集：" + errText(diagErr)
		c.L(msg)
		c.recordProblem(msg, "无法读取诊断模式状态，已按普通模式收集")
	}
	c.step("ModAVD 目录与版本", c.rootAndVersions)
	c.step("Windows / CPU / 内存 / 显卡", c.computer)
	if h, ok := c.h.(dnsHost); ok {
		c.step("电脑的 DNS", func() error { return c.dns(h) })
	}
	c.extra(sectionGPUMemory, c.gpuMemory)
	c.extra(sectionCoreClasses, c.coreClasses)
	c.extra(sectionBootOptions, c.bootOptions)
	c.step("虚拟化功能", c.features)
	c.step("加速检查（emulator -accel-check）", c.accelCheck)
	c.step("杀毒软件", c.antivirus)
	c.step("实例列表与实例文件", c.instanceFiles)
	c.step("正在运行的模拟器与 adb", c.runningAndAdb)
	c.extra(sectionAdbProcesses, c.adbProcesses)
	c.extra(sectionPortExcluded, c.portExclusions)
	c.step("模拟器日志", c.emulatorLogs)
	c.extra(sectionArknights, c.arknightsLaunches)
	c.extra(sectionManagerLogs, c.managerLogFiles)
	c.extra(sectionBootMemory, c.bootMemory)
	c.extra(sectionGuestCPU, c.guestCPU)
	c.step("模拟器崩溃转储", c.crashDumps)
	if err := c.diagnosticDumps(); err != nil {
		msg := "诊断崩溃转储：" + errText(err)
		c.L("[本节出错] " + msg)
		c.recordProblem(msg, "未能收集崩溃信息，详情见问题包")
	}
	c.step("AUTO-MAS 日志", c.autoMAS)
	c.step("系统事件日志", c.events)
	c.extra(sectionDiskEvents, c.diskEvents)
	c.step("现场截图与状态", c.live)
	c.extra(sectionFrameRate, c.frameRate)
	c.extra(sectionFrameHistory, c.frameRateHistory)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if c.stageError != nil {
		return nil, packFailed(c.stageError, stage)
	}

	elapsed := opt.now().Sub(start).Seconds()
	c.section("收集过程")
	c.L("收集耗时：" + formatN(elapsed, 1) + " 秒")
	for _, t := range c.timings {
		c.L("  " + t)
	}
	if len(c.problems) > 0 {
		c.L("出错的节：")
		for _, p := range c.problemDetails {
			c.L("  " + p)
		}
	} else {
		c.L("各节都没出错。")
	}
	if !c.masFound {
		c.L("")
		c.L("提示：" + MasMissingNote)
	}

	res := &CollectResult{Stage: stage, Problems: append([]string{}, c.problems...), MasFound: c.masFound,
		PrivacyNote: note, Entries: []string{}}
	res.Summary = strings.Join(c.lines, "\r\n") + "\r\n"
	if err := writeLinesBOM(filepath.Join(stage, "summary.txt"), c.lines); err != nil {
		return nil, packFailed(err, stage)
	}

	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return nil, packFailed(err, stage)
	}
	zipPath := filepath.Join(outDir, collectZipStart+stamp+".zip")
	if exists(zipPath) {
		zipPath = filepath.Join(outDir, collectZipStart+stamp+"-"+strconv.Itoa(opt.pid)+".zip")
	}
	entries, err := zipStage(ctx, zipPath, stage)
	if err != nil {
		return nil, packFailed(err, stage)
	}
	res.ZipPath, res.Entries = zipPath, entries
	if fi, err := os.Stat(zipPath); err == nil {
		res.ZipBytes = fi.Size()
	}
	res.ZipSize = formatSize(float64(res.ZipBytes))

	if opt.KeepStage {
		res.StageKept = true
	} else if err := os.RemoveAll(stage); err != nil {
		res.StageKept, res.StageError = true, err.Error()
	}
	if !opt.NoExplorer {
		_ = opt.explorer(zipPath)
	}
	return res, nil
}

// packFailed: the zip could not be written; the collected files stay in the stage directory.
func packFailed(err error, stage string) error {
	return errs.Wrap(errs.Internal, err, "问题包未能生成，已保留收集到的文件").WithOutput(err.Error() + "\n" + stage).WithAdvice("可在详细信息列出的临时文件夹中查看已收集的文件")
}

// ---- 1. ModAVD 目录与版本 ----------------------------------------------------------------------------------------

func (c *collector) rootAndVersions() error {
	c.section("ModAVD 目录")
	c.L("路径：" + c.root)
	if hasNonASCII(c.root) {
		c.L(`  警告：路径里有中文或其他非 ASCII 字符，模拟器可能起不来，请把 ModAVD 放到纯英文路径下（例如 D:\ModAVD）。`)
	}
	if !exists(c.root) {
		c.L("  警告：这个目录不存在。")
	}
	if d, err := c.h.Drive(pathRoot(c.root)); err == nil {
		c.L(fmt.Sprintf("所在盘：%s 剩余 %s / 共 %s（%s）", d.Name, formatSize(float64(d.Free)), formatSize(float64(d.Total)), d.Format))
	} else {
		c.L("所在盘剩余空间：读不到（" + errText(err) + "）")
	}
	if spec, ok := engine.For(engine.Next); ok && spec.AndroidTmpRel != "" {
		c.rootOwner(filepath.Join(c.root, spec.AndroidTmpRel))
	}

	// as the backend's read_metadata: missing, unreadable or not a JSON object all count as empty
	cfg, msg := readConfig(filepath.Join(c.root, root.MetadataFile))
	if msg != "" {
		c.L(msg)
	}

	// the port plan: modavd's mas-avd.json portBase (the scripts know only PORT_BASE 20000, so nothing is said for it)
	plan, problem := root.PortPlanOf(cfg)
	c.plan = plan
	if problem != "" {
		c.L(fmt.Sprintf("端口段：%d（%s；看状态时按 %d 算，modavd 不让开机）", plan.Base, problem, plan.Base))
	} else if plan.Base != root.DefaultPortBase {
		c.L(fmt.Sprintf("端口段：%d–%d（mas-avd.json 的 portBase；实例 i 的控制台端口是 %d + 10 × i）", plan.Base,
			plan.Last(), plan.Base))
	}

	// the adb server port: the backend's adb_server_port(), back to 20050 when not valid; never 5037
	raw := getCI(cfg, "adbServerPort")
	hasPort := hasCI(cfg, "adbServerPort")
	if port, ok := scriptPort(c.plan, raw); ok {
		c.adbPort = port
		c.L(fmt.Sprintf("adb server 端口：%d（mas-avd.json 的 adbServerPort）", port))
	} else {
		c.adbPort = root.DefaultAdbServerPort
		if hasPort {
			c.L(fmt.Sprintf("adb server 端口：%[1]d（mas-avd.json 的 adbServerPort = %[2]s 不合规：要 1024–65535 的整数、不是 5037、不占实例端口；按后端规则回到 %[1]d）",
				root.DefaultAdbServerPort, psJSON(raw)))
		} else {
			c.L(fmt.Sprintf("adb server 端口：%d（mas-avd.json 没有配置，按默认）", root.DefaultAdbServerPort))
		}
	}

	// the SDK: as the backend's runtime_sdk_dir(), mas-avd.json's sdkRoot (a non-blank string) first, else <root>\sdk
	if s := sdkRootOf(cfg); s != "" {
		c.sdkDir, c.sdkSource = s, "mas-avd.json 的 sdkRoot"
		c.L(fmt.Sprintf("SDK：%s（mas-avd.json 的 sdkRoot；后端优先用它，包内 sdk 不用）", s))
		if !exists(filepath.Join(c.sdk(), "emulator")) {
			c.L("  警告：sdkRoot 指向的目录里没有 emulator，后端照样会用它，模拟器起不来。")
		}
	} else {
		c.sdkDir, c.sdkSource = filepath.Join(c.root, root.SDKDir), "包内 sdk"
		c.L(fmt.Sprintf("SDK：%s（包内 sdk）", c.sdkDir))
		if !exists(filepath.Join(c.sdkDir, "emulator")) {
			c.L(`  警告：找不到 sdk\emulator，模拟器文件不全。`)
		}
	}

	if ksu := components.KernelSUStateForSDK(c.sdk()); ksu.LKMVerification != "" {
		c.L(fmt.Sprintf("KernelSU SDK 模块：source=%s verification=%s sha256=%s", orDash(ksu.Source), ksu.LKMVerification, ksu.LKMSHA256))
	}

	c.section("模拟器版本")
	emulatorDir := filepath.Join(c.sdk(), "emulator")
	nextDir := filepath.Join(emulatorDir, root.NextEngineDir)
	if !nextOnlyReportEngine(emulatorDir) {
		emu, err := readProps(filepath.Join(emulatorDir, "source.properties"))
		if err != nil {
			return err
		}
		c.L(fmt.Sprintf("emulator：Pkg.Revision=%s  Pkg.BuildId=%s", prop(emu, "Pkg.Revision"), prop(emu, "Pkg.BuildId")))
	}
	// The new engine's own version, when it is installed. A classic-only root prints nothing extra.
	if exists(nextDir) {
		if !nextOnlyReportEngine(emulatorDir) {
			np, err := readProps(filepath.Join(nextDir, root.EngineProps))
			if err != nil {
				return err
			}
			c.L(fmt.Sprintf("新引擎 emulator：Pkg.Revision=%s  Pkg.BuildId=%s", prop(np, "Pkg.Revision"), prop(np, "Pkg.BuildId")))
		}
		if mk, state := root.ReadEngineMarker(nextDir); state == root.EngineMarkerOK {
			c.L(fmt.Sprintf("新引擎标记：version=%s base_commit=%s", mk.Version, mk.BaseCommit))
		} else {
			c.L("新引擎标记：" + state.Problem())
		}
		c.digitalisManifest(nextDir)
	}
	pt, err := readProps(filepath.Join(c.sdk(), "platform-tools", "source.properties"))
	if err != nil {
		return err
	}
	c.L("platform-tools：Pkg.Revision=" + prop(pt, "Pkg.Revision"))
	sdk := c.sdk()
	imgs := findFiles(filepath.Join(sdk, "system-images"), func(name string) bool {
		return strings.EqualFold(name, "source.properties")
	})
	if len(imgs) == 0 {
		c.L(`系统镜像：没找到 system-images\…\source.properties`)
	}
	for _, f := range imgs {
		sp, err := readProps(f.path)
		if err != nil {
			return err
		}
		rel := filepath.Dir(f.path)
		if len(rel) >= len(sdk) {
			rel = strings.TrimLeft(rel[len(sdk):], `\`)
		}
		c.L(fmt.Sprintf("系统镜像 %s：Pkg.Revision=%s ApiLevel=%s Abi=%s TagId=%s Desc=%s", rel, prop(sp, "Pkg.Revision"),
			prop(sp, "AndroidVersion.ApiLevel"), prop(sp, "SystemImage.Abi"), prop(sp, "SystemImage.TagId"), prop(sp, "Pkg.Desc")))
	}
	return nil
}

// Only the component version from the package belongs in the report. The translator
// actually used on the last cold boot is recorded separately for each instance.
var digitalisVersion = regexp.MustCompile(`(?m)^modavd-version:[ \t]+([0-9]{1,9}\.[0-9]{1,9}\.[0-9]{1,9})\r?$`)

func (c *collector) digitalisManifest(nextDir string) {
	const limit = 16 << 10
	path := filepath.Join(nextDir, "digitalis", "MANIFEST.txt")
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() > limit {
		return
	}
	f, err := openBoundedSource(path)
	if err != nil {
		return
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil || len(data) > limit {
		return
	}
	if fields := digitalisVersion.FindSubmatch(data); fields != nil {
		c.L(fmt.Sprintf("随包 Digitalis 组件：version=%s", fields[1]))
	}
}

func hasNonASCII(s string) bool {
	for _, r := range s {
		if r > 0x7f {
			return true
		}
	}
	return false
}

// pathRoot is [IO.Path]::GetPathRoot: `E:\` for a drive path, `\\server\share` for a UNC one.
func pathRoot(dir string) string {
	vol := filepath.VolumeName(dir)
	if len(vol) == 2 && vol[1] == ':' {
		return vol + `\`
	}
	return vol
}

// foundFile is one file of a recursive search.
type foundFile struct {
	path string
	info fs.FileInfo
}

// findFiles is Get-ChildItem -LiteralPath dir -Recurse -File -Filter …: in each directory its matching files, then
// its subdirectories one by one; hidden entries skipped; unreadable directories skipped (-ErrorAction
// SilentlyContinue).
func findFiles(dir string, match func(name string) bool) []foundFile {
	ents, err := listDir(dir, false)
	if err != nil {
		return nil
	}
	var out []foundFile
	for _, e := range ents {
		if !e.IsDir() && match(e.Name()) {
			out = append(out, foundFile{filepath.Join(dir, e.Name()), e})
		}
	}
	for _, e := range ents {
		if e.IsDir() {
			out = append(out, findFiles(filepath.Join(dir, e.Name()), match)...)
		}
	}
	return out
}

// ---- 2. 本机 ----------------------------------------------------------------------------------------------------

func (c *collector) computer() error {
	c.section("本机")
	o, err := c.h.OS(c.ctx)
	if err != nil {
		return err
	}
	ubr := ""
	if cv, err := c.h.CurrentVersion(); err == nil {
		ubr = cv.UBR
	}
	c.L(fmt.Sprintf("Windows：%s  Version=%s  BuildNumber=%s  UBR=%s  %s", o.Caption, o.Version, o.BuildNumber, ubr, o.OSArchitecture))
	cpus, err := c.h.Processors(c.ctx)
	if err != nil {
		return err
	}
	for _, p := range cpus {
		c.L(fmt.Sprintf("CPU：%s  物理核 %s  逻辑核 %s  VirtualizationFirmwareEnabled=%s", netTrim(p.Name), optInt(p.Cores),
			optInt(p.Threads), optBool(p.VirtFirmware)))
	}
	if cs, err := c.h.ComputerSystem(c.ctx); err == nil {
		c.L(fmt.Sprintf("HypervisorPresent=%s（为 True 时 VirtualizationFirmwareEnabled 显示 False 是正常的）", optBool(cs.HypervisorPresent)))
	}
	c.L(fmt.Sprintf("内存：共 %s，可用 %s", formatSize(o.TotalVisibleKB*kb), formatSize(o.FreePhysicalKB*kb)))
	gpus, err := c.h.VideoControllers(c.ctx)
	if err != nil {
		return err
	}
	for _, g := range gpus {
		c.L(fmt.Sprintf("显卡：%s  DriverVersion=%s  DriverDate=%s", g.Name, g.DriverVersion, g.DriverDate))
	}
	return nil
}

// virtFeatures are the features collect-info.ps1 lists, in its order.
var virtFeatures = []string{"HypervisorPlatform", "VirtualMachinePlatform", "Microsoft-Hyper-V-All"}

func (c *collector) features() error {
	// with Hyper-V on, HypervisorPlatform shows as off and WHPX works anyway: the accel-check below decides
	c.section("虚拟化相关 Windows 功能（InstallState 1=已开 2=未开 3=缺失；仅供参考，能不能用看下一节 accel-check）")
	feats, err := c.h.OptionalFeatures(c.ctx)
	if err != nil {
		return err
	}
	state := map[string]*int64{}
	for _, f := range feats {
		state[strings.ToLower(f.Name)] = f.InstallState
	}
	for _, n := range virtFeatures {
		st, ok := state[strings.ToLower(n)]
		if !ok {
			c.L(n + "：没查到")
			continue
		}
		txt := "未知"
		if st != nil {
			switch *st {
			case 1:
				txt = "已开"
			case 2:
				txt = "未开"
			case 3:
				txt = "缺失"
			}
		}
		c.L(fmt.Sprintf("%s：InstallState=%s（%s）", n, optInt(st), txt))
	}
	return nil
}

func nextOnlyReportEngine(emulatorDir string) bool {
	return exists(filepath.Join(emulatorDir, root.NextEngineDir)) &&
		!exists(filepath.Join(emulatorDir, "source.properties")) &&
		!exists(filepath.Join(emulatorDir, "emulator.exe")) &&
		!exists(filepath.Join(emulatorDir, "emulator-check.exe"))
}

func nextAccelerationOK(r RunResult, checkCode bool) bool {
	return emu.AccelerationProbeOK(r.ExitCode, decodeText(r.Stdout)+"\n"+decodeText(r.Stderr), checkCode)
}

func (c *collector) accelCheck() error {
	if c.sdkDir != "" && nextOnlyReportEngine(filepath.Join(c.sdk(), "emulator")) {
		return c.nextAccelCheck()
	}
	c.section("emulator -accel-check")
	if c.sdkDir == "" {
		c.L(`跳过：没有 sdk\emulator`)
		return nil
	}
	exe := filepath.Join(c.sdkDir, "emulator", "emulator.exe")
	if !exists(filepath.Join(c.sdk(), "emulator", "emulator.exe")) {
		c.L("跳过：没有 " + exe)
	} else if err := c.accelCheckExe(filepath.Join(c.sdk(), "emulator", "emulator.exe")); err != nil {
		return err
	}
	if exists(filepath.Join(c.sdk(), "emulator", root.NextEngineDir, "emulator.exe")) {
		return c.nextAccelCheck()
	}
	return nil
}

// The next launcher resolves AVD paths before parsing flags and has no -accel-check.
func (c *collector) nextAccelCheck() error {
	c.section("新引擎加速检查（emulator-check.exe accel）")
	spec, _ := engine.For(engine.Next)
	exe := filepath.Join(c.sdk(), "emulator", spec.Dir, spec.AccelCheck.Exe)
	if spec.AccelCheck.Exe == "" || !exists(exe) {
		c.L("跳过：没有新引擎加速检查程序")
		return nil
	}
	r, err := c.h.Run(c.ctx, exe, spec.AccelCheck.Args, accelTimeout)
	if err != nil {
		return err
	}
	if r.TimedOut {
		c.L("超时（30 秒），已放弃")
		return nil
	}
	c.L("退出码：" + strconv.Itoa(r.ExitCode))
	if nextAccelerationOK(r, spec.AccelCheck.Code) {
		c.L("硬件加速可用")
	} else {
		c.L("硬件加速检查未通过")
	}
	c.accelOutput(r)
	return nil
}

// accelCheckExe runs one launcher's -accel-check and writes its exit code and output lines.
func (c *collector) accelCheckExe(exe string) error {
	r, err := c.h.Run(c.ctx, exe, []string{"-accel-check"}, accelTimeout)
	if err != nil {
		return err
	}
	code := ""
	if r.TimedOut {
		c.L("超时（30 秒），已放弃")
	} else {
		code = strconv.Itoa(r.ExitCode)
	}
	c.L("退出码：" + code)
	c.accelOutput(r)
	return nil
}

func (c *collector) accelOutput(r RunResult) {
	for _, line := range splitCRLF(decodeText(r.Stdout) + "\n" + decodeText(r.Stderr)) {
		if netTrim(line) != "" {
			c.L("  " + netTrimEnd(line))
		}
	}
}

func (c *collector) antivirus() error {
	c.section("杀毒软件（SecurityCenter2）")
	av, err := c.h.Antivirus(c.ctx)
	if err != nil {
		return err
	}
	if len(av) == 0 {
		c.L("没查到")
	}
	for _, a := range av {
		c.L(fmt.Sprintf("%s  productState=0x%06X", a.DisplayName, uint32(int32(a.ProductState))))
	}
	return nil
}

// ---- 3. 实例 ----------------------------------------------------------------------------------------------------

// avdFiles are the classic engine's instance files collected; never the disk images, snapshots or data next to them.
// The new engine has its own table (avdFilesFor): its runtime files are not the classic ones.
var avdFiles = []string{"config.ini", "hardware-qemu.ini", "emulator-user.ini"}

// avdFilesFor is the instance files of an engine that decide whether its instance is broken. The new engine's set is
// only what is known now: config.ini. B4/B5 add its runtime files.
func avdFilesFor(k engine.Kind) []string {
	if k == engine.Next {
		return []string{"config.ini"}
	}
	return avdFiles
}

func (c *collector) instanceFiles() error {
	c.section("实例")
	avdDir := filepath.Join(c.root, root.AvdDir)
	var available []int
	var inis []fs.FileInfo
	if exists(avdDir) {
		files, err := listFiles(avdDir)
		if err != nil {
			return err
		}
		for _, f := range files {
			if strings.HasSuffix(strings.ToLower(f.Name()), ".ini") {
				name := strings.TrimSuffix(f.Name(), filepath.Ext(f.Name()))
				if i, ok := diagnosticIndex(name); ok {
					available = append(available, i)
				}
				if c.opt.includesName(name) {
					inis = append(inis, f)
				}
			}
		}
	}
	for _, line := range c.opt.selectionSummary(available) {
		c.L(line)
	}
	if len(inis) == 0 && c.opt.Instances == nil {
		c.L("还没有实例（avd 目录不存在或里面没有 *.ini）。")
	}
	// every instance is registered first (its ini is there), so a broken one does not hide it from the live part
	c.instances = nil
	for _, ini := range inis {
		c.instances = append(c.instances, strings.TrimSuffix(ini.Name(), filepath.Ext(ini.Name())))
	}
	// One metadata snapshot: an unreadable mas-avd.json reads as no metadata (every instance classic), as avd.List
	// does. A missing engine key is classic.
	instancesMeta := (&root.Root{Dir: c.root}).MetadataLoose().Obj().Get("instances").Obj()
	c.engines = map[int]engine.Kind{}
	c.nextPlay = map[int]bool{}
	for k, ini := range inis {
		name := c.instances[k]
		kind := engine.Classic
		if i, ok := instanceIndexOf(name); ok {
			kind = instanceEngineOf(instancesMeta, i)
			c.engines[i] = kind
		}
		if c.diagnostics != nil {
			if i, ok := diagnosticIndex(name); ok {
				state := c.diagnostics[i]
				if state.Enabled {
					since := state.Since
					if since == "" {
						since = "未记录"
					}
					c.L(fmt.Sprintf("%s：诊断模式 开，开启时间：%s", name, since))
				} else {
					c.L(name + "：诊断模式 关")
				}
			}
		}
		// one at a time: a broken instance is written down and the next one collected
		if err := c.instanceFilesOf(avdDir, ini, name, kind); err != nil {
			c.L(fmt.Sprintf("%s：收集这台实例时出错：%s", name, errText(err)))
			c.recordProblem("实例 "+name+"："+errText(err), "未能收集实例 "+name+" 的全部信息，详情见问题包")
		}
	}
	cfgPath := filepath.Join(c.root, root.MetadataFile)
	if exists(cfgPath) {
		var err error
		dst := filepath.Join(c.stage, root.MetadataFile)
		if c.opt.Instances == nil {
			err = copyMetadata(cfgPath, dst)
		} else if c.selectedMetadata != nil && hasProxyPackages(c.selectedMetadata) {
			err = errMetadataWithheld
		} else if c.selectedMetadata != nil {
			err = os.WriteFile(dst, c.selectedMetadata.MarshalPython(), 0600)
		}
		if errors.Is(err, errMetadataWithheld) {
			c.L("未附 mas-avd.json：它解析不了，或者里面的应用清单去不掉")
		} else if err != nil {
			c.L("复制 mas-avd.json 失败：" + errText(err))
		}
	} else {
		c.L("没有 mas-avd.json")
	}
	return nil
}

func (c *collector) instanceFilesOf(avdDir string, ini fs.FileInfo, name string, kind engine.Kind) error {
	if _, err := copyShared(filepath.Join(avdDir, ini.Name()), filepath.Join(c.stage, root.AvdDir, ini.Name()), 0); err != nil {
		return err
	}
	if kind != engine.Classic {
		c.L(fmt.Sprintf("%s：引擎 %s", name, engineLabel(kind)))
	}
	dir := filepath.Join(avdDir, name+".avd")
	if i, ok := diagnosticIndex(name); ok && name == root.AvdName(i) {
		dir = (&root.Root{Dir: c.root}).InstanceDir(i)
	}
	if !exists(dir) {
		c.L(name + "：残缺——有 " + ini.Name() + "，但缺少 " + name + ".avd 目录")
		return nil
	}
	outDir := filepath.Join(c.stage, root.AvdDir, name+".avd")
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return err
	}
	files := avdFilesFor(kind)
	var present []string
	for _, fn := range files {
		if isFile(filepath.Join(dir, fn)) {
			present = append(present, fn)
		}
	}
	if len(present) == 0 {
		c.L(fmt.Sprintf("%[1]s：残缺——%[1]s.avd 里 %[2]s 一个都没有（多半是删实例删到一半）", name, strings.Join(files, "、")))
	} else {
		cfg, err := readProps(filepath.Join(dir, "config.ini"))
		if err != nil {
			return err
		}
		if i, ok := instanceIndexOf(name); ok && kind == engine.Next && c.nextPlay != nil {
			image := avd.NewIni()
			image.Set("image.sysdir.1", prop(cfg, "image.sysdir.1"))
			c.nextPlay[i] = (&avd.Instance{Engine: kind, Config: image}).NextPlay()
			if c.nextPlay[i] && kind.Runtime().Process == engine.WindowsNextProcess {
				c.L(fmt.Sprintf("%s：上次冷启动的 ARM64 转译层：%s", name, emu.LastTranslatorStatus(dir).Text()))
				c.L(fmt.Sprintf("%s：上次冷启动的应用安装器：%s", name, emu.LastInstallerStatus(dir).Text()))
			}
		}
		c.L(fmt.Sprintf("%s：hw.ramSize=%s  hw.cpu.ncore=%s  hw.lcd=%sx%s density=%s  image.sysdir.1=%s", name,
			prop(cfg, "hw.ramSize"), prop(cfg, "hw.cpu.ncore"), prop(cfg, "hw.lcd.width"), prop(cfg, "hw.lcd.height"),
			prop(cfg, "hw.lcd.density"), prop(cfg, "image.sysdir.1")))
		if !containsFold(present, "config.ini") {
			c.L(fmt.Sprintf("  警告：%s.avd 里没有 config.ini", name))
		}
	}
	if isFile(filepath.Join(dir, "modavd-ramdisk.img")) {
		switch {
		case kind == engine.Next:
			c.L("  KernelSU：新引擎不适用")
		case isFile(filepath.Join(dir, "modavd-ramdisk.img.json")):
			c.L("  KernelSU：有实例 ramdisk 和构建记录")
		default:
			c.L("  KernelSU：找到没有构建记录的实例 ramdisk")
		}
	}
	if kind == engine.Next {
		c.L("  只对经典引擎有意义的检查（截图共享内存残留、经典运行时文件）不适用")
		for _, line := range c.adbKeyLines(dir) {
			c.L(line)
		}
	}
	line, kernelLog := clocksourceLine(avdDir, name)
	if line != "" {
		c.L("  " + line)
	}
	if detail := clocksourceDetail(c.root, kernelLog); detail != "" {
		c.L("    " + detail)
	}
	// the instance's settings file (ModAVD/ModAVD#491) is hand-edited and may hold anything, so it is not copied: the
	// report gets the tidied version (each known switch's value and where it came from, plus the warnings). Not in
	// avdFiles, which also decide whether the instance is broken
	if isFile(filepath.Join(dir, instsettings.FileName)) {
		if err := writeLinesBOM(filepath.Join(outDir, instsettings.EffectiveFileName), instsettings.Summary(dir, kind, os.Getenv)); err != nil {
			c.L("  写 " + instsettings.EffectiveFileName + " 失败：" + errText(err))
		}
	}
	for _, fn := range present {
		if _, err := copyShared(filepath.Join(dir, fn), filepath.Join(outDir, fn), 0); err != nil {
			c.L("  复制 " + fn + " 失败：" + errText(err))
		}
	}
	// the file list: names and sizes only, never the contents
	items, err := listDir(dir, true)
	if err != nil {
		return err
	}
	var lst []string
	for _, it := range items {
		if it.IsDir() {
			lst = append(lst, padRight(it.Name(), 40)+" <DIR>")
		} else {
			lst = append(lst, padRight(it.Name(), 40)+" "+padLeft(formatN(float64(it.Size()), 0), 16)+"  "+
				it.ModTime().Local().Format("2006-01-02 15:04:05"))
		}
	}
	if len(lst) == 0 {
		lst = append(lst, "（空目录）")
	}
	return writeLinesBOM(filepath.Join(outDir, "_files.txt"), lst)
}

// clocksourceLine is the summary line of the instance's latest boot's clock source, from avd\.<name>.clocksource.json
// (written by modavd at the end of each start, see emu/clocksource.go; ModAVD/ModAVD#110). "" when there is no
// readable record (instances not started since, older modavd): no line then. kernelLog is the name of the kernel log
// saved in logs\ when the guest is not on tsc.
func clocksourceLine(avdDir, name string) (line, kernelLog string) {
	b, err := root.ReadFileShared(filepath.Join(avdDir, "."+name+".clocksource.json"))
	if err != nil {
		return "", ""
	}
	var rec struct {
		At          string `json:"at"`
		Clocksource string `json:"clocksource"`
		Available   string `json:"available"`
		Arch        string `json:"arch"`
		X86         bool   `json:"x86"`
		KernelLog   string `json:"kernel_log"`
		Error       string `json:"error"`
		Console     bool   `json:"console"`
	}
	if json.Unmarshal(b, &rec) != nil || rec.At == "" {
		return "", ""
	}
	at := rec.At
	if t, err := time.Parse(time.RFC3339, rec.At); err == nil {
		at = t.Local().Format("2006-01-02 15:04:05")
	}
	line = fmt.Sprintf("时钟源（最近一次开机，%s 读）：", at)
	if rec.Console { // a new-engine guest that did not tell (no root): see emu/diag/clocksource.go
		line = fmt.Sprintf("时钟源（最近一次开机，%s 取自模拟器日志里的内核输出）：", at)
	}
	switch {
	case rec.Clocksource == "":
		return line + "读不到", ""
	case !rec.X86 || rec.Clocksource == "tsc":
		return line + rec.Clocksource, ""
	}
	line += rec.Clocksource + "，不是 tsc（可选 " + orDash(rec.Available) + "）"
	if rec.KernelLog != "" {
		return line + `，内核日志 logs\` + rec.KernelLog, rec.KernelLog
	}
	return line + "，内核日志没存下", ""
}

func orDash(s string) string {
	if s == "" {
		return "?"
	}
	return s
}

var (
	avdArg          = regexp.MustCompile(`(?i)(?:^|\s)-avd\s+"?([^\s"]+)`)
	portsArg        = regexp.MustCompile(`(?i)(?:^|\s)-ports?\s+"?([0-9]+)`)
	avdAtArg        = regexp.MustCompile(`(?i)(?:^|\s)@([^\s"]+)`)
	fishtankPortArg = regexp.MustCompile(`(?i)(?:^|\s)-fishtank\s+"?([0-9]+)`)
)

// emulatorProcessName: a process of either engine's emulator: qemu, the launcher or the window program.
func emulatorProcessName(name string) bool {
	return hasPrefixFold(name, "qemu-system") || strings.EqualFold(name, "emulator.exe") ||
		strings.EqualFold(name, "fishtank.exe")
}

// emulatorTarget is the instance and console port a process command line names: -avd/-ports for qemu and the
// launcher, @<avd>/-fishtank for the window program. 0 when it names none.
func emulatorTarget(cmd string) (avd string, port int) {
	if m := avdArg.FindStringSubmatch(cmd); m != nil {
		avd = m[1]
	} else if m := avdAtArg.FindStringSubmatch(cmd); m != nil {
		avd = m[1]
	}
	if m := portsArg.FindStringSubmatch(cmd); m != nil {
		port, _ = strconv.Atoi(m[1])
	} else if m := fishtankPortArg.FindStringSubmatch(cmd); m != nil {
		port, _ = strconv.Atoi(m[1])
	}
	return avd, port
}

// otherRootsInstance excludes a same-named qemu on another root's console port, including from the default plan.
// A missing -port/-ports is not evidence either way: the registration (A) or the port check of evidence B decides.
func otherRootsInstance(plan root.PortPlan, avd string, port int) bool {
	if port == 0 {
		return false
	}
	i, err := strconv.Atoi(strings.TrimPrefix(strings.ToLower(avd), root.AvdNamePrefix))
	return err == nil && port != plan.Console(i)
}

// emulatorOwnership is what the evidence says about an emulator process and this root.
type emulatorOwnership int

const (
	// ownershipUnknown: no evidence specific to this root. The -avd name, the shared SDK directory and a console
	// port that matches the plan are all shared or copied between roots, so at most the name and PID may be written.
	ownershipUnknown emulatorOwnership = iota
	// ownershipExcluded: the runtime registration names another instance directory.
	ownershipExcluded
	// ownershipConfirmed: the runtime registration names this root's instance directory.
	ownershipConfirmed
)

// ownsEmulator decides what the runtime registration reg says about this root: it names this root's instance
// directory or another one. The -avd name, the shared SDK path and a matching port prove nothing on their own:
// only the registration binds a process to an instance directory. The executable inside this root is the other
// evidence (B), and it is judged in runningAndAdb together with the command line, never here.
func (c *collector) ownsEmulator(reg runtimeRegistration) emulatorOwnership {
	idx, ok := avdDirIndex(reg.avdDir)
	if !ok || !root.ValidIndex(idx) {
		return ownershipExcluded
	}
	want := (&root.Root{Dir: c.root}).InstanceDir(idx)
	if strings.EqualFold(filepath.Clean(reg.avdDir), filepath.Clean(want)) {
		return ownershipConfirmed
	}
	return ownershipExcluded
}

// runtimeRegistration is the part of pid_<pid>.ini that decides ownership and live collection.
type runtimeRegistration struct {
	avdDir  string
	console int // port.serial
	adb     int // port.adb
}

// runtimeFileRegistration: the registration pid_<pid>.ini in dir for p. ok=false when the file is missing,
// unreadable, not p's own (older than p: an earlier process's leftover), or names no instance directory.
func (c *collector) runtimeFileRegistration(dir string, p Process) (runtimeRegistration, bool) {
	if dir == "" || p.PID == 0 || p.Started.IsZero() {
		return runtimeRegistration{}, false
	}
	path := filepath.Join(dir, fmt.Sprintf("pid_%d.ini", p.PID))
	st, err := os.Stat(path)
	if err != nil || !st.Mode().IsRegular() || st.ModTime().Before(p.Started) {
		return runtimeRegistration{}, false
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return runtimeRegistration{}, false
	}
	var reg runtimeRegistration
	for _, line := range strings.Split(string(b), "\n") {
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		v = strings.TrimSpace(v)
		switch strings.ToLower(strings.TrimSpace(k)) {
		case "avd.dir":
			if reg.avdDir != "" && !strings.EqualFold(reg.avdDir, v) {
				return runtimeRegistration{}, false // two values in one file: no ownership evidence
			}
			reg.avdDir = v
		case "port.serial":
			reg.console, _ = strconv.Atoi(v)
		case "port.adb":
			reg.adb, _ = strconv.Atoi(v)
		}
	}
	if reg.avdDir == "" {
		return runtimeRegistration{}, false
	}
	return reg, true
}

// registrationDirs are the running directories of both engines' registrations: the classic engine's shared
// discovery directory and the new engine's own LOCALAPPDATA under this root.
func (c *collector) registrationDirs() []string {
	var dirs []string
	if la := c.getenv("LOCALAPPDATA"); la != "" {
		dirs = append(dirs, filepath.Join(la, "Temp", "avd", "running"))
	}
	if spec, ok := engine.For(engine.Next); ok {
		dirs = append(dirs, filepath.Join(c.root, spec.LocalAppDataRel, "Temp", "avd", "running"))
	}
	return dirs
}

// registrations: every registration of p in both engines' running directories. The engine is unknown when the
// command line is unreadable, so both are always looked at. A file older than the process is a leftover of an
// earlier process with the same PID and is not p's (runtimeFileRegistration drops it).
func (c *collector) registrations(p Process) []runtimeRegistration {
	var regs []runtimeRegistration
	for _, dir := range c.registrationDirs() {
		if reg, ok := c.runtimeFileRegistration(dir, p); ok {
			regs = append(regs, reg)
		}
	}
	return regs
}

// registered: the first runtime registration of p, if any.
func (c *collector) registered(p Process) (runtimeRegistration, bool) {
	regs := c.registrations(p)
	if len(regs) == 0 {
		return runtimeRegistration{}, false
	}
	return regs[0], true
}

// avdDirIndex: the instance index an AVD directory path stands for (mas_3.avd → 3).
func avdDirIndex(dir string) (int, bool) {
	base := filepath.Base(filepath.Clean(dir))
	if !strings.EqualFold(filepath.Ext(base), ".avd") {
		return 0, false
	}
	return instanceIndexOf(strings.TrimSuffix(base, filepath.Ext(base)))
}

// registrationInstance is the instance index a qemu's runtime registrations name: ok=false when there is none, one
// names no instance directory, or they name different instances. It is how the new engine's qemu is found at all:
// its command line carries no -avd, only its runtime file says which instance it runs (ENGINE-DESIGN §7.5).
func registrationInstance(regs []runtimeRegistration) (int, bool) {
	idx := -1
	for _, reg := range regs {
		i, ok := avdDirIndex(reg.avdDir)
		if !ok || !root.ValidIndex(i) || (idx >= 0 && i != idx) {
			return 0, false
		}
		idx = i
	}
	return idx, idx >= 0
}

// noteRegistered records what p's runtime registration says about its instance's ownership and returns it.
func (c *collector) noteRegistered(p Process) (runtimeRegistration, int, bool) {
	reg, ok := c.registered(p)
	if !ok {
		return runtimeRegistration{}, 0, false
	}
	idx, ok := avdDirIndex(reg.avdDir)
	if !ok || !root.ValidIndex(idx) || !containsFold(c.instances, root.AvdName(idx)) {
		return runtimeRegistration{}, 0, false
	}
	c.noteOwnership(idx, c.ownsEmulator(reg))
	return reg, idx, true
}

// notePermit records a verified qemu's endpoints. The strongest evidence wins: the registration (A) over the
// executable and command line (B) over the device-list fallback.
func (c *collector) notePermit(idx int, p livePermit) {
	if c.permits == nil {
		c.permits = map[int]livePermit{}
	}
	if have, ok := c.permits[idx]; ok && have.rank() >= p.rank() {
		return
	}
	c.permits[idx] = p
}

// noteOwnership keeps the strongest evidence for instance idx. An exclusion is never dropped, a confirmation
// only fills an unknown one: a fallback must not turn an excluded instance back into a collected one.
func (c *collector) noteOwnership(idx int, own emulatorOwnership) {
	if c.owners == nil {
		c.owners = map[int]emulatorOwnership{}
	}
	have, ok := c.owners[idx]
	switch {
	case !ok, own == ownershipExcluded:
		c.owners[idx] = own
	case own == ownershipConfirmed && have == ownershipUnknown:
		c.owners[idx] = own
	}
}

// pathInside: path is dir or below it. Both are cleaned first (separators, ".", ".." and repeated separators), and
// on Windows filepath.Rel compares each element without regard to case, so E:\Root\..\ROOT\sdk counts as inside
// E:\root. A relative path is not evidence.
func pathInside(path, dir string) bool {
	if path == "" || dir == "" || !filepath.IsAbs(path) || !filepath.IsAbs(dir) {
		return false
	}
	rel, err := filepath.Rel(filepath.Clean(dir), filepath.Clean(path))
	if err != nil {
		return false
	}
	rel = filepath.Clean(rel)
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel)
}

// getenv is the collector's environment, os.Getenv outside the tests.
func (c *collector) getenv(key string) string {
	if c.opt.getenv != nil {
		return c.opt.getenv(key)
	}
	return os.Getenv(key)
}

// topMemoryCount: how many programs topMemory lists.
const topMemoryCount = 10

// topMemory lists the programs that hold the most memory, processes of one name added up, by commit: when the
// computer is short of memory the list says whether it is the emulator or something else. No section when no
// process's memory could be read.
func (c *collector) topMemory(procs []Process) {
	type sum struct {
		name               string
		n                  int
		commit, workingSet uint64
	}
	byName := map[string]*sum{}
	var total uint64
	for _, p := range procs {
		if p.CommitBytes == 0 {
			continue
		}
		key := strings.ToLower(p.Name)
		s := byName[key]
		if s == nil {
			s = &sum{name: p.Name}
			byName[key] = s
		}
		s.n++
		s.commit += p.CommitBytes
		s.workingSet += p.WorkingSetBytes
		total += p.CommitBytes
	}
	if len(byName) == 0 {
		return
	}
	sums := make([]*sum, 0, len(byName))
	for _, s := range byName {
		sums = append(sums, s)
	}
	sort.Slice(sums, func(a, b int) bool {
		if sums[a].commit != sums[b].commit {
			return sums[a].commit > sums[b].commit
		}
		return sums[a].name < sums[b].name
	})
	c.section(fmt.Sprintf("占内存最多的程序（按提交排，前 %d 个；同名进程合在一起）", topMemoryCount))
	for k, s := range sums {
		if k == topMemoryCount {
			break
		}
		count := ""
		if s.n > 1 {
			count = fmt.Sprintf("（%d 个进程）", s.n)
		}
		c.L(fmt.Sprintf("%s%s：提交 %s，工作集 %s", s.name, count, formatSize(float64(s.commit)), formatSize(float64(s.workingSet))))
	}
	c.L(fmt.Sprintf("读得到的 %d 个程序合计提交 %s", len(sums), formatSize(float64(total))))
}

// shmReporter is the Windows host's view of an emulator's screenshot region (SHM_videmulator<console port>): whether
// it exists and which other processes hold it. Hosts without it (macOS, the tests' fakes) print nothing.
type shmReporter interface {
	ScreenshotShm(name string) (exists bool, holders []Process, err error)
}

// staleScreenshotShm lists the screenshot regions of instances that are not running. Such a region outlives its
// emulator only while some program holds it, and the next boot on that port then cannot share frames at a new size
// (ModAVD/ModAVD#210). Printed only when there is one.
func (c *collector) staleScreenshotShm() {
	s, ok := c.h.(shmReporter)
	if !ok {
		return
	}
	var lines []string
	for _, name := range c.instances {
		rest, ok := strings.CutPrefix(name, "mas_")
		idx, err := strconv.Atoi(rest)
		if !ok || err != nil || idx < 0 || slices.ContainsFunc(c.running, func(t liveTarget) bool { return strings.EqualFold(t.name, name) }) {
			continue
		}
		// Only the classic engine's screenshot region: the new engine's checks are its own (B8: not applicable).
		if k, known := c.engines[idx]; known && k != engine.Classic {
			continue
		}
		shm := fmt.Sprintf("SHM_videmulator%d", c.plan.Console(idx))
		exists, holders, err := s.ScreenshotShm(shm)
		if !exists {
			continue
		}
		who := "没认出是哪个程序"
		if err != nil {
			who = "查不出是哪个程序：" + errText(err)
		} else if len(holders) > 0 {
			names := make([]string, 0, len(holders))
			for _, p := range holders {
				names = append(names, fmt.Sprintf("%s（pid %d）", p.Name, p.PID))
			}
			who = "拿着它的程序：" + strings.Join(names, "、")
		}
		lines = append(lines, fmt.Sprintf("%s：%s 还在（%s）", name, shm, who))
	}
	if len(lines) == 0 {
		return
	}
	c.section("没在运行的实例留下的截图共享内存（有程序还拿着它，下次开机截图共享可能开不起来）")
	for _, l := range lines {
		c.L(l)
	}
}

func (c *collector) runningAndAdb() error {
	c.section("正在运行的 qemu-system 进程")
	// The emulator's processes: qemu (both engines), the launcher (both engines, emulator.exe) and the new
	// engine's window program (fishtank.exe, ENGINE-DESIGN §7.7).
	qs, err := c.h.Processes(emulatorProcessName)
	if err != nil {
		return err
	}
	if len(qs) == 0 {
		c.L("没有")
	}
	var running []liveTarget
	// One instance is collected once: a launcher, qemu and the window program of mas_3 all name the same
	// instance (and often the same console port), and two samples of one serial clear each other's frame rate
	// counters. Only qemu reaches this, and one target per instance or console port is kept.
	addRunning := func(t liveTarget) {
		for i := range running {
			samePort := t.consolePort != 0 && running[i].consolePort == t.consolePort
			if strings.EqualFold(running[i].name, t.name) || samePort {
				return
			}
		}
		running = append(running, t)
	}
	for _, q := range qs {
		cmd := q.CommandLine
		avd, port := emulatorTarget(cmd)
		namedByCommand := avd != ""
		qemu := hasPrefixFold(q.Name, "qemu-system")
		var regs []runtimeRegistration
		if qemu {
			regs = c.registrations(q)
			if avd == "" {
				// The new engine's qemu names no instance on its command line (unlike the classic one it
				// takes no -avd): its runtime file is the only evidence there is (ENGINE-DESIGN §7.5), so
				// the instance is read from that. Classic instances keep the command-line-first reading.
				if idx, ok := registrationInstance(regs); ok && c.instanceEngine(idx) != engine.Classic {
					avd = root.AvdName(idx)
				}
			}
		}
		if c.opt.Instances != nil && !c.opt.includesName(avd) {
			if cmd == "" {
				if qemu && len(c.instances) > 0 {
					c.cmdlineUnreadable = true
				}
				if qemu {
					c.noteRegistered(q)
				}
			}
			continue
		}
		ct := ""
		if !q.Started.IsZero() {
			ct = q.Started.Local().Format("2006-01-02 15:04:05")
		}
		c.L(fmt.Sprintf("pid %d  启动于 %s", q.PID, ct))
		if q.CommitBytes != 0 {
			c.L(fmt.Sprintf("  内存：提交 %s，工作集 %s（每分钟采样，开机后头 30 分钟每分钟都记，之后变化超过 256 MiB 或满 10 分钟时记录，退出汇总见 modavd-bootwatch.log）",
				formatSize(float64(q.CommitBytes)), formatSize(float64(q.WorkingSetBytes))))
		}
		if cmd == "" {
			if qemu {
				// Only a verified registration makes a permit. The new engine has nothing else to
				// confirm its endpoint with, so its registration is enough; a classic qemu's endpoint
				// still has to be confirmed by the device list.
				reg, idx, ok := c.noteRegistered(q)
				nextClaim := ok && c.instanceEngine(idx) == engine.Next &&
					c.owners[idx] == ownershipConfirmed && reg.console > 0
				if nextClaim {
					c.L("  qemu 命令行读不到（多半是模拟器以管理员身份运行），归属按运行登记")
				} else {
					c.L("  qemu 命令行读不到（多半是模拟器以管理员身份运行），现场按 adb 设备列表推算")
					c.cmdlineUnreadable = true
				}
				if ok && c.owners[idx] == ownershipConfirmed && reg.console > 0 {
					c.notePermit(idx, livePermit{name: root.AvdName(idx), pid: q.PID, started: q.Started,
						consolePort: reg.console, adbPort: reg.adb, inferred: !nextClaim})
				}
			} else {
				c.L(fmt.Sprintf("  %s（pid %d）：命令行读不到，跳过", q.Name, q.PID))
			}
			continue
		}
		// Root membership before the command line: another root's or an unrelated Android emulator may carry
		// proxy credentials in its arguments, and the package is shared. Name and pid at most, never the
		// arguments.
		if avd == "" || !containsFold(c.instances, avd) {
			c.L(fmt.Sprintf("  %s：不是本目录的实例，跳过", q.Name))
			continue
		}
		if namedByCommand && otherRootsInstance(c.plan, avd, port) {
			c.L(fmt.Sprintf("  端口 %d 不是本目录 %s 的（端口段 %d），是别的根目录的同名实例，跳过", port, avd, c.plan.Base))
			continue
		}
		if !qemu {
			// A launcher or window program is auxiliary: its name and PID go into the summary, but wherever its
			// executable is, it never makes a live permit.
			c.L(fmt.Sprintf("  %s（pid %d）：辅助进程，只记名字和 PID，不采集", q.Name, q.PID))
			continue
		}
		idx, _ := instanceIndexOf(avd)
		if len(regs) > 0 {
			// Evidence A: a registration of this process decides. One naming another instance directory excludes
			// the process (a registration that points here is A; one that points elsewhere wins over B).
			want := (&root.Root{Dir: c.root}).InstanceDir(idx)
			var own *runtimeRegistration
			other := false
			for i := range regs {
				reg := regs[i]
				regIdx, ok := avdDirIndex(reg.avdDir)
				if !ok || !root.ValidIndex(regIdx) {
					other = true
					continue
				}
				c.noteOwnership(regIdx, c.ownsEmulator(reg))
				if regIdx != idx || !strings.EqualFold(filepath.Clean(reg.avdDir), filepath.Clean(want)) {
					other = true
					continue
				}
				if own == nil || (own.console <= 0 && reg.console > 0) {
					own = &regs[i]
				}
			}
			if other || own == nil {
				c.L(fmt.Sprintf("  %s（pid %d）：登记指向别的实例目录，跳过", q.Name, q.PID))
				continue
			}
			if own.console <= 0 {
				c.L(fmt.Sprintf("  %s（pid %d）：登记里没有控制台端口，端点不明，不采", q.Name, q.PID))
				continue
			}
			c.L("  " + maskCommandLine(cmd))
			c.notePermit(idx, livePermit{name: avd, pid: q.PID, started: q.Started, consolePort: own.console, adbPort: own.adb})
			continue
		}
		// Evidence B: classic engine, the qemu holds this root's instance run lock (the same check the manager's
		// QemuBelongsTo uses: <instance dir>\hardware-qemu.ini.lock naming this PID, written after it started),
		// readable command line naming this instance, no registration, and the command line's console port is the
		// one this root assigns the instance. Where the executable is does not decide ownership: a shared SDK
		// installation that holds the lock is collected too.
		kind := engine.Classic
		if k, known := c.engines[idx]; known {
			kind = k
		}
		if kind != engine.Classic {
			c.L(fmt.Sprintf("  %s（pid %d）：非经典引擎只认运行登记，没有登记不采", q.Name, q.PID))
			continue
		}
		if port == 0 {
			c.L(fmt.Sprintf("  %s（pid %d）：命令行里没有 -port / -ports，端点不明，不采", q.Name, q.PID))
			continue
		}
		if port != c.plan.Console(idx) {
			c.L(fmt.Sprintf("  %s（pid %d）：命令行端口 %d 不是本目录 %s 的 %d，不采", q.Name, q.PID, port, avd, c.plan.Console(idx)))
			continue
		}
		instanceDir := (&root.Root{Dir: c.root}).InstanceDir(idx)
		if !adb.RunLockHeldBy(instanceDir, q.PID, q.Started) {
			c.L(fmt.Sprintf("  %s（pid %d）：没拿着本实例的运行锁（或锁确认不了），归属没确认，只列名字和 PID，不列命令行", q.Name, q.PID))
			continue
		}
		c.L("  " + maskCommandLine(cmd))
		c.L("    按实例运行锁和命令行确认，没有运行登记")
		if q.ExePath != "" && pathInside(longPath(q.ExePath), c.root) {
			c.L("    可执行文件也在本目录里（辅助信息，不决定归属）")
		}
		c.notePermit(idx, livePermit{name: avd, pid: q.PID, started: q.Started, consolePort: port, adbPort: port + 1, byCommand: true})
	}
	// Exclusions apply to every queue, the direct one included: a permit survives only while no registration
	// excludes the instance. Evidence B has no registration, so its permit is expected to stay unconfirmed.
	for idx := range c.permits {
		if c.owners[idx] == ownershipExcluded {
			delete(c.permits, idx)
		}
	}
	idxs := make([]int, 0, len(c.permits))
	for idx := range c.permits {
		idxs = append(idxs, idx)
	}
	sort.Ints(idxs)
	for _, idx := range idxs {
		p := c.permits[idx]
		if p.inferred || !c.opt.includesName(p.name) {
			// The device-list fallback adds an unreadable qemu's target once it confirms the endpoint.
			continue
		}
		addRunning(liveTarget{name: p.name, pid: p.pid, consolePort: p.consolePort})
	}
	c.running = running
	c.staleScreenshotShm()
	if all, err := c.h.Processes(func(string) bool { return true }); err == nil {
		c.topMemory(all)
	}

	c.section("正在监听的 adb server")
	ls, err := c.adbListeners()
	if err != nil {
		return err
	}
	if len(ls) == 0 {
		c.L("没有")
	}
	if len(ls) > 0 {
		if self := c.ownerSelfLine(uint32(os.Getpid())); self != "" {
			c.L(self)
		}
	}
	for _, a := range ls {
		p := a.path
		if p == "" {
			p = "（路径读不到）"
		}
		c.L(fmt.Sprintf("端口 %d（%s）  pid %d  %s", a.port, a.addr, a.pid, p))
		if who, ok := c.ownerText(a.pid); ok {
			c.L("  " + who)
		}
	}
	return nil
}

// adbListener is one listening adb server.
type adbListener struct {
	port int
	pid  uint32
	addr string
	path string
}

// adbListeners is collect-info.ps1's Get-AdbListeners: the listening sockets owned by an adb.exe, once per
// port / pid, by port.
func (c *collector) adbListeners() ([]adbListener, error) {
	procs, err := c.h.Processes(func(name string) bool { return strings.EqualFold(name, "adb.exe") })
	if err != nil {
		return nil, err
	}
	byPID := map[uint32]Process{}
	for _, p := range procs {
		byPID[p.PID] = p
	}
	pairs, err := c.h.Listeners()
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	var list []adbListener
	for _, l := range pairs {
		p, ok := byPID[l.PID]
		if !ok {
			continue
		}
		key := fmt.Sprintf("%d/%d", l.Port, l.PID)
		if seen[key] {
			continue
		}
		seen[key] = true
		list = append(list, adbListener{port: l.Port, pid: l.PID, addr: l.Addr, path: p.ExePath})
	}
	sort.SliceStable(list, func(i, j int) bool { return list[i].port < list[j].port })
	return list, nil
}

func hasPrefixFold(s, prefix string) bool {
	return len(s) >= len(prefix) && strings.EqualFold(s[:len(prefix)], prefix)
}

// ---- 4. 日志 ----------------------------------------------------------------------------------------------------

var (
	logName       = regexp.MustCompile(`(?i)^(?:logcat-)?(.+)-[0-9]{8}-[0-9]{6}\.(?:log|txt)$`)
	bridgeLogName = regexp.MustCompile(`(?i)^modavd-bridge-([0-9]+)-[0-9]{8}-[0-9]{6}\.log$`)
	logStamp      = regexp.MustCompile(`^.*-([0-9]{8}-[0-9]{6})\..*$`)
	hangName      = regexp.MustCompile(`(?i)^startup-.*-hang-threads\.txt$`)
	hangTime      = regexp.MustCompile(`-([0-9]{8}-[0-9]{6})-`)
)

// logCandidate is one emulator log or logcat that may be copied.
type logCandidate struct {
	file     fs.FileInfo
	path     string
	kind     string // emu / logcat / bridge
	name     string // the instance of an emu log or logcat
	stamp    string
	len      int64
	instance int // -1 means the ordinary shared pool
}

func (c *collector) emulatorLogs() error {
	c.section(`模拟器日志（logs\）`)
	logDir := filepath.Join(c.root, root.LogsDir)
	if !exists(logDir) {
		c.L("没有 logs 目录")
		return nil
	}
	all, err := listFiles(logDir)
	if err != nil {
		return err
	}
	var names []string
	addName := func(n string) {
		if c.opt.includesName(n) && !containsFold(names, n) {
			names = append(names, n)
		}
	}
	for _, n := range c.instances {
		addName(n)
	}
	for _, f := range all {
		if bridgeLogName.MatchString(f.Name()) {
			continue
		}
		if m := logName.FindStringSubmatch(f.Name()); m != nil {
			addName(m[1])
		}
	}
	sortCulture(names)
	var cand []logCandidate
	for _, n := range names {
		esc := regexp.QuoteMeta(n)
		emuRe := regexp.MustCompile(`(?i)^` + esc + `-[0-9]{8}-[0-9]{6}\.log$`)
		catRe := regexp.MustCompile(`(?i)^logcat-` + esc + `-[0-9]{8}-[0-9]{6}\.txt$`)
		// the time stamp in the name is the boot time: by name, descending, is newest first
		keep, instance := 8, -1
		if i, ok := diagnosticIndex(n); ok && c.diagnostics[i].Enabled {
			keep, instance = diagnostics.CollectKeep, i
		}
		emuLogs := newestByName(all, emuRe, keep)
		catLogs := newestByName(all, catRe, keep)
		for _, group := range []struct {
			kind  string
			files []fs.FileInfo
		}{{"emu", emuLogs}, {"logcat", catLogs}} {
			for _, f := range group.files {
				p := filepath.Join(logDir, f.Name())
				size, err := trueLength(p)
				if err != nil {
					return err
				}
				cand = append(cand, logCandidate{file: f, path: p, kind: group.kind, name: n, stamp: logStamp.ReplaceAllString(f.Name(), "$1"), len: size, instance: instance})
			}
		}
		c.L(fmt.Sprintf("%s：模拟器日志 %d 份，logcat %d 份（各取最新 %d 份）", n, len(emuLogs), len(catLogs), keep))
	}
	// Bridge logs belong to the numbered instance, not an invented instance named modavd-bridge-<i>.
	// Keep their original filenames in the archive and count them toward the same log budget.
	var bridges []string
	for _, f := range all {
		if m := bridgeLogName.FindStringSubmatch(f.Name()); m != nil && c.opt.includesName(root.AvdNamePrefix+m[1]) && !containsFold(bridges, m[1]) {
			bridges = append(bridges, m[1])
		}
	}
	sortCulture(bridges)
	for _, index := range bridges {
		re := regexp.MustCompile(`(?i)^modavd-bridge-` + regexp.QuoteMeta(index) + `-[0-9]{8}-[0-9]{6}\.log$`)
		logs := newestByName(all, re, 10)
		instance := -1
		if i, err := strconv.Atoi(index); err == nil && strconv.Itoa(i) == index && root.ValidIndex(i) && c.diagnostics[i].Enabled {
			instance = i
		}
		for _, f := range logs {
			p := filepath.Join(logDir, f.Name())
			n, err := trueLength(p)
			if err != nil {
				return err
			}
			cand = append(cand, logCandidate{file: f, path: p, kind: "bridge", stamp: logStamp.ReplaceAllString(f.Name(), "$1"), len: n, instance: instance})
		}
		c.L(fmt.Sprintf("mas_%s：执行桥日志 %d 份（取最新 10 份）", index, len(logs)))
	}
	pools := map[int][]logCandidate{}
	for _, k := range cand {
		pools[k.instance] = append(pools[k.instance], k)
	}
	c.diagnosticBytes = map[int]int64{}
	var copied int64
	count := 0
	var denied, vulkan []string
	if c.opt.beforeLogCopy != nil {
		c.opt.beforeLogCopy()
	}
	ids := make([]int, 0, len(pools))
	for id := range pools {
		ids = append(ids, id)
	}
	sort.Ints(ids)
	for _, id := range ids {
		candidates := pools[id]
		capBytes := logCapBytes
		if id >= 0 {
			capBytes = diagnosticLogCapBytes
		}
		var total int64
		for _, k := range candidates {
			total += k.len
		}
		if total > capBytes {
			order := append([]logCandidate(nil), candidates...)
			sort.SliceStable(order, func(i, j int) bool {
				ki, kj := order[i].kind != "logcat", order[j].kind != "logcat"
				if ki != kj {
					return !ki
				}
				return cultureCompare(order[i].stamp, order[j].stamp) < 0
			})
			drop := map[string]bool{}
			for _, k := range order {
				if total <= capBytes {
					break
				}
				drop[strings.ToLower(k.path)] = true
				total -= k.len
			}
			kept := candidates[:0]
			for _, k := range candidates {
				if !drop[strings.ToLower(k.path)] {
					kept = append(kept, k)
				}
			}
			if id == -1 {
				c.L(fmt.Sprintf("原始总量超过 %s，丢掉了最旧的 %d 份", formatSize(float64(capBytes)), len(candidates)-len(kept)))
			} else {
				c.L(fmt.Sprintf("%s：诊断日志超过 %s，丢掉了最旧的 %d 份", root.AvdName(id), formatSize(float64(capBytes)), len(candidates)-len(kept)))
			}
			candidates = kept
		}
		var used int64
		for _, k := range candidates {
			limit := min(k.len, capBytes-used)
			staged := filepath.Join(c.stage, root.LogsDir, k.file.Name())
			got, end, err := c.copyBounded(k.path, staged, limit)
			if err != nil {
				c.L("  复制 " + k.file.Name() + " 失败：" + errText(err))
				continue
			}
			used += got
			copied += got
			count++
			if k.kind == "logcat" {
				// a running instance's logcat grows while it is copied: the copy ends where the file went on
				c.stagedLogcats = append(c.stagedLogcats, stagedLogcat{instance: k.name, stamp: k.stamp, path: staged, truncated: end.Size() > got})
			}
			if k.kind == "emu" {
				refused, codes := emulatorLogErrors(staged, end.Size() > got)
				if refused {
					denied = append(denied, k.file.Name())
				}
				if _, ok := diagnosticIndex(k.name); ok && codes != "" {
					vulkan = append(vulkan, "  "+k.file.Name()+"  "+codes)
				}
			}
		}
		if id >= 0 {
			c.diagnosticBytes[id] = used
		} else {
			c.sharedLogBytes = used
		}
	}
	c.L(fmt.Sprintf("共复制 %d 份，%s", count, formatSize(float64(copied))))
	if len(denied) > 0 {
		sortCulture(denied)
		c.L("Windows 拒绝了创建虚拟机（WHPX hr=80070005，多半是开着带内核级反作弊的游戏或安全软件在阻止）的开机：" + strings.Join(denied, "、"))
	}
	if len(vulkan) > 0 {
		sortCulture(vulkan)
		c.L("Vulkan 错误（只列已收集的模拟器日志，每个文件每类只列一次，不能据此判断退出原因）")
		for _, line := range vulkan {
			c.L(line)
		}
	}

	// thread dumps of a start-up that hung, a dozen KB each: the newest 3 by the time in the name, outside the cap
	var hang []fs.FileInfo
	for _, f := range all {
		owner, _, _ := strings.Cut(strings.TrimPrefix(strings.ToLower(f.Name()), "startup-"), "-")
		if hangName.MatchString(f.Name()) && c.opt.includesName(owner) {
			hang = append(hang, f)
		}
	}
	hangKey := func(f fs.FileInfo) string {
		if m := hangTime.FindStringSubmatch(f.Name()); m != nil {
			return m[1]
		}
		return f.ModTime().Local().Format("20060102-150405")
	}
	sort.SliceStable(hang, func(i, j int) bool {
		if d := cultureCompare(hangKey(hang[i]), hangKey(hang[j])); d != 0 {
			return d > 0
		}
		return cultureCompare(hang[i].Name(), hang[j].Name()) > 0
	})
	if len(hang) > 3 {
		hang = hang[:3]
	}
	if len(hang) == 0 {
		c.L("启动卡死线程转储（startup-*-hang-threads.txt）：没有")
	} else {
		hn := 0
		var hangNames []string
		for _, f := range hang {
			hangNames = append(hangNames, f.Name())
			if _, err := copyShared(filepath.Join(logDir, f.Name()), filepath.Join(c.stage, root.LogsDir, f.Name()), 0); err != nil {
				c.L("  复制 " + f.Name() + " 失败：" + errText(err))
				continue
			}
			hn++
		}
		c.L(fmt.Sprintf("启动卡死线程转储（startup-*-hang-threads.txt）：取了最新 %d 份：%s", hn, strings.Join(hangNames, "、")))
	}

	c.hostSamples(logDir, all)
	c.shutdownTimingLogs(logDir, all)
	c.bootTimingLogs(logDir, all)
	c.frameRateLogs(logDir, all)
	c.clocksourceLogs(logDir, all)
	c.kernelLogs(logDir, all, names)

	// the component fetch log: which mirror, which step failed
	fc := filepath.Join(logDir, "fetch-components.log")
	if exists(fc) {
		if _, err := copyShared(fc, filepath.Join(c.stage, root.LogsDir, "fetch-components.log"), 0); err != nil {
			c.L("补全组件日志（fetch-components.log）：复制失败：" + errText(err))
		} else {
			c.L("补全组件日志（fetch-components.log）：已收")
		}
	} else {
		c.L("补全组件日志（fetch-components.log）：没有")
	}
	c.bootDiagDirs(logDir)
	return nil
}

// whpxAccessDenied is emu's pattern of the same name: the emulator's line when Windows refused to create the virtual
// machine with access denied (WHPX hr=80070005, ModAVD/ModAVD#301), seen while a game with kernel anti-cheat ran.
var whpxAccessDenied = regexp.MustCompile(`(?i)WHPX: Failed to (?:create|setup) partition, hr=(?:0x)?80070005\b`)

var clocksourceLogName = regexp.MustCompile(`(?i)^(.+)-[0-9]{8}-[0-9]{6}-clocksource\.txt$`)

// clocksourceLogsKeep: saved guest kernel logs of a clock source fallback taken per instance.
const clocksourceLogsKeep = 3

// clocksourceLogs copies the guest kernel logs modavd saved when an x86_64 guest booted without tsc
// (logs\<instance>-<time>-clocksource.txt, at most 4 MB each, see emu/clocksource.go): the newest clocksourceLogsKeep
// per instance by the time in the name, outside the cap like the thread dumps. Nothing is said when there are none.
func (c *collector) clocksourceLogs(logDir string, all []fs.FileInfo) {
	byInstance := map[string][]fs.FileInfo{}
	var names []string
	for _, f := range all {
		m := clocksourceLogName.FindStringSubmatch(f.Name())
		if m == nil || !c.opt.includesName(m[1]) || !f.Mode().IsRegular() {
			continue
		}
		key := strings.ToLower(m[1])
		if _, ok := byInstance[key]; !ok {
			names = append(names, key)
		}
		byInstance[key] = append(byInstance[key], f)
	}
	if len(names) == 0 {
		return
	}
	sortCulture(names)
	var taken []string
	var total int64
	for _, n := range names {
		files := byInstance[n]
		sort.SliceStable(files, func(i, j int) bool { return cultureCompare(files[i].Name(), files[j].Name()) > 0 })
		for k, f := range files {
			if k == clocksourceLogsKeep {
				break
			}
			got, _, err := c.copyBounded(filepath.Join(logDir, f.Name()), filepath.Join(c.stage, root.LogsDir, f.Name()), f.Size())
			if err != nil {
				c.L("  复制 " + f.Name() + " 失败：" + errText(err))
				continue
			}
			total += got
			taken = append(taken, f.Name())
		}
	}
	c.L(fmt.Sprintf("时钟源不是 tsc 时存的客体内核日志（*-clocksource.txt）：取了 %d 份，%s：%s", len(taken),
		formatSize(float64(total)), strings.Join(taken, "、")))
}

var bootDiagName = regexp.MustCompile(`(?i)^(.+)-([0-9]{8}-[0-9]{6})-bootfail$`)

// bootDiagDirs copies the guest state of failed boots (modavd start / create, logs\<instance>-<time>-bootfail\): the
// newest 3 by the time in the name, outside the cap like the thread dumps, but no more once they reach
// bootDiagCapBytes (the newest is always taken). collect-info.ps1 does not know them, so nothing is said when there
// are none.
func (c *collector) bootDiagDirs(logDir string) {
	entries, err := os.ReadDir(logDir)
	if err != nil {
		return
	}
	var dirs []string
	for _, e := range entries {
		if m := bootDiagName.FindStringSubmatch(e.Name()); e.IsDir() && m != nil && c.opt.includesName(m[1]) {
			dirs = append(dirs, e.Name())
		}
	}
	if len(dirs) == 0 {
		return
	}
	stamp := func(n string) string { return bootDiagName.FindStringSubmatch(n)[2] }
	sort.SliceStable(dirs, func(i, j int) bool {
		if d := cultureCompare(stamp(dirs[i]), stamp(dirs[j])); d != 0 {
			return d > 0
		}
		return cultureCompare(dirs[i], dirs[j]) > 0
	})
	var ordinary []string
	diagTaken := map[int][]string{}
	diagBytes := map[int]int64{}
	for _, d := range dirs {
		m := bootDiagName.FindStringSubmatch(d)
		name := m[1]
		i, ok := diagnosticIndex(name)
		if !ok || !c.diagnostics[i].Enabled {
			ordinary = append(ordinary, d)
			continue
		}
		files, err := listFiles(filepath.Join(logDir, d))
		if err != nil {
			c.L("  读不了 " + d + "：" + errText(err))
			continue
		}
		var copiedDir bool
		for _, f := range files {
			if !f.Mode().IsRegular() {
				continue
			}
			if diagBytes[i] >= diagnosticBootCapBytes {
				c.L("  " + d + `\` + f.Name() + "：诊断开机现场预算不足，跳过")
				continue
			}
			if f.Size() > diagnosticBootCapBytes-diagBytes[i] {
				c.L("  " + d + `\` + f.Name() + "：诊断开机现场预算不足，截断")
			}
			got, _, err := c.copyBounded(filepath.Join(logDir, d, f.Name()), filepath.Join(c.stage, root.LogsDir, d, f.Name()), min(f.Size(), diagnosticBootCapBytes-diagBytes[i]))
			if err != nil {
				c.L("  复制 " + d + `\` + f.Name() + " 失败：" + errText(err))
				continue
			}
			diagBytes[i] += got
			copiedDir = true
		}
		if copiedDir {
			diagTaken[i] = append(diagTaken[i], d)
		}
	}
	ids := make([]int, 0, len(diagTaken))
	for i := range diagTaken {
		ids = append(ids, i)
	}
	sort.Ints(ids)
	for _, i := range ids {
		c.L(fmt.Sprintf("%s：诊断开机失败现场 %d 个，%s", root.AvdName(i), len(diagTaken[i]), formatSize(float64(diagBytes[i]))))
	}
	if len(ordinary) == 0 {
		return
	}
	var taken []string
	var total int64
	for _, d := range ordinary {
		if len(taken) == 3 || (len(taken) > 0 && total >= bootDiagCapBytes) {
			break
		}
		files, err := listFiles(filepath.Join(logDir, d))
		if err != nil {
			c.L("  读不了 " + d + "：" + errText(err))
			continue
		}
		for _, f := range files {
			got, _, err := c.copyBounded(filepath.Join(logDir, d, f.Name()), filepath.Join(c.stage, root.LogsDir, d, f.Name()), f.Size())
			if err != nil {
				c.L("  复制 " + d + `\` + f.Name() + " 失败：" + errText(err))
				continue
			}
			total += got
		}
		taken = append(taken, d)
	}
	c.L(fmt.Sprintf("开机失败时的客体现场（*-bootfail）：共 %d 个，取了最新 %d 个，%s：%s", len(ordinary), len(taken),
		formatSize(float64(total)), strings.Join(taken, "、")))
}

// newestByName: the files whose name matches re, by name descending (Sort-Object Name -Descending), at most n.
func newestByName(all []fs.FileInfo, re *regexp.Regexp, n int) []fs.FileInfo {
	var out []fs.FileInfo
	for _, f := range all {
		if re.MatchString(f.Name()) {
			out = append(out, f)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return cultureCompare(out[i].Name(), out[j].Name()) > 0 })
	if len(out) > n {
		out = out[:n]
	}
	return out
}

// Only match the developer database under this installation's ANDROID_TMP.
var nextCrashDB = regexp.MustCompile(`(?i)^emu-dev-crash-[0-9]+\.[0-9]+\.[0-9]+\.db$`)
var crashDB = regexp.MustCompile(`(?i)^emu-crash-[0-9]+\.[0-9]+\.[0-9]+-mas\.db$`)

// A junction to the shared Android temp folder must not widen the collection scope.
func nextCrashDir(dir string) string {
	spec, ok := engine.For(engine.Next)
	if !ok || spec.AndroidTmpRel == "" || dir == "" {
		return ""
	}
	for _, part := range strings.Split(spec.AndroidTmpRel, string(filepath.Separator)) {
		dir = filepath.Join(dir, part)
		info, err := os.Lstat(dir)
		if err != nil || !info.IsDir() {
			return ""
		}
	}
	return dir
}

func (c *collector) crashDumps() error {
	c.section("模拟器崩溃转储")
	// a dump does not say which instance crashed, so it is a host source like the Windows events: collected the same
	// with or without a selection of instances (the scoped privacy note says it may be about other instances)
	nextTmp := nextCrashDir(c.root)
	if nextTmp != "" {
		c.L("收集范围：仅 ModAVD 经典引擎和本安装目录下的新引擎；合计取近 7 天内最新 3 份")
	} else {
		c.L("收集范围：仅 ModAVD 的 emu-crash-<version>-mas.db；近 7 天内最新 3 份")
	}
	var bases []string
	for _, b := range []struct{ env, sub string }{{"LOCALAPPDATA", `Temp\AndroidEmulator`}, {"TEMP", "AndroidEmulator"}} {
		v := c.opt.getenv(b.env)
		if v == "" {
			return fmt.Errorf("环境变量 %s 没有设置", b.env)
		}
		p := filepath.Join(v, b.sub)
		if exists(p) {
			// [IO.Path]::GetFullPath: also the 8.3 short names expanded, or a %TEMP% given as an 8.3 short name (PROFIL~1 style) would be
			// a second folder and every dump in it found twice
			full, err := filepath.Abs(p)
			if err != nil {
				full = p
			}
			full = longPath(full)
			if !containsFold(bases, full) {
				bases = append(bases, full)
			}
		}
	}
	since := c.opt.now().AddDate(0, 0, -7)
	type dump struct {
		path, db string
		info     fs.FileInfo
	}
	var dumps []dump
	scan := func(b string, match *regexp.Regexp) {
		ents, err := listDir(b, false)
		if err != nil {
			return
		}
		for _, db := range ents {
			if !db.IsDir() || !match.MatchString(db.Name()) {
				continue
			}
			for _, f := range findFiles(filepath.Join(b, db.Name()), func(n string) bool { return strings.HasSuffix(strings.ToLower(n), ".dmp") }) {
				if !f.info.Mode().IsRegular() {
					continue
				}
				info, err := boundedSnapshot(f.path)
				if err != nil {
					c.L("  无法读取转储 " + f.path + "：" + errText(err))
					continue
				}
				if !info.ModTime().Before(since) {
					dumps = append(dumps, dump{path: f.path, db: db.Name(), info: info})
				}
			}
		}
	}
	for _, b := range bases {
		scan(b, crashDB)
	}
	if nextTmp != "" {
		scan(nextTmp, nextCrashDB)
	}
	// Where the new engine puts them when it refuses the root (enginetmp).
	if other := enginetmp.Fallback(c.root, c.opt.getenv("LOCALAPPDATA")); other != "" && enginetmp.Check(other) == nil {
		scan(other, nextCrashDB)
	}
	sort.SliceStable(dumps, func(i, j int) bool { return dumps[i].info.ModTime().After(dumps[j].info.ModTime()) })
	if len(dumps) > 3 {
		dumps = dumps[:3]
	}
	if len(dumps) == 0 {
		c.L("近 7 天没有")
		return nil
	}
	for _, d := range dumps {
		info := fmt.Sprintf("%s  %s  %s", d.path, d.info.ModTime().Local().Format("2006-01-02 15:04:05"), formatSize(float64(d.info.Size())))
		if d.info.Size() > dumpMaxBytes {
			c.L(info + "（超过 " + formatSize(float64(dumpMaxBytes)) + "，没拿）")
			continue
		}
		dst := filepath.Join(c.stage, "crash", d.db, d.info.Name())
		n, opened, err := c.copyBounded(d.path, dst, d.info.Size())
		if err != nil {
			return err
		}
		if !sourceUnchanged(d.path, d.info, opened, n) {
			if err := c.discardStageFile(dst); err != nil {
				return err
			}
			c.L(info + "（复制期间文件变化，没拿）")
			continue
		}
		c.L(info)
	}
	return nil
}

// diagnosticDumps adds only flat regular dump files from enabled instances. Copies already present in the
// ordinary crashpad collection (or another diagnostic archive) are identified by their complete staged bytes.
func (c *collector) diagnosticDumps() error {
	ids := make([]int, 0, len(c.diagnostics))
	for i, state := range c.diagnostics {
		if state.Enabled && c.opt.includes(i) {
			ids = append(ids, i)
		}
	}
	sort.Ints(ids)
	if len(ids) == 0 {
		return nil
	}
	seen := map[[32]byte]bool{}
	ordinary := findFiles(filepath.Join(c.stage, "crash"), func(n string) bool { return strings.HasSuffix(strings.ToLower(n), ".dmp") })
	for _, f := range ordinary {
		if !f.info.Mode().IsRegular() || f.info.Size() > dumpMaxBytes {
			continue
		}
		h, err := c.fileDigest(f.path, f.info.Size())
		if err != nil {
			return err
		}
		seen[h] = true
	}
	var failures []error
	for _, i := range ids {
		err := func() error {
			dir := filepath.Join(c.root, root.LogsDir, root.AvdName(i)+"-crashdumps")
			info, err := os.Lstat(dir)
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			if err != nil {
				return err
			}
			if !info.IsDir() {
				return fmt.Errorf("%s：诊断转储目录不是目录", root.AvdName(i))
			}
			files, err := listFiles(dir)
			if err != nil {
				return err
			}
			var snapshots []fs.FileInfo
			for _, f := range files {
				if !f.Mode().IsRegular() || !strings.HasSuffix(strings.ToLower(f.Name()), ".dmp") {
					continue
				}
				info, err := boundedSnapshot(filepath.Join(dir, f.Name()))
				if err != nil {
					return err
				}
				if !info.ModTime().Before(c.opt.now().Add(-diagnostics.MaxAge)) {
					snapshots = append(snapshots, info)
				}
			}
			sort.SliceStable(snapshots, func(a, b int) bool { return snapshots[a].ModTime().After(snapshots[b].ModTime()) })
			var taken, skipped, duplicates int
			for _, f := range snapshots {
				remaining := diagnosticLogCapBytes - c.diagnosticBytes[i]
				if f.Size() > remaining {
					skipped++
					c.L(fmt.Sprintf("  %s：诊断日志预算不足，跳过", filepath.Join(dir, f.Name())))
					continue
				}
				dst := filepath.Join(c.stage, root.LogsDir, root.AvdName(i)+"-crashdumps", f.Name())
				n, opened, err := c.copyBounded(filepath.Join(dir, f.Name()), dst, f.Size())
				if err != nil {
					return err
				}
				if !sourceUnchanged(filepath.Join(dir, f.Name()), f, opened, n) {
					if err := c.discardStageFile(dst); err != nil {
						return err
					}
					skipped++
					c.L("  " + f.Name() + "：复制期间文件变化，跳过")
					continue
				}
				h, err := c.fileDigest(dst, n)
				if err != nil {
					if cleanupErr := c.discardStageFile(dst); cleanupErr != nil {
						return cleanupErr
					}
					return err
				}
				if seen[h] {
					if err := c.discardStageFile(dst); err != nil {
						return err
					}
					duplicates++
					continue
				}
				seen[h] = true
				if err := os.Chtimes(dst, f.ModTime(), f.ModTime()); err != nil {
					if cleanupErr := c.discardStageFile(dst); cleanupErr != nil {
						return cleanupErr
					}
					return err
				}
				if c.diagnosticBytes == nil {
					c.diagnosticBytes = map[int]int64{}
				}
				c.diagnosticBytes[i] += n
				taken++
			}
			c.L(fmt.Sprintf("%s：近 30 天诊断转储 %d 份，重复 %d 份，预算或文件变化跳过 %d 份；诊断日志共 %s / %s", root.AvdName(i), taken, duplicates, skipped, formatSize(float64(c.diagnosticBytes[i])), formatSize(float64(diagnosticLogCapBytes))))
			return nil
		}()
		if err != nil {
			failures = append(failures, fmt.Errorf("%s：%w", root.AvdName(i), err))
		}
	}
	return errors.Join(failures...)
}

// FileInfo from directory listings may load its identity lazily on Windows. Pin dump identity
// at selection time so a replacement before copy cannot become the selected file retroactively.
func boundedSnapshot(path string) (fs.FileInfo, error) {
	f, err := openBoundedSource(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("不是常规文件：%s", path)
	}
	return info, nil
}

func sourceUnchanged(path string, before, opened fs.FileInfo, copied int64) bool {
	after, err := os.Lstat(path)
	return err == nil && after.Mode().IsRegular() && copied == before.Size() &&
		opened.Size() == before.Size() && opened.ModTime().Equal(before.ModTime()) && os.SameFile(before, opened) &&
		after.Size() == before.Size() && after.ModTime().Equal(before.ModTime()) && os.SameFile(opened, after)
}

func (c *collector) fileDigest(path string, size int64) ([32]byte, error) {
	var zero [32]byte
	f, err := root.OpenShared(path)
	if err != nil {
		return zero, err
	}
	defer f.Close()
	ctx := c.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	h := sha256.New()
	n, err := io.Copy(h, io.LimitReader(zipReader{ctx: ctx, r: f}, size))
	if err != nil {
		return zero, err
	}
	if n != size {
		return zero, io.ErrUnexpectedEOF
	}
	var sum [32]byte
	copy(sum[:], h.Sum(nil))
	return sum, nil
}

var (
	masDisplayName = regexp.MustCompile(`(?i)^AUTO-MAS`)
	masLogZip      = regexp.MustCompile(`(?i)^app\..*\.log\.zip$`)
)

func (c *collector) autoMAS() error {
	c.section("AUTO-MAS")
	loc, ver := "", ""
	entries, _ := c.h.UninstallEntries()
	for _, e := range entries {
		if masDisplayName.MatchString(e.DisplayName) && e.InstallLocation != "" && exists(e.InstallLocation) {
			loc, ver = e.InstallLocation, e.DisplayVersion
			break
		}
	}
	how := "卸载注册表"
	if loc == "" {
		procs, err := c.h.Processes(func(name string) bool { return strings.EqualFold(name, "AUTO-MAS.exe") })
		if err != nil {
			return err
		}
		for _, p := range procs {
			if p.ExePath != "" {
				loc, how = filepath.Dir(p.ExePath), "正在运行的 AUTO-MAS.exe"
				break
			}
		}
	}
	if loc == "" {
		c.L("没找到 AUTO-MAS 安装目录（不用 AUTO-MAS 的不用管）")
		return nil
	}
	c.masFound = true
	if exe := filepath.Join(loc, "AUTO-MAS.exe"); ver == "" && exists(exe) {
		ver, _ = c.h.ProductVersion(exe)
	}
	c.L(fmt.Sprintf("安装目录：%s（来自%s）", loc, how))
	c.L("版本：" + ver)
	dbg := filepath.Join(loc, "debug")
	if !exists(dbg) {
		c.L("安装目录下没有 debug 文件夹")
		return nil
	}
	// the logs in debug\ only: config\ and data\ hold the (encrypted) account passwords, never taken
	for _, fn := range []string{"app.log", "frontend.log"} {
		src := filepath.Join(dbg, fn)
		if !exists(src) {
			c.L(fn + "：没有")
			continue
		}
		n, err := trueLength(src)
		var got int64
		if err == nil {
			got, err = copyShared(src, filepath.Join(c.stage, "mas", fn), masLogTailBytes)
		}
		switch {
		case err != nil:
			c.L("复制 " + fn + " 失败：" + errText(err))
		case n > masLogTailBytes:
			c.L(fmt.Sprintf("%s：%s，只取了最后 %s", fn, formatSize(float64(n)), formatSize(float64(got))))
		default:
			c.L(fmt.Sprintf("%s：%s", fn, formatSize(float64(got))))
		}
	}
	files, err := listFiles(dbg)
	if err != nil {
		return err
	}
	var zips []fs.FileInfo
	for _, f := range files {
		if masLogZip.MatchString(f.Name()) {
			zips = append(zips, f)
		}
	}
	sort.SliceStable(zips, func(i, j int) bool { return zips[i].ModTime().After(zips[j].ModTime()) })
	if len(zips) == 0 {
		c.L("没有轮转压缩包 app.*.log.zip")
		return nil
	}
	got, err := copyShared(filepath.Join(dbg, zips[0].Name()), filepath.Join(c.stage, "mas", zips[0].Name()), 0)
	if err != nil {
		return err
	}
	c.L(fmt.Sprintf("%s：%s", zips[0].Name(), formatSize(float64(got))))
	return nil
}

// eventHit is the script's filter: qemu, emulator, AUTO-MAS, or adb as a word (the hex hashes in WER report paths
// often contain "adb").
var eventHit = regexp.MustCompile(`(?i)qemu|emulator|AUTO-MAS`)

func (c *collector) events() error {
	c.section("近 7 天 Application 日志（ID 1000/1001/1002，含 qemu / emulator / adb / AUTO-MAS）")
	ev, err := c.h.AppEvents(c.ctx)
	if err != nil {
		return err
	}
	var hits []AppEvent
	for _, e := range ev {
		if eventHit.MatchString(e.Message) || containsWordFold(e.Message, "adb") {
			hits = append(hits, e)
			if len(hits) == 30 {
				break
			}
		}
	}
	if len(hits) == 0 {
		c.L("没有")
		return nil
	}
	for _, e := range hits {
		c.L(fmt.Sprintf("%s  ID %d  %s", e.Time, e.ID, e.Provider))
		n := 0
		for _, ln := range splitCRLF(e.Message) {
			if netTrim(ln) == "" {
				continue
			}
			c.L("    " + netTrim(ln))
			if n++; n == 6 {
				break
			}
		}
	}
	return nil
}

// ---- 5. 现场 ----------------------------------------------------------------------------------------------------

var (
	deviceLine = regexp.MustCompile(`(?i)^emulator-([0-9]+)[\s\p{Z}]+(\S+)`)
	focusLine  = regexp.MustCompile(`(?i)mCurrentFocus|mFocusedApp`)
)

// liveLogcatArgs is the fresh snapshot taken before the Arknights classification: the buffers the host capture
// reads (logcatArgs in internal/emu), so the package gets what a running capture would have written.
var liveLogcatArgs = []string{"-d", "-v", "threadtime", "-b", "main,system,crash,events"}

// captureLiveLogcats stages a fresh logcat of each selected running Next instance before arknightsLaunches reads them.
// The resource watch writes its records into the guest's main buffer; a boot whose host capture did not run (for
// example, skipped because of an external capture or a failure) or whose capture file has not been copied yet would
// leave the package without the watch record of a failure that just happened. Only an instance whose live permit
// still holds is read, through liveAdb (the identity gate of the live section), and the snapshot is named like a
// logs\logcat file: the summary and the raw text then come from the same ZIP.
func (c *collector) captureLiveLogcats() {
	if len(c.running) == 0 || c.adbPort == 5037 {
		return
	}
	// only a server that already listens, as live(): never one of our own
	ls, err := c.adbListeners()
	if err != nil {
		c.L("  现场 logcat 没补采：读不到 adb server 列表：" + errText(err))
		return
	}
	listening := false
	for _, l := range ls {
		if l.port == c.adbPort {
			listening = true
			break
		}
	}
	if !listening {
		return // live() says why, once
	}
	stamp := c.now().Format("20060102-150405")
	for _, t := range c.running {
		i, known := instanceIndexOf(t.name)
		if !known || c.instanceEngine(i) != engine.Next || t.consolePort == 0 {
			continue
		}
		if _, remaining := c.liveLogRoom(t.name); remaining <= 0 {
			c.L(fmt.Sprintf("  %s：现场 logcat 没补采：日志预算已满", t.name))
			continue
		}
		if why := c.permitOutlived(t.name); why != "" {
			c.L(fmt.Sprintf("  %s：现场 logcat 没补采（%s）", t.name, why))
			continue
		}
		serial := "emulator-" + strconv.Itoa(t.consolePort)
		var out bytes.Buffer
		res, gateErr := c.liveAdb(t.name, serial, nativeTimeout, &out, "logcat", liveLogcatArgs...)
		if gateErr != nil {
			continue // the gate stopped the read and said why
		}
		name := "logcat-" + t.name + "-" + stamp + "-live.txt"
		written := int64(-1)
		if out.Len() > 0 {
			p, n, err := c.stageLiveLogcat(t.name, name, out.Bytes())
			if err != nil {
				c.L("  现场 logcat 没存下：" + errText(err))
				continue
			}
			if p == "" {
				c.L(fmt.Sprintf("  %s：现场 logcat 没补采：日志预算已满", t.name))
				continue
			}
			written = n
			c.stagedLogcats = append(c.stagedLogcats, stagedLogcat{instance: t.name, stamp: stamp, path: p, truncated: res.TimedOut || n < int64(out.Len())})
		}
		switch {
		case res.TimedOut && out.Len() > 0:
			c.L(fmt.Sprintf("  %s：现场 logcat 补采超时（%d 秒），已读到的部分存下了", t.name, int(nativeTimeout.Seconds())))
		case res.TimedOut:
			c.L(fmt.Sprintf("  %s：现场 logcat 补采超时（%d 秒），没有输出", t.name, int(nativeTimeout.Seconds())))
		case res.ExitCode != 0:
			msg := netTrim(res.Stderr)
			if msg == "" {
				msg = "退出码 " + strconv.Itoa(res.ExitCode)
			}
			c.L(fmt.Sprintf("  %s：现场 logcat 补采失败：%s", t.name, msg))
		case out.Len() == 0:
			c.L(fmt.Sprintf("  %s：现场 logcat 没有输出", t.name))
		case written < int64(out.Len()):
			c.L(fmt.Sprintf("  %s：现场 logcat 已补采（logs\\%s，%d 字节，日志预算只留得下这么多）", t.name, name, written))
		default:
			c.L(fmt.Sprintf("  %s：现场 logcat 已补采（logs\\%s，%d 字节）", t.name, name, out.Len()))
		}
	}
}

// liveLogRoom counts copied logs and all earlier live snapshots. As in emulatorLogs, a diagnostic
// instance has its own pool; all other instances share one.
func (c *collector) liveLogRoom(name string) (pool int, remaining int64) {
	if i, ok := diagnosticIndex(name); ok && c.diagnostics[i].Enabled {
		return i, diagnosticLogCapBytes - c.diagnosticBytes[i]
	}
	return -1, logCapBytes - c.sharedLogBytes
}

// stageLiveLogcat clips only the incoming snapshot, never files already named in the summary.
// Keep the prefix as for copied logcats: the classifier treats truncation as a missing end.
func (c *collector) stageLiveLogcat(name, file string, data []byte) (path string, written int64, err error) {
	pool, remaining := c.liveLogRoom(name)
	size := min(int64(len(data)), remaining)
	if size <= 0 {
		return "", 0, nil
	}
	p := filepath.Join(c.stage, root.LogsDir, file)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return "", 0, err
	}
	f, err := os.OpenFile(p, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return "", 0, err
	}
	_, err = f.Write(data[:size])
	if e := f.Close(); err == nil {
		err = e
	}
	if err != nil {
		return "", 0, errors.Join(err, c.discardStageFile(p))
	}
	if pool < 0 {
		c.sharedLogBytes += size
	} else {
		if c.diagnosticBytes == nil {
			c.diagnosticBytes = map[int]int64{}
		}
		c.diagnosticBytes[pool] += size
	}
	return p, size, nil
}

// liveCommands are the commands run on each running instance, with the tag of their file. dmesg is not in
// collect-info.ps1 (the parity tests leave it out, goOnlyLiveTag): the guest kernel's view of the disks is wanted for
// every instance when a game finds its local files broken (ModAVD/ModAVD#89), not only with diagnostics on.
var liveCommands = []struct {
	tag, kind string
	args      []string
	needsRoot bool
}{
	{"getprop", "shell", []string{"getprop"}, false},
	{"window-focus", "shell", []string{"dumpsys", "window"}, false},
	{"logcat-crash", "logcat", []string{"-d", "-b", "crash"}, false},
	{"dmesg", "shell", []string{"su 0 dmesg || dmesg"}, true},
}

func (c *collector) live() error {
	c.section("现场")
	if len(c.running) == 0 && !c.cmdlineUnreadable {
		c.L("没有实例在运行，跳过")
		return nil
	}
	// only a server that already listens; never one of our own, never 5037
	if c.adbPort == 5037 {
		c.L("adb 端口配置成了 5037，按规定不用，跳过")
		return nil
	}
	ls, err := c.adbListeners()
	if err != nil {
		return err
	}
	var server *adbListener
	for i := range ls {
		if ls[i].port == c.adbPort {
			server = &ls[i]
			break
		}
	}
	if server == nil {
		c.L(fmt.Sprintf("端口 %d 上没有 adb server 在监听，跳过（不自己起 server）", c.adbPort))
		return nil
	}
	// the script runs the server's own adb.exe here; the host protocol needs no client at all
	c.L(fmt.Sprintf("adb：按 adb 主机协议直接连 -P %d（pid %d 的 adb server；不调用 adb.exe，不会起 server）", c.adbPort, server.pid))
	liveDir := filepath.Join(c.stage, "live")
	if err := os.MkdirAll(liveDir, 0o755); err != nil {
		return err
	}

	targets := append([]liveTarget(nil), c.running...)
	if c.cmdlineUnreadable {
		// fallback: the emulator-<port> serials of the device list, mapped to instance names with the port plan
		c.L("qemu 命令行读不到（多半是模拟器以管理员身份运行），现场按 adb 设备列表推算")
		res := c.adbDevicesCommand()
		if res.TimedOut {
			c.L("  adb devices：超时（20 秒），已放弃")
		} else {
			found := 0
			for _, line := range splitCRLF(string(res.Stdout)) {
				m := deviceLine.FindStringSubmatch(line)
				if m == nil {
					continue
				}
				found++
				cport, _ := strconv.Atoi(m[1])
				state := m[2]
				off := cport - c.plan.Base
				if off < 0 || off%root.PortStep != 0 {
					c.L(fmt.Sprintf("  emulator-%d：端口不符合 PORT_BASE=%d、PORT_STEP=%d，推算不出实例，跳过", cport, c.plan.Base, root.PortStep))
					continue
				}
				idx := off / root.PortStep
				name := root.AvdNamePrefix + strconv.Itoa(idx)
				known := false
				zeroPort := -1
				for i, t := range targets {
					if cport != 0 && t.consolePort == cport {
						known = true
					}
					if strings.EqualFold(t.name, name) {
						if t.consolePort != 0 {
							known = true
						} else {
							zeroPort = i
						}
					}
				}
				if known {
					continue
				}
				if !c.opt.includesName(name) {
					continue
				}
				source := "PORT_BASE、PORT_STEP 是后端 constants.py 的常量"
				if c.plan.Base != root.DefaultPortBase {
					source = "PORT_BASE 是 mas-avd.json 的 portBase，PORT_STEP 是后端 constants.py 的常量"
				}
				c.L(fmt.Sprintf("  emulator-%[1]d（%[2]s）→ %[3]s：按 (%[1]d - %[4]d) / %[5]d 推算（%[6]s）",
					cport, state, name, c.plan.Base, root.PortStep, source))
				if state != "device" {
					c.L("    状态不是 device，跳过")
					continue
				}
				if !containsFold(c.instances, name) {
					c.L("    本 ModAVD 目录的 avd 下没有这个实例，跳过")
					continue
				}
				// The device list only names a port: it is taken only when a verified qemu
				// registration permits that endpoint, never from the process name or the port alone.
				permit, ok := c.permits[idx]
				if !ok {
					switch c.owners[idx] {
					case ownershipExcluded:
						c.L("    登记指向别的实例目录，不采集")
					case ownershipConfirmed:
						c.L("    登记的端点不明，不采集")
					default:
						c.L("    归属没确认，不采集现场（只留名字和端口）")
					}
					continue
				}
				if permit.consolePort != cport {
					c.L(fmt.Sprintf("    登记的端点 %d 和 emulator-%d 对不上，不采集", permit.consolePort, cport))
					continue
				}
				if zeroPort >= 0 {
					// The process named the instance but no console port; the device list supplies it.
					targets[zeroPort].consolePort = cport
					continue
				}
				if !permit.inferred {
					continue // a readable qemu is already in the direct queue
				}
				targets = append(targets, liveTarget{name: name, consolePort: cport, inferred: true})
			}
			if found == 0 {
				c.L(fmt.Sprintf("  adb devices 里没有 emulator-* 设备（退出码 %d）", res.ExitCode))
			}
		}
	}
	if len(targets) == 0 {
		c.L("没有可采集的实例，跳过")
		return nil
	}

	proxied := appProxyInstances(filepath.Join(c.root, root.MetadataFile))
	for _, t := range targets {
		if t.consolePort == 0 {
			c.L(t.name + "：命令行里没有 -port / -ports，取不到序列号，跳过")
			continue
		}
		serial := "emulator-" + strconv.Itoa(t.consolePort)
		if t.inferred {
			c.L(fmt.Sprintf("%s（%s，实例名是推算的）：", t.name, serial))
		} else {
			c.L(fmt.Sprintf("%s（pid %d，%s）：", t.name, t.pid, serial))
		}
		if why := c.permitOutlived(t.name); why != "" {
			c.L("  采集前复核：" + why + "，不采集")
			continue
		}
		c.liveSerials = append(c.liveSerials, liveSerial{name: t.name, serial: serial})
		if err := c.screenshot(t.name, filepath.Join(liveDir, "screen-"+t.name+".png"), serial); err != nil {
			c.L("  截图出错：" + errText(err))
		}
		c.hostFrame(liveDir, t.name)
		for _, lc := range liveCommands {
			if err := c.liveCommand(liveDir, t.name, serial, lc.tag, lc.kind, lc.args, lc.needsRoot); err != nil {
				c.L(fmt.Sprintf("  %s 出错：%s", lc.tag, errText(err)))
			}
		}
		if i, ok := diagnosticIndex(t.name); ok && c.diagnostics[i].Enabled {
			for _, lc := range diagnosticLiveCommands {
				if err := c.liveCommand(liveDir, t.name, serial, lc.tag, lc.kind, lc.args, false); err != nil {
					c.L(fmt.Sprintf("  %s 出错：%s", lc.tag, errText(err)))
				}
			}
		}
		// not in the script: the per-app proxy's guest state and log, for the instances that have one set
		configuredProxy := proxied[strings.ToLower(t.name)]
		if i, known := instanceIndexOf(t.name); known && c.instanceEngine(i) == engine.Next {
			if err := c.nextServiceDiagnostics(liveDir, t.name, serial, c.nextPlay[i], configuredProxy); err != nil {
				c.L(fmt.Sprintf("  新引擎服务：写入失败：%s", errText(err)))
			}
		} else if known && c.instanceEngine(i) == engine.Classic && configuredProxy {
			if err := c.liveCommand(liveDir, t.name, serial, "app-proxy", "shell", appProxyCommand, false); err != nil {
				c.L("  app-proxy 出错：" + errText(err))
			}
		} else if configuredProxy {
			c.L("  app-proxy：无法识别实例引擎，未读取代理文件。")
		}
		// The system's own crash and ANR records, readable as the ordinary shell user (no root), and optionally
		// the full bug report. Their raw text is private diagnostics: it goes under crash/, never the publishable
		// live folder.
		c.dropbox(t.name, serial, liveDir, filepath.Join(c.stage, "crash", "android"))
		if c.opt.BugReport {
			c.bugReport(t.name, serial, filepath.Join(c.stage, "crash", "android"))
		}
	}
	return nil
}

// errLiveStopped: the instance's qemu identity no longer holds; every later live read of it is skipped.
var errLiveStopped = errors.New("现场读取已停止")

// liveGate is passed before every live read of one instance, whichever entry makes it (screenshot, a live
// command, the delayed frame rate sample). It rechecks that the endpoint still belongs to the qemu the permit
// was issued to. Once the check fails, every later read of that instance is stopped (no retry, no new permit);
// what was collected stays and the summary says so once.
func (c *collector) liveGate(name string) error {
	key := strings.ToLower(name)
	c.liveMu.Lock()
	defer c.liveMu.Unlock()
	if c.liveStopped[key] {
		return errLiveStopped
	}
	why := c.permitOutlived(name)
	if why == "" {
		return nil
	}
	if c.liveStopped == nil {
		c.liveStopped = map[string]bool{}
	}
	c.liveStopped[key] = true
	c.L(fmt.Sprintf("%s：采集中途实例身份变了，后面的现场没有采（%s）", name, why))
	return errLiveStopped
}

// liveAdb is the only way live collection reads a device: it passes the identity gate first, so no entry can
// read without it. errLiveStopped means the gate stopped the read; adb errors are inside the result, as before.
func (c *collector) liveAdb(name, serial string, timeout time.Duration, w io.Writer, kind string, args ...string) (adbResult, error) {
	return c.liveAdbCtx(c.ctx, name, serial, timeout, w, kind, args...)
}

// liveAdbCtx is liveAdb with a context of its own (a step's overall deadline), still behind the identity gate.
func (c *collector) liveAdbCtx(ctx context.Context, name, serial string, timeout time.Duration, w io.Writer, kind string, args ...string) (adbResult, error) {
	if err := c.liveGate(name); err != nil {
		return adbResult{}, err
	}
	if ctx == nil {
		ctx = c.ctx
	}
	return adbLive(ctx, c.adbPort, serial, timeout, w, kind, args...), nil
}

// now is the collector's clock: the test's fake one when set, the real one otherwise.
func (c *collector) now() time.Time {
	if c.opt.now != nil {
		return c.opt.now()
	}
	return time.Now()
}

// permitOutlived explains why the permit behind instance name no longer names the qemu it was issued to: that
// process (PID and creation time) is gone or its PID now names another process, or the qemu no longer serves the
// permit's console port, or the evidence that bound it to this instance is gone (the new engine's registration no
// longer names this root's instance directory; a classic qemu without a registration no longer holds the run
// lock). "" when the identity still holds. The adb serial is chosen again at every request, so without this
// check an instance restarted between two reads would get the old session's permit.
func (c *collector) permitOutlived(name string) string {
	idx, ok := instanceIndexOf(name)
	if !ok {
		return "实例名不认识"
	}
	permit, ok := c.permits[idx]
	if !ok {
		return "许可已撤销"
	}
	if permit.pid == 0 || permit.started.IsZero() {
		return "qemu 身份不明（PID 或创建时间读不到）"
	}
	procs, err := c.h.Processes(emulatorProcessName)
	if err != nil {
		return "进程表读不到：" + errText(err)
	}
	for _, q := range procs {
		if q.PID != permit.pid {
			continue
		}
		if !q.Started.Equal(permit.started) {
			return fmt.Sprintf("PID %d 现在不是同一个进程（创建时间变了）", permit.pid)
		}
		if port, ok := c.processConsolePort(q); !ok || port != permit.consolePort {
			return fmt.Sprintf("PID %d 的端点已不是 %d", permit.pid, permit.consolePort)
		}
		if permit.byCommand {
			instanceDir := (&root.Root{Dir: c.root}).InstanceDir(idx)
			if !adb.RunLockHeldBy(instanceDir, q.PID, q.Started) {
				return "本实例的运行锁已经不在这个 qemu 手里"
			}
		} else if c.instanceEngine(idx) == engine.Next && !c.registrationNames(q, idx) {
			return "运行登记不再指向本实例目录"
		}
		return ""
	}
	return fmt.Sprintf("PID %d 的 qemu 已经不在了", permit.pid)
}

// instanceEngine is index i's engine: a missing key is classic, as avd.List reads it.
func (c *collector) instanceEngine(i int) engine.Kind {
	if k, known := c.engines[i]; known {
		return k
	}
	return engine.Classic
}

// registrationNames: q's runtime registrations are there and every one names instance idx of this root, as when
// the permit was issued (a registration naming another directory excludes it, like the first scan).
func (c *collector) registrationNames(q Process, idx int) bool {
	want := (&root.Root{Dir: c.root}).InstanceDir(idx)
	regs := c.registrations(q)
	if len(regs) == 0 {
		return false
	}
	for _, reg := range regs {
		if !strings.EqualFold(filepath.Clean(reg.avdDir), filepath.Clean(want)) {
			return false
		}
	}
	return true
}

// processConsolePort is the console port process q serves now: the readable command line's, else its runtime
// registration's.
func (c *collector) processConsolePort(q Process) (int, bool) {
	if q.CommandLine != "" {
		if _, port := emulatorTarget(q.CommandLine); port != 0 {
			return port, true
		}
	}
	if reg, ok := c.registered(q); ok && reg.console > 0 {
		return reg.console, true
	}
	return 0, false
}

// diagnosticIndex accepts only canonical instance names, so another instance cannot borrow its budget.
func diagnosticIndex(name string) (int, bool) {
	if !strings.HasPrefix(strings.ToLower(name), root.AvdNamePrefix) {
		return 0, false
	}
	i, err := strconv.Atoi(name[len(root.AvdNamePrefix):])
	return i, err == nil && root.ValidIndex(i) && strings.EqualFold(name, root.AvdName(i))
}

// instanceIndexOf is the index an instance name stands for, also of a non-canonical spelling (mas_03,
// MAS_3.INI), as avd.List counts them. Unlike diagnosticIndex it does not require the canonical name.
func instanceIndexOf(name string) (int, bool) {
	if !strings.HasPrefix(strings.ToLower(name), root.AvdNamePrefix) {
		return 0, false
	}
	i, err := strconv.Atoi(name[len(root.AvdNamePrefix):])
	return i, err == nil
}

// instanceEngineOf is index i's engine as avd.List reads it: a missing key is classic; a value that is there but not
// a string is engine.Unknown, never classic (B2, and the instance is never hidden for it).
func instanceEngineOf(instancesMeta *jsonord.Obj, i int) engine.Kind {
	k, _ := engine.Of(instancesMeta.Get(strconv.Itoa(i)).Obj())
	return k
}

// engineLabel names an engine for the summary: its display name and raw value, or that it is unknown.
func engineLabel(k engine.Kind) string {
	if spec, _ := engine.For(k); spec.Name != "" {
		return fmt.Sprintf("%s（%s）", spec.Name, k)
	}
	return fmt.Sprintf("未知引擎（%q）", string(k))
}

// engineShort is the display name alone, for a line that already has parentheses.
func engineShort(k engine.Kind) string {
	if spec, _ := engine.For(k); spec.Name != "" {
		return spec.Name
	}
	return fmt.Sprintf("未知引擎 %q", string(k))
}

// copyBounded copies at most the size planned for this file, even if a live source grows.
// Failed partial files are removed so neither the budget nor the ZIP can contain unaccounted bytes.
func (c *collector) copyBounded(src, dst string, limit int64) (int64, fs.FileInfo, error) {
	if c.ctx != nil {
		if err := c.ctx.Err(); err != nil {
			return 0, nil, err
		}
	}
	pathInfo, err := os.Lstat(src)
	if err != nil {
		return 0, nil, err
	}
	if !pathInfo.Mode().IsRegular() {
		return 0, nil, fmt.Errorf("不是常规文件：%s", src)
	}
	// Pin the identity before any later path lookup. On Windows Lstat's file ID is lazy,
	// so SameFile(Lstat, opened) alone can identify a replacement instead of the original.
	pinned, err := openBoundedSource(src)
	if err != nil {
		return 0, nil, err
	}
	defer pinned.Close()
	pinnedInfo, err := pinned.Stat()
	if err != nil {
		return 0, nil, err
	}
	if !pinnedInfo.Mode().IsRegular() {
		return 0, nil, fmt.Errorf("不是常规文件：%s", src)
	}
	if limit < 0 {
		limit = 0
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0755); err != nil {
		return 0, nil, err
	}
	if c.opt.beforeBoundedOpen != nil {
		c.opt.beforeBoundedOpen()
	}
	in, err := root.OpenShared(src)
	if err != nil {
		return 0, nil, err
	}
	defer in.Close()
	opened, err := in.Stat()
	if err != nil {
		return 0, nil, err
	}
	if !opened.Mode().IsRegular() || !os.SameFile(pinnedInfo, opened) {
		return 0, nil, fmt.Errorf("源文件在打开前发生替换：%s", src)
	}
	out, err := os.Create(dst)
	if err != nil {
		return 0, nil, err
	}
	ctx := c.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	if c.opt.beforeBoundedRead != nil {
		c.opt.beforeBoundedRead()
	}
	snapshot := &io.LimitedReader{R: zipReader{ctx: ctx, r: in}, N: limit}
	var n int64
	if c.opt.Instances != nil && filepath.Dir(dst) == filepath.Join(c.stage, root.LogsDir) && hostSampleName.MatchString(filepath.Base(dst)) {
		n, err = c.opt.copyHostSample(out, snapshot)
	} else {
		n, err = io.Copy(out, snapshot)
	}
	if e := out.Close(); err == nil {
		err = e
	}
	if err == nil {
		opened, err = in.Stat()
	}
	if err != nil {
		if cleanupErr := c.discardStageFile(dst); cleanupErr != nil {
			return 0, nil, cleanupErr
		}
		return 0, nil, err
	}
	if read := limit - snapshot.N; opened.Size() > read {
		c.L(fmt.Sprintf("  %s：仅复制前 %d 字节，复制结束时源文件 %d 字节（快照截断）", src, read, opened.Size()))
	}
	return n, opened, nil
}

func (c *collector) discardStageFile(path string) error {
	if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		c.stageError = fmt.Errorf("删除未完成的暂存文件 %s 失败：%w", path, err)
		return c.stageError
	}
	return nil
}

var diagnosticLiveCommands = []struct {
	tag, kind string
	args      []string
}{
	{"logcat-all", "logcat", []string{"-d", "-b", "all"}},
	{"meminfo", "shell", []string{"cat /proc/meminfo"}},
	{"activity-processes", "shell", []string{"dumpsys activity processes | head -n 300"}},
}

// appProxyCommand reads the per-app proxy daemon's state and the end of its log, as the shell user (the daemon writes
// them 0644 into a directory modavd made as that user). One argument: adbLive joins a shell command's arguments as
// they are.
var appProxyCommand = []string{"cat " + appproxy.GuestDir + "/" + appproxy.StateName + "; echo; tail -n 200 " +
	appproxy.GuestDir + "/" + appproxy.LogName}

// appProxyInstances are the instances (lower-case names) that have instances.<i>.appProxy in mas-avd.json; none
// when it cannot be read.
func appProxyInstances(metadataPath string) map[string]bool {
	out := map[string]bool{}
	b, err := os.ReadFile(metadataPath)
	if err != nil {
		return out
	}
	v, err := jsonord.Parse(b)
	if err != nil {
		return out
	}
	insts := v.Obj().Get("instances").Obj()
	for _, k := range insts.Keys() {
		i, err := strconv.Atoi(k)
		if err == nil && root.ValidIndex(i) && insts.Get(k).Obj().Has(appproxy.MetaKey) {
			out[strings.ToLower(root.AvdName(i))] = true
		}
	}
	return out
}

// adbDevicesCommand is `adb -P <port> devices`: the list as adb.exe prints it.
func (c *collector) adbDevicesCommand() adbResult {
	ctx, cancel := context.WithTimeout(c.ctx, nativeTimeout)
	defer cancel()
	list, err := adbDevices(ctx, c.adbPort)
	switch {
	case ctx.Err() == context.DeadlineExceeded:
		return adbResult{TimedOut: true}
	case err != nil:
		return adbResult{ExitCode: 1, Stderr: "adb: " + err.Error() + "\n"}
	}
	return adbResult{Stdout: []byte("List of devices attached\n" + list + "\n")}
}

func (c *collector) screenshot(name, png, serial string) error {
	f, err := os.Create(png)
	if err != nil {
		return err
	}
	res, gateErr := c.liveAdb(name, serial, nativeTimeout, f, "exec-out", "screencap", "-p")
	closeErr := f.Close()
	if gateErr != nil {
		// the identity gate stopped the read and said so in the summary; nothing was collected
		_ = os.Remove(png)
		return nil
	}
	if closeErr != nil {
		return closeErr
	}
	fi, err := os.Stat(png)
	if err != nil {
		return err
	}
	ok := false
	if fi.Size() > 8 {
		if b, err := os.ReadFile(png); err == nil {
			ok = bytes.HasPrefix(b, []byte{0x89, 'P', 'N', 'G'})
		}
	}
	switch {
	case res.TimedOut:
		c.L("  截图：超时（20 秒），已放弃")
	case ok:
		c.L("  截图：" + formatSize(float64(fi.Size())))
	default:
		c.L(fmt.Sprintf("  截图：失败，退出码 %d %s", res.ExitCode, netTrim(res.Stderr)))
	}
	if !ok {
		_ = os.Remove(png)
	}
	return nil
}

// adbTextMode is what adb.exe makes of the guest's output on Windows: it writes stdout and stderr through the C
// runtime's text mode, which turns every LF into CRLF (a CRLF the guest sent becomes CR CR LF). The script gets that;
// the host protocol gets the guest's bytes as they are.
func adbTextMode(s string) string { return strings.ReplaceAll(s, "\n", "\r\n") }

func (c *collector) liveCommand(liveDir, name, serial, tag, kind string, args []string, needsRoot bool) error {
	res, err := c.liveAdb(name, serial, nativeTimeout, nil, kind, args...)
	if err != nil {
		return nil // the identity gate stopped the read and said so in the summary
	}
	if res.TimedOut {
		c.L(fmt.Sprintf("  %s：超时（20 秒），已放弃", tag))
		return nil
	}
	if needsRoot && res.ExitCode != 0 {
		// The command wants root and failed: when the guest has no usable su, that is
		// not a failure of the report, just one line and nothing collected. A probe
		// that could not tell (timeout, adb trouble) proves nothing: the command's own
		// failure is kept and the rest goes on.
		hasRoot, known, gateErr := c.guestHasRoot(name, serial)
		if gateErr != nil {
			return nil // the identity gate stopped the read and said so
		}
		if known && !hasRoot {
			if tag == "dmesg" {
				// the engine's own log on the host keeps the guest kernel output (e2fsck at boot, init's
				// unmounts), so the skipped dmesg is not the only kernel view in the package.
				c.L("  这台实例没有 root，跳过 dmesg；内核输出在模拟器日志里")
			} else {
				c.L(fmt.Sprintf("  这台实例没有 root，跳过 %s", tag))
			}
			return nil
		}
	}
	res.Stderr = adbTextMode(res.Stderr)
	text := adbTextMode(decodeText(res.Stdout))
	if tag == "window-focus" {
		var keep []string
		for _, l := range splitCRLF(text) {
			if focusLine.MatchString(l) {
				keep = append(keep, netTrim(l))
			}
		}
		text = strings.Join(keep, "\r\n")
		for _, l := range keep {
			if l != "" {
				c.L("  " + l)
			}
		}
	}
	if netTrim(res.Stderr) != "" {
		text += "\r\n# stderr:\r\n" + res.Stderr
	}
	if err := os.WriteFile(filepath.Join(liveDir, name+"-"+tag+".txt"), []byte(text), 0o644); err != nil {
		return err
	}
	c.L(fmt.Sprintf("  %s：退出码 %d，%d 字符", tag, res.ExitCode, utf16Len(text)))
	return nil
}

// guestHasRoot asks the guest whether su gives root: `su 0 id -u` printing 0. known is false when the probe
// could not answer (it timed out, or adb itself failed): that is not the same as a refusal. It is only run when a
// command that wants root already failed, so a working root adds no request.
func (c *collector) guestHasRoot(name, serial string) (hasRoot, known bool, err error) {
	var out bytes.Buffer
	res, err := c.liveAdb(name, serial, nativeTimeout, &out, "shell", "su 0 id -u")
	if err != nil {
		return false, false, err
	}
	if res.TimedOut || strings.HasPrefix(netTrim(res.Stderr), "adb:") {
		return false, false, nil // the probe did not get through; not a denial
	}
	return res.ExitCode == 0 && strings.TrimSpace(out.String()) == "0", true, nil
}

// ---- 6. 打包 ----------------------------------------------------------------------------------------------------

// zipStage writes every file of the stage into dst: summary.txt first, then by entry name (Sort-Object order),
// names relative to the stage with '/'. Disk images, snapshots, user data and AUTO-MAS config / data are never
// staged; if one ever were, it is left out here too.
func zipStage(ctx context.Context, dst, stage string) ([]string, error) {
	return zipStageWithFile(ctx, dst, stage, nil)
}

// zipStageWithFile can retain an exclusively created archive handle throughout
// publication. A supplied file is closed on every path, just like a created one.
func zipStageWithFile(ctx context.Context, dst, stage string, opened *os.File) ([]string, error) {
	if opened != nil {
		defer opened.Close()
	}
	type item struct{ path, name string }
	var files []item
	queue := []item{{stage, ""}}
	for len(queue) > 0 {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		it := queue[0]
		queue = queue[1:]
		ents, err := listDir(it.path, true)
		if err != nil {
			return nil, err
		}
		for _, e := range ents {
			if !e.IsDir() {
				files = append(files, item{filepath.Join(it.path, e.Name()), it.name + e.Name()})
			}
		}
		for _, e := range ents {
			if e.IsDir() {
				queue = append(queue, item{filepath.Join(it.path, e.Name()), it.name + e.Name() + "/"})
			}
		}
	}
	sort.SliceStable(files, func(i, j int) bool {
		si, sj := files[i].name == "summary.txt", files[j].name == "summary.txt"
		if si != sj {
			return si
		}
		return cultureCompare(files[i].name, files[j].name) < 0
	})
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	f := opened
	if f == nil {
		var err error
		f, err = os.Create(dst)
		if err != nil {
			return nil, err
		}
	}
	var err error
	zw := zip.NewWriter(f)
	var names []string
	for _, it := range files {
		if forbiddenEntry(it.name) {
			continue
		}
		if err = addZipFile(ctx, zw, it.path, it.name); err != nil {
			break
		}
		names = append(names, it.name)
	}
	if cerr := zw.Close(); err == nil {
		err = cerr
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = ctx.Err()
	}
	if err != nil {
		os.Remove(dst)
		return nil, err
	}
	return names, nil
}

func addZipFile(ctx context.Context, zw *zip.Writer, path, name string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	in, err := os.Open(path)
	if err != nil {
		return err
	}
	defer in.Close()
	fi, err := in.Stat()
	if err != nil {
		return err
	}
	h, err := zip.FileInfoHeader(fi)
	if err != nil {
		return err
	}
	h.Name, h.Method = name, zip.Deflate
	// FileInfoHeader converts the timestamp to UTC; the package script stores local DOS fields.
	h.Modified = fi.ModTime().In(time.Local)
	w, err := zw.CreateHeader(h)
	if err != nil {
		return err
	}
	_, err = io.Copy(w, zipReader{ctx: ctx, r: in})
	return err
}

// Wrapping the source also prevents io.Copy from taking os.File.WriteTo and bypassing the per-read cancel check.
type zipReader struct {
	ctx context.Context
	r   io.Reader
}

func (r zipReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.r.Read(p)
}

// forbiddenEntry: disk images (*.img, *.qcow2), snapshots, user data and AUTO-MAS's config\ and data\.
func forbiddenEntry(name string) bool {
	l := strings.ToLower(name)
	if strings.HasSuffix(l, ".img") || strings.HasSuffix(l, ".qcow2") || strings.HasPrefix(l, "mas/config/") ||
		strings.HasPrefix(l, "mas/data/") {
		return true
	}
	for _, p := range strings.Split(l, "/") {
		if p == "snapshots" || strings.HasPrefix(p, "userdata") {
			return true
		}
	}
	return false
}
