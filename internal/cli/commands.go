package cli

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"modavd/internal/avd"
	"modavd/internal/buildinfo"
	"modavd/internal/components"
	"modavd/internal/emu"
	"modavd/internal/engine"
	"modavd/internal/errs"
	"modavd/internal/framegen"
	"modavd/internal/i18n"
	"modavd/internal/instsettings"
	"modavd/internal/logx"
	"modavd/internal/mcp"
	"modavd/internal/regional"
	"modavd/internal/report"
	"modavd/internal/root"
	"modavd/internal/update"
)

// command is one subcommand: its help, its arguments and what it runs.
type command struct {
	name     string
	args     string // usage after the name
	summary  string
	details  string
	flags    []flagSpec
	posNames []string // what each positional argument is, for "缺少…"
	minPos   int
	maxPos   int // -1 = any number
	// passthrough: after <i> everything is taken verbatim (adb args, a guest command); restName says what it is and
	// makes it required.
	passthrough bool
	restName    string
	raw         bool // writes its own stdout (adb, mcp): no envelope, no summary
	// final: a successful result stands even when Ctrl+C came during the run, because it reports a change that was
	// made (an instance created, stopped ...) or does not depend on the context. Without it such a run fails with
	// errs.Canceled: a query whose adb calls were killed half way returns what it saw by then.
	final      bool
	dataOutput bool // stdout carries untranslated application data even without --json
	// partial: an error can still carry a partial result (a canceled import) worth showing and keeping in the
	// JSON envelope's data.
	partial bool
	run     func(c *cmdCtx) (any, error)
	human   func(w io.Writer, data any)
	exit    func(data any, json bool) int // exit code of a successful run; nil = 0
	// available: the host can do something with the command; nil = always. options is the same for single options, by
	// name. Only help reads them: the rest is still parsed, so that a caller gets the specific reason of the refusal.
	available func(hostCaps) bool
	options   map[string]func(hostCaps) bool
	alias     bool // another command does the same; kept for the callers it has, and out of the command list
}

func (c *command) usage() string {
	if c.args == "" {
		return "modavd " + c.name
	}
	return "modavd " + c.name + " " + c.args
}

func (c *command) usageAdvice() string {
	return "用法：" + entryOf(c).Usage
}

const helpAdvice = "运行 modavd help 查看全部命令"

// dataDiskHelp is the data disk's two modes, in create's and set's help.
const dataDiskHelp = "数据盘两种：--data-gb auto 自动扩盘（默认），一开始就是 256 GB，磁盘镜像按实际写入增长，宿主盘只为写进去的数据付空间" +
	"（比 64 GB 多占约 1 GB 的文件系统结构）；--data-gb N 指定 16–512 GB，不自动扩，快满时提醒。"

// dataGBOpt reads --data-gb: auto (true) or a size; neither when not given.
func dataGBOpt(inv *invocation) (gb *int, auto bool, err error) {
	if !inv.isSet("data-gb") {
		return nil, false, nil
	}
	v := strings.TrimSpace(inv.strOpt("data-gb"))
	if strings.EqualFold(v, "auto") {
		return nil, true, nil
	}
	n, convErr := strconv.Atoi(v)
	if convErr != nil {
		return nil, false, errs.Newf(errs.InvalidArgument, "--data-gb 只能是 auto 或 %d–%d 的整数（GB），收到「%s」",
			avd.MinDataPartitionGB, avd.MaxDataPartitionGB, v)
	}
	return &n, false, nil
}

var (
	optIndex           = flagSpec{"index", kindString, "N", "实例编号（不给就取最大编号之后的第一个空编号，后面没有了才用前面的空位；端口也要空着）"}
	optImportTarget    = flagSpec{"target", kindString, "N", "要导入到的新引擎实例；本机 ModAVD 源必须给，目标不是新引擎实例就不会启动源"}
	optNextTranslator  = flagSpec{"next-translator", kindString, "auto|google|digitalis", "ARM64 转译层（冷启动后生效）"}
	optGraphicsBackend = flagSpec{"graphics-backend", kindString, "vulkan|opengl", "图形后端（仅 Linux 新引擎），默认 vulkan；opengl 会加载 KernelSU，允许 adb shell 使用 root。冷启动后生效"}
	optShowWindowFPS   = flagSpec{"show-window-fps", kindString, "on|off", "在窗口里显示 Android 帧率（仅新引擎），默认 off，重新打开窗口后生效"}
	optSmartMemory     = flagSpec{"smart-memory-optimization", kindString, "on|off", "智能优化内存（仅 Windows 新引擎），默认 off，立即生效；减少内存占用，但游戏可能卡顿"}
	optNextInstaller   = flagSpec{"next-installer", kindString, "auto|installerx|stock", "应用安装器：installerx 或安卓自带（stock，auto 也是它），冷启动后生效"}
	optFrameGeneration = flagSpec{"frame-generation", kindString, "off|fsr|xess|dlss", "补帧（测试，仅 Windows 新引擎）：在窗口里补出中间帧，重新打开窗口后生效，默认 off"}
	optFrameMultiplier = flagSpec{"frame-multiplier", kindInt, "N", "补帧倍率（测试）：2 到 6，默认 2；FSR 最多 2，XeSS 最多 4，DLSS 最多 6，实际取决于显卡"}
	optSuperResolution = flagSpec{"super-resolution", kindString, "off|1080p|1440p|2160p", "超分辨率（测试，仅 Windows 新引擎）：把窗口里的画面放大到这个分辨率，重新打开窗口后生效，默认 off"}
	optTitle           = flagSpec{"title", kindString, "T", "显示名称"}
	optMemory          = flagSpec{"memory", kindString, "M", "内存：3072 / 4096 / 5120 / 6144 / 8192 MB，也可写 6G"}
	optCreateEngine    = flagSpec{"engine", kindString, "next", "新建只支持 Android 17 新引擎（Windows）"}
	optCreateEngineOld = flagSpec{"engine", kindString, "classic|next", "引擎：classic 经典（默认），next 新引擎（预览，只支持 Windows）"}
	optEngine          = flagSpec{"engine", kindString, "classic|next", "引擎：status 可看 classic 经典或 next Android 17 新引擎；fetch 只补全 next（只支持 Windows）"}
	optCPU             = flagSpec{"cpu", kindInt, "N", "核数：2 / 4 / 6"}
	optDataGB          = flagSpec{"data-gb", kindString, "auto|N", "数据盘：auto 自动扩盘（默认），或指定大小 16–512 GB"}
	optDataEncryption  = flagSpec{"data-encryption", kindString, "encrypted|none", "新建实例：Windows 新引擎 Android 17 Google Play 默认不加密 /data；写 encrypted 改回加密，none 在其他实例上会报错"}
	optResolution      = flagSpec{"resolution", kindString, "1080|720|WxH", "分辨率：1080（默认）、720 或宽x高，如 1600x900。宽高为 160 到 4096 的偶数，宽度不小于高度"}
	optDPI             = flagSpec{"dpi", kindString, "auto|N", "DPI：auto 跟随分辨率（720p 240、1080p 280，默认），或 160 / 240 / 280 / 320 / 400 / 480"}
	optOrientation     = flagSpec{"orientation", kindString, "landscape|portrait", "方向：landscape 横屏（默认），portrait 竖屏（MAA 等自动化任务要横屏）"}
	optFPS             = flagSpec{"fps", kindInt, "F", "帧率：15、30 或 60，默认 60；别的值落到往下最近的一档（1–14 取 15，高于 60 取 60）"}
	optLanguage        = flagSpec{"language", kindString, "host|preserve|语言", "Windows：host 按宿主界面语言设置一次，preserve 保持安卓语言，或指定 zh-CN、en-US 等语言"}
	optTimeZone        = flagSpec{"timezone", kindString, "host|preserve|IANA", "Windows：只设一次，在新建后第一次开机（set 改了就在下次开机），之后保留安卓里的修改（旧版模拟器每次开机仍会重设）。host 按宿主时区；preserve 管理器不传时区，由模拟器自己判断（Windows 上模拟器认不出宿主时区，安卓会用 GMT）；或指定 Asia/Shanghai、Etc/UTC 等 IANA 时区"}
	optDiagnostics     = flagSpec{"diagnostics", kindString, "on|off", "诊断模式：即时增加日志保留；off 立即删回平常规则"}
	optAppKeepalive    = flagSpec{"app-keepalive", kindString, "on|off", "应用保活：默认 off，第三方应用连续在后台满 60 秒后结束；on 保留后台应用。下次开机生效。"}
	optSound           = flagSpec{"sound", kindString, "always|window|off", "声音：always（或 on）一直开启，window 只在带窗口时开启（无头开机不带声卡，新实例默认），off 不开启；下次开机生效，有声卡时会多占一些 CPU"}
	optDeviceProfile   = flagSpec{"device-profile", kindString, "ID", "新引擎：机型预设 ID"}
	optSoCManufacturer = flagSpec{"soc-manufacturer", kindString, "NAME", "新引擎：SoC 厂商名称"}
	optSoCModel        = flagSpec{"soc-model", kindString, "NAME", "新引擎：SoC 型号"}
	optGLVendor        = flagSpec{"gl-vendor", kindString, "NAME", "新引擎：OpenGL ES 厂商名称"}
	optGLRenderer      = flagSpec{"gl-renderer", kindString, "NAME", "新引擎：OpenGL ES 渲染器名称"}
	optBossKey         = flagSpec{"boss-key", kindString, "组合", "老板键，比如 Ctrl+Alt+Shift+1（Ctrl、Alt、Shift 至少带一个，不收 Win）；none 是不要（只有 Windows）"}
	optShared          = flagSpec{"shared", kindBool, "", "原实例和副本共用只读数据盘，各自保存改动。只支持默认实例目录"}
	optYes             = flagSpec{"yes", kindBool, "", "确认删除（连同游戏数据）"}
	optDiskYes         = flagSpec{"yes", kindBool, "", "实例开着时确认关机：回收并整理会先关机，做完按原来的方式开回来"}
	optLegacyYes       = flagSpec{"yes", kindBool, "", "确认删除 0.51 预览版留下的 Android 17 调试版镜像和商店组件"}
	optWindow          = flagSpec{"window", kindBool, "", "带窗口开机（默认无头）；新引擎的窗口由窗口程序提供，运行中的无头新引擎实例会直接接上窗口；经典引擎的实例已经无头运行时报错，不接管"}
	optHeadless        = flagSpec{"headless", kindBool, "", "无头开机（不带 --window 时本来就是无头）；实例已经带窗口运行时报错，不接管（关窗口就是安全关机，要无头请先 stop）"}
	optTimeout         = flagSpec{"timeout", kindInt, "秒", "最多等 Android 开机多少秒（默认 300；到点只是不再等，模拟器不会被结束）"}
	optCreateTimeout   = flagSpec{"timeout", kindInt, "秒", "新建后的初始化最多做多少秒（默认 1200；到点先正常关机，记为新建失败）"}
	optResume          = flagSpec{"resume", kindInt, "N", "重做编号 N 的新建初始化（上次失败或被打断的，它开的模拟器还开着就先正常关机；其他选项不用）"}
	optCount           = flagSpec{"count", kindInt, "N", "一次新建 N 台（1–9），按空闲编号的顺序一台做完再建下一台；不能和 --index、--resume 一起用"}
	optForce           = flagSpec{"force", kindBool, "", "跳过 Android 正常关机：先 sync，再直接结束"}
	optCancelCreate    = flagSpec{"cancel-create", kindBool, "", "允许打断新建中的初始化，之后用 create --resume N 重做"}
	optAll             = flagSpec{"all", kindBool, "", "同时关掉所有在运行的实例"}
	optShellTO         = flagSpec{"timeout", kindInt, "秒", "命令最多执行多少秒（不给用默认值）"}
	optCheckMB         = flagSpec{"memory", kindString, "M", "不再起作用，留着兼容以前的调用（开机前不查内存）"}
	optNoBridge        = flagSpec{"no-bridge", kindBool, "", "不装 arm64 执行桥，以后开机也不装（默认 modavd / 管理器开机时自动装上）"}
	optKeepStock       = flagSpec{"stock-installer", kindBool, "", "用安卓自带的应用安装器，不带 InstallerX；以后可用 set --next-installer 更换"}
	optAutoMAS         = flagSpec{"automas-version", kindString, "V", "调用方 AUTO-MAS 的版本（新版要求更高的 AUTO-MAS 时不装）"}
	optAfterPID        = flagSpec{"after-pid", kindInt, "PID", "管理器用：先等这个进程退出（最多 60 秒）再装，只和 install 一起用"}
	optReopen          = flagSpec{"reopen", kindString, "程序", "管理器用：装完（成不成都）保存本次交接结果，再启动这个程序（完整路径），只和 install 一起用"}
	optReopenArg       = flagSpec{"reopen-arg", kindStrings, "参数", "管理器用：启动 --reopen 的程序时带的参数，按顺序，可以给多次"}
	optHandoffID       = flagSpec{"handoff-id", kindString, "ID", "管理器用：本次交接的关联 ID，只和 --reopen 一起用；不给就生成"}
	optUpdateSource    = flagSpec{"source", kindString, "github|mirrorchyan", "这次用的更新源，盖过「设置」里的，不保存；recover 不用"}
	optUpdateChannel   = flagSpec{"channel", kindString, "stable|beta", "这次用的更新通道：stable 只有正式版，beta 还有预览版；盖过「设置」里的，不保存；recover 不用"}
	optCDKDPAPI        = flagSpec{"cdk-dpapi", kindString, "BASE64",
		"这次用的 Mirror 酱 CDK，不保存：调用方用 Windows DPAPI（CryptProtectData，不带 entropy）加密 UTF-8 的 CDK 后的 base64；" +
			"空串（或只有空白）表示这次不用 CDK；只在 Windows 上可用，recover 不用"}
	optBootNoBridge = flagSpec{"no-bridge", kindBool, "",
		"这次开机不自动装执行桥（实例有执行桥的开机标记、桥还没装时默认会装）"}
	optLaunch = flagSpec{"launch", kindString, "包名[/Activity]",
		"开机并做完开机后的设置以后，打开这个应用并等它到前台（最多 30 秒）；实例已经在运行就直接打开"}
	optGameWait      = flagSpec{"wait", kindBool, "", "和 --window、--launch 一起用：等到游戏退出、实例关机或重启，按 Ctrl+C 可停止观察"}
	optAcceptLicense = flagSpec{"accept-license", kindBool, "",
		"不询问，视为已同意《Android 软件开发套件许可协议》或所选补帧组件的厂商许可协议（仍会取回并显示全文，取不到就退出）。使用 --json 时必须给"}
	optFetchKSU      = flagSpec{"kernelsu", kindBool, "", "单独从正式发布下载并校验经典引擎（Android 14 API 34）KernelSU 组件（仅 Windows，不能与其他 fetch 选项一起使用）"}
	optFetchFrameGen = flagSpec{"frame-generation", kindString, "fsr|xess|dlss", "单独从厂商的官方发布下载并校验补帧组件（测试，仅 Windows 新引擎，除 --accept-license 外不能与其他 fetch 选项一起使用）"}
	optKeepDownloads = flagSpec{"keep-downloads", kindBool, "", "装好后保留 downloads 里的 zip（默认装好即删，省 1.5 GB）"}
	optFetchStore    = flagSpec{"play-store", kindBool, "",
		playStoreFetchHelp()}
	optMirror    = flagSpec{"mirror", kindString, "ID", "只用一个内置镜像：googledownloads_cn / tencent / google"}
	optMirrorURL = flagSpec{"mirror-url", kindStrings, "URL",
		"自建或测试用：用这个目录地址代替内置的三个镜像，可写多次或用逗号隔开，按顺序试；给了就不看 --mirror"}
	optConnectTO = flagSpec{"connect-timeout", kindInt, "秒",
		"等服务器回应（连接、TLS 握手、返回响应头）的上限，1–600，默认 20，超时换下一个镜像"}
	optStallTO = flagSpec{"stall-timeout", kindInt, "秒",
		"下载或取清单时，连续这么久一个字节都没收到就算卡住，1–600，默认 30，超时换下一个镜像"}
	optManifestTO    = flagSpec{"manifest-timeout", kindInt, "秒", "取许可协议清单（repository2-3.xml）整体的上限，1–1800，默认 40"}
	optTestFreeSpace = flagSpec{"test-free-space-mb", kindInt, "MB", "仅测试用：假装磁盘只剩这么多 MB，用来演示「空间不够」的提示"}
	optNoClipboard   = flagSpec{"no-clipboard", kindBool, "", "不复制到剪贴板"}
	optInstance      = flagSpec{"instance", kindStrings, "N", "只收选中实例的数据；可重复指定，默认收集全部实例"}
	optOutDir        = flagSpec{"out-dir", kindString, "目录", "问题包输出目录（默认桌面）"}
	optStageDir      = flagSpec{"stage-dir", kindString, "目录", "暂存目录的父目录（默认系统临时目录）"}
	optKeepStage     = flagSpec{"keep-stage", kindBool, "", "保留暂存目录"}
	optNoExplorer    = flagSpec{"no-explorer", kindBool, "", "不打开文件管理器（Windows 资源管理器或 macOS Finder）"}
	optBugReport     = flagSpec{"bugreport", kindBool, "",
		"再附一份完整的系统报告：对每台运行中的实例跑 bugreport。很慢（每台最多 5 分钟）、文件大（几十 MB）、不需要 root（仅 Windows）"}
)

// fetchFlags are the options only components fetch takes.
var fetchFlags = []flagSpec{optAcceptLicense, optKeepDownloads, optFetchStore, optFetchKSU, optFetchFrameGen, optMirror, optMirrorURL, optConnectTO,
	optStallTO, optManifestTO, optTestFreeSpace, optEngine}

var commands []*command

// The table is built in init: help's run function refers to it.
func init() {
	componentDetailsNext := "status（默认）查看组件，和 check 里的组件一样。fetch 只补全 adb 和 Android 17 Google Play 系统镜像（约 2.2 GB）；安卓 14 镜像和商店组件已不再提供下载：" +
		"先从镜像取《Android 软件开发套件许可协议》全文并显示，输入 y 同意才继续，否则什么也不下；" +
		"再依次试 googledownloads.cn、腾讯云镜像、dl.google.com，下载缺少的 adb 和所选镜像（中断了再运行会接着下），" +
		"校验后装进 sdk\\。已经齐全的跳过；不完整的旧目录改名为 <目录>.incomplete-<时间> 留着，不删。" +
		"已有经典实例仍可使用已经准备好的商店组件，并可导入已持有的文件。fetch --kernelsu 必须单独使用（不能与其他 fetch 选项一起使用），仅下载经典引擎（Windows x86_64 Android 14 API 34）的 KernelSU 组件；Android 17 新引擎的 KernelSU 随 ModAVD 整包提供，不通过该命令下载。" +
		"fetch --frame-generation 也单独使用，从 AMD、Intel 或 NVIDIA 的官方发布下载补帧（测试）要用的文件，逐个核对 SHA-256；下载前先显示厂商的许可协议，输入 y 同意才继续。" +
		"import-playstore 用自己的文件补全经典商店，不下载、不问许可协议：给 Google 官方的 Google Play 版镜像压缩包（x86_64-34_r14.zip，名字不限，" +
		"按 Google 仓库清单核对大小和 SHA-1），或者那五个文件本身（名字不限，逐个核对大小和 SHA-256；给文件夹就取里面同名的几个）；" +
		"认不出或对不上的一律拒收，什么也不改；只读你的文件，不动它们。" +
		"status 列出这五个文件在不在、从哪来（download / import），不把它算进必需组件。" +
		"status 带 --engine next 时列出新引擎自己的启动器、qemu、emulator-check.exe、自编标记、API 37 Google Play 镜像和 KernelSU。" +
		"不带参数时默认查看组件；source 查看或修改记住的下载源（auto、googledownloads_cn、tencent、google）。" +
		"--json 时必须给 --accept-license（仅普通 Google 组件 fetch）。仅 Windows 和 Apple Silicon macOS（cgo 构建）支持组件下载，Linux 返回 unsupported。" +
		"退出码：没同意许可协议是 2（license_declined），路径有中文、空间不够、不是 ModAVD 的文件夹是 4，" +
		"正在补全是 5，下不成是 9（components_unavailable），下载或解压后没通过校验、导入的文件被拒收也是 9（components_rejected，" +
		"--json 的 error.details.reason 是 unknown_file、mismatch 或 incomplete）。"
	componentDetails := "status（默认）查看组件，和 check 里的组件一样。fetch 补全缺少的组件：" +
		"先从镜像取《Android 软件开发套件许可协议》全文并显示，输入 y 同意才继续，否则什么也不下；" +
		"再依次试 googledownloads.cn、腾讯云镜像、dl.google.com，下载缺少的 adb 和系统镜像（约 1.5 GB，中断了再运行会接着下），" +
		"校验后装进 sdk\\。已经齐全的跳过；不完整的旧目录改名为 <目录>.incomplete-<时间> 留着，不删。" +
		"--play-store 再补全可选的 Google Play 商店（playstore <i> install 要用；已经有了就跳过）：KernelSU 随整包提供。经典引擎下载 Android 14 Google Play 版系统镜像，" +
		"从里面的 system.img 只取出商店、Play 服务、GSF、合作伙伴设置和商店的证书这五个文件，核对 SHA-256 后放进 sdk\\playstore，" +
		"解出的镜像和下载的压缩包随即删掉，只留这五个文件。" +
		"import-playstore 用自己的文件补全经典商店，不下载、不问许可协议：给 Google 官方的 Google Play 版镜像压缩包（x86_64-34_r14.zip，名字不限，" +
		"按 Google 仓库清单核对大小和 SHA-1），或者那五个文件本身（名字不限，逐个核对大小和 SHA-256；给文件夹就取里面同名的几个）；" +
		"认不出或对不上的一律拒收，什么也不改；只读你的文件，不动它们。" +
		"status 列出这五个文件在不在、从哪来（download / import），不把它算进必需组件。" +
		"status 带 --engine next（预览功能）时列出新引擎自己的启动器、qemu、emulator-check.exe、自编标记、API 37 Google Play 镜像和 KernelSU。" +
		"不带参数时默认查看组件；source 查看或修改记住的下载源（auto、googledownloads_cn、tencent、google）。" +
		"--json 时必须给 --accept-license（仅 fetch）。只有 Windows 有组件清单，darwin、linux 返回 unsupported。" +
		"退出码：没同意许可协议是 2（license_declined），路径有中文、空间不够、不是 ModAVD 的文件夹是 4，" +
		"正在补全是 5，下不成是 9（components_unavailable），下载或解压后没通过校验、导入的文件被拒收也是 9（components_rejected，" +
		"--json 的 error.details.reason 是 unknown_file、mismatch 或 incomplete）。"
	var macDetails string
	if engine.Next.Runtime().Process == engine.DarwinNextProcess {
		optHeadless.help = "无头启动（默认）"
		macDetails = "status（默认）检查 Next、SDK 工具、adb 和 Android 17 Google Play arm64-v8a 镜像。fetch 按 Google 许可协议补齐 adb 和镜像（约 2.2 GB），不下载引擎。" +
			"source 查看或修改记住的下载源（auto、googledownloads_cn、tencent、google）；--mirror 或 --mirror-url 可覆盖本次选择。" +
			"--json 时必须给 --accept-license（仅 fetch），表示已同意待下载组件的全部许可协议。" +
			"退出码：未同意许可是 2（license_declined），未就绪或预检失败是 4，SDK 使用中或正在补全是 5，下载不可用或校验失败是 9。"
	}
	createEngineDetails := ""
	createDefaults := "不给的选项用默认值：内存 6 GB、6 核、数据盘自动扩盘、60 帧、1080p（1920×1080 / DPI 280）。经典引擎的内存和核数只能取列出的档位，不会自动凑整。"
	createSetup := "做完开机设置、宿主输入法、首次初始化和 arm64 执行桥（只对内置名单里的游戏生效，"
	createShutdown := "其余应用照旧；--no-bridge 不装，以后也不装），再先 sync 后正常关机，一般要几分钟，进度逐步打印（「新建中 35%」，按做完的步骤算）；"
	createStore := "新建的实例不带 Google Play 商店，要的话建好后用 playstore <i> install 补全。"
	playStoreFiles := "components fetch --play-store（下载）或 components import-playstore（用自己的文件）；没有就报 not_ready"
	createEngineFlag := optCreateEngineOld
	optMemory.help = "内存：3072 / 4096 / 5120 / 6144 / 8192 MB，也可写 6G"
	createMemory, createCPU, createFPS, createNoBridge := optMemory, optCPU, optFPS, optNoBridge
	createArgs := "[--index N | --count N] [--title T] [--memory 6G] [--cpu N] [--data-gb auto|N] [--data-encryption none] [--fps F] [--resolution 1080|720|WxH] [--dpi auto|N] [--orientation landscape|portrait] [--language host|preserve|语言] [--timezone host|preserve|IANA] [--no-bridge] [--timeout 1200] | --resume N"
	componentsArgs := "[status]"
	nextSpec, nextOK := engine.For(engine.Next)
	if nextOK {
		// The new engine runs on this host: its option is part of the help (the
		// preview mechanism only hides engines still marked PreviewOnly).
		createArgs = strings.Replace(createArgs, "[--no-bridge]", "[--engine next]", 1)
		createEngineDetails = "新建只支持 Android 17 新引擎；不指定 --engine 时就是它。已有的 Android 14 实例照常能用，但不能再新建。"
		createDefaults = "不给的选项用默认值：内存 6 GB、6 核、数据盘自动扩盘、60 帧、1080p（1920×1080 / DPI 280）。"
		createSetup = "做完开机设置、宿主输入法和首次初始化，"
		createShutdown = "再先 sync 后正常关机，一般要几分钟，进度逐步打印（「新建中 35%」，按做完的步骤算）；"
		createStore = "新建的 Android 17 实例自带 Google Play 商店。"
		createMemory.help = "内存：1024–8192 MB，也可写 6G"
		cpu := engine.NextCPURange(nextSpec.Process)
		createCPU.help = fmt.Sprintf("核数：%d–%d 之间的整数", cpu.Min, cpu.Max)
		createFPS.help = "帧率：15 / 30 / 60 / 75 / 90 / 100 / 120 / 144 / 165 / 180 / 200 / 240 / 280 / 300 / 360 / 480 / 500 Hz；默认 60，不会自动取整"
		// Keep parsing the previously accepted option for AUTO-MAS and other scripts.
		createNoBridge.help = "兼容旧脚本；新建 Android 17 实例时没有作用"
		playStoreFiles = "components import-playstore（用自己的文件）；不再提供下载，没有就报 not_ready"
		createEngineFlag = optCreateEngine
		componentDetails = componentDetailsNext
		optMemory.help = "内存：经典引擎 3072 / 4096 / 5120 / 6144 / 8192 MB，新引擎 1024–8192 MB，也可写 6G"
		optCPU.help = fmt.Sprintf("核数：经典引擎 2 / 4 / 6，新引擎 %d–%d 之间的整数", cpu.Min, cpu.Max)
		optFPS.help = "帧率：经典引擎按 15 / 30 / 60 取档，新引擎可选 15 / 30 / 60 / 75 / 90 / 100 / 120 / 144 / 165 / 180 / 200 / 240 / 280 / 300 / 360 / 480 / 500 Hz；默认 60，实际帧率取决于应用和设备"
		componentsArgs = "[status [--engine classic|next]] | source [auto|googledownloads_cn|tencent|google] | fetch [--engine next] [--accept-license] [--mirror ID] [--mirror-url URL] [--keep-downloads] | fetch --kernelsu | fetch --frame-generation fsr|xess|dlss [--accept-license] | import-playstore <文件或文件夹>… | import-ksu <文件或文件夹>… [--lkm-sha256 SHA256] | prune-legacy [--yes]"
	}
	nextOnly := engine.NextOnlyHost()
	if nextOnly {
		createSetup = "做完开机设置和首次初始化，"
		createEngineDetails = avd.NextOnlyAdvice() + "。"
		createEngineFlag.help = avd.NextOnlyAdvice()
		optMemory.help, optCPU.help, optFPS.help = createMemory.help, createCPU.help, createFPS.help
	}
	createFlags := []flagSpec{optIndex, optCount, optTitle, createMemory, createCPU, optDataGB, optDataEncryption, createFPS, optResolution, optDPI, optOrientation, optLanguage, optTimeZone}
	if !nextOnly {
		createFlags = append(createFlags, createNoBridge, optKeepStock)
	}
	cloneArgs, cloneFlags := "<i> [--title T] [--shared]", []flagSpec{optTitle, optShared}
	if nextOK && nextSpec.Features.StorageDir {
		createArgs = strings.Replace(createArgs, "[--title T]", "[--title T] [--storage-dir DIR]", 1)
		flag := flagSpec{"storage-dir", kindString, "DIR", "实例存放目录，填写整包外已有本地文件夹的绝对路径，每台实例使用单独的子目录"}
		createFlags = append(createFlags, flag)
		cloneArgs += " [--storage-dir DIR]"
		cloneFlags = append(cloneFlags, flag)
	}
	createFlags = append(createFlags, createEngineFlag, optCreateTimeout, optResume)
	componentFlags := slices.Clone(fetchFlags)
	if nextOnly {
		// No --yes here: without it prune-legacy only lists, and these hosts have no such files of ours to delete.
		componentFlags[slices.IndexFunc(componentFlags, func(f flagSpec) bool { return f.name == optEngine.name })] = createEngineFlag
	} else {
		componentFlags = append(componentFlags, optLegacyYes)
	}
	componentFlags = append(componentFlags, flagSpec{name: "lkm-sha256", kind: kindString, arg: "SHA256", help: "显式信任自编 KernelSU 模块的 SHA-256"})
	componentSummary := "查看或补全 Google 组件（adb 和系统镜像，可选的 Google Play 商店和 KernelSU）"
	componentActions := "status、source、fetch、prune-legacy、import-playstore 或 import-ksu"
	if macDetails != "" {
		componentDetails = macDetails
		componentsArgs = macComponentsHelp(componentFlags)
		componentSummary = "查看或补全 adb 和 Android 17 Google Play 系统镜像"
		componentActions = "status、source 或 fetch"
	}
	if !root.CurrentPlatform().Capabilities().ComponentsFetch {
		componentActions = "status"
	}
	commands = []*command{
		{
			name: "list", summary: "列出全部实例和状态",
			details: "每台实例的编号、名称、状态、adb 地址、内存、核数、帧率。只对在运行的实例查一次是否开机完成。",
			run:     runList, human: humanOf(formatList),
		},
		{
			name: "info", args: "<i>", summary: "一台实例的详细信息",
			details:  "状态、端口、序列号、截图共享内存、配置、首次初始化、渲染器、路径。",
			posNames: []string{"实例编号"}, minPos: 1, maxPos: 1,
			run: runInfo, human: humanOf(formatInfo),
		},
		{name: "device-options", args: "<i>", summary: "查看实例可用的设备机型预设", posNames: []string{"实例编号"}, minPos: 1, maxPos: 1, run: runDeviceOptions, human: humanOf(formatDeviceOptions),
			available: hasDeviceProfiles},
		{
			name: "layer-fps", args: "<i>", summary: "测量前台图层实际呈现的帧率",
			details:  "在运行中的实例上采样约 3 秒。请保持一个全屏 SurfaceView。图层呈现帧率无法反映游戏逻辑的更新次数。",
			posNames: []string{"实例编号"}, minPos: 1, maxPos: 1,
			run: runLayerFPS, human: humanOf(formatLayerFPS),
		},
		{
			name: "status", args: "<i>", summary: "一台实例的状态",
			details: "status：offline 已关机 / starting 开机中 / online 运行中 / creating 新建中 / create_failed 新建失败；" +
				"running 是 qemu 进程在不在，booted 是 Android 开完没有（新建中这两个可能是 true，以 status 为准）；" +
				"busy 是另一个 modavd 正在开机（starting）或关机（stopping）它，它自己在关（关了窗口、安卓里关机）也报 stopping；新建中 creation_progress 是做完的百分比（0–100，按做完的步骤算）。" +
				"online 是安卓开完、并且这次开机后的设置也做完了；中间这段 status 仍是 starting，setup_step 是在做哪一步，setup_progress 是做完的百分比（0–100，按做完的步骤算）。" +
				"最多等到开机设置开始后 60 秒，到点就报 online（setup_unfinished 是还在做的那一步）；没有 modavd 在做设置的实例（别的工具拉起的，或做设置的那次启动被取消、被结束了），安卓开完就是 online。" +
				"脚本和工具等 status 是 online 再操作，或者直接用 start（它返回就是准备好了）。" +
				"adb_unavailable 是 true 表示安卓在运行、但 adb 连不上：画面照常显示，管理器的放大预览里仍可触摸，要靠 adb 的操作会失败。",
			posNames: []string{"实例编号"}, minPos: 1, maxPos: 1,
			run: runStatus, human: humanOf(formatStatus),
		},
		{
			name: "create", args: createArgs,
			summary: "新建一台实例，后台开机做完初始化后关机",
			details: createEngineDetails + createDefaults + dataDiskHelp +
				"建好文件后在后台无头开机一次，" + createSetup + createShutdown +
				"之后第一次开机和平常一样快。" + createStore +
				"这期间实例的状态是 creating（status、list 里 creation_progress 是百分比），不能开机、修改或删除；失败（或被打断）是 create_failed，" +
				"用 create --resume N 重做初始化，或者 delete N --yes 删掉。" +
				"--count N 一次建 N 台：先取 N 个空闲编号（不够就一台不建），再按编号一台一台建，其余选项每台一样，" +
				"给了 --title 时名称后面加序号（「T 1」「T 2」…）；每台开建前查实例所在盘的剩余空间，低于开机所需就停下，剩下的不建。" +
				"一台失败不影响后面的；结果分 results 和 failed，有失败时退出码是第一个失败的退出码。",
			flags: createFlags,
			final: true,
			run:   runCreate, human: humanCreate, exit: exitBatch,
			options: map[string]func(hostCaps) bool{"data-encryption": func(h hostCaps) bool { return h.plainData },
				"language": hasRegional, "timezone": hasRegional},
		},
		{
			name: "set", args: "<i> [--title T] [--memory M] [--cpu N] [--fps F] [--resolution 1080|720|WxH] [--dpi auto|N] [--orientation landscape|portrait] [--data-gb auto|N] [--language host|preserve|语言] [--timezone host|preserve|IANA] [--diagnostics on|off] [--sound always|window|off] [--app-keepalive on|off] [--next-translator auto|google|digitalis] [--next-installer auto|installerx|stock] [--graphics-backend vulkan|opengl] [--show-window-fps on|off] [--smart-memory-optimization on|off] [--frame-generation off|fsr|xess|dlss] [--frame-multiplier N] [--super-resolution off|1080p|1440p|2160p] [--boss-key 组合|none] [--device-profile ID] [--soc-manufacturer NAME] [--soc-model NAME] [--gl-vendor NAME] [--gl-renderer NAME]",
			summary: "修改实例设置、诊断模式和老板键",
			details: "至少给一个选项。诊断模式和老板键立即生效；其它改动下次开机生效。诊断模式最多多用约 4 GiB 磁盘和 48 MiB 客体内存，日志可能含账号信息，只存本机；关闭立即删回平常保留规则。" +
				dataDiskHelp + "数据盘只能改大，游戏数据不动：下次开机时模拟器（0.36 起）扩大磁盘镜像，开机后再在线扩大文件系统。" +
				"--sound 设这台的声音，下次开机起生效：always（老的 on 也是它）一直开启，带窗口和无头都有声音；window 只在带窗口时开启，无头开机（AUTO-MAS、脚本）不带声卡，新实例默认是它；off 不开启。有声卡时会多占一些 CPU。" +
				"--boss-key 是这台的老板键：管理器开着时（窗口关了、留在托盘也算），按一下藏起这台带窗口运行的模拟器窗口，再按一下叫回来；" +
				"几台设成同一个键就一起藏、一起显示。没设过时编号 0–9 默认 Ctrl+Alt+Shift+编号，超过 9 没有；none 是不要。立即生效，只有 Windows。" +
				"--next-installer（仅 Windows 新引擎）选这台打开 APK 用的应用安装器：installerx 装上 InstallerX-Revived（需要 KernelSU，下次冷启动时安装，会多重启一次；" +
				"已经装了就更新到整包里的版本），stock 卸载它并换回安卓自带的，InstallerX 自己的设置会一起删掉；auto 目前和 stock 一样。新建的实例默认带 InstallerX。" +
				"--frame-generation 和 --super-resolution 是测试功能，只改变窗口里看到的画面，不提高安卓里的帧率，对挂机脚本没有用。补帧要先用 components fetch --frame-generation 下载组件。",
			flags:    []flagSpec{optTitle, optMemory, optCPU, optFPS, optResolution, optDPI, optOrientation, optDataGB, optLanguage, optTimeZone, optDiagnostics, optSound, optAppKeepalive, optNextTranslator, optNextInstaller, optGraphicsBackend, optShowWindowFPS, optSmartMemory, optFrameGeneration, optFrameMultiplier, optSuperResolution, optBossKey, optDeviceProfile, optSoCManufacturer, optSoCModel, optGLVendor, optGLRenderer},
			posNames: []string{"实例编号"}, minPos: 1, maxPos: 1,
			final: true,
			run:   runSet, human: humanOf(formatUpdate),
			options: map[string]func(hostCaps) bool{
				"data-gb":  func(h hostCaps) bool { return h.next.Disk.Grow },
				"language": hasRegional, "timezone": hasRegional,
				"diagnostics":               func(h hostCaps) bool { return h.next.Diagnostics },
				"app-keepalive":             func(h hostCaps) bool { return h.next.AppKeepalive },
				"next-translator":           hasDeviceProfiles,                               // set in the guest the same way
				"next-installer":            func(h hostCaps) bool { return h.next.AppRoot }, // the manager's own KernelSU setup, too
				"graphics-backend":          func(h hostCaps) bool { return h.next.GraphicsBackends != nil },
				"show-window-fps":           func(h hostCaps) bool { return h.next.WindowFPS },
				"smart-memory-optimization": func(h hostCaps) bool { return h.next.SmartMemoryOptimization },
				"frame-generation":          hasFrameGeneration, "frame-multiplier": hasFrameGeneration, "super-resolution": hasFrameGeneration,
				"boss-key":       func(h hostCaps) bool { return h.info.ArrangeWindowsSupported }, // needs the same window calls
				"device-profile": hasDeviceProfiles, "soc-manufacturer": hasDeviceProfiles, "soc-model": hasDeviceProfiles,
				"gl-vendor": hasDeviceProfiles, "gl-renderer": hasDeviceProfiles},
		},
		{
			name: "regional", args: "<i>", summary: "查看实例语言和时区（Windows）",
			details:  "分别显示管理器设置、宿主值和安卓当前值。关机或读不到客体时，当前值留空。语言和时区都只设一次：新建后第一次开机，或 set 改过后的下次开机，之后由安卓自己管。",
			posNames: []string{"实例编号"}, minPos: 1, maxPos: 1,
			run: runRegional, human: humanOf(formatRegional), available: hasRegional,
		},
		proxyCommand(),
		{name: "game-sources", summary: "列出本机 MuMu、雷电实例；用 --target 指定新引擎实例时，还列出本机的经典 ModAVD 实例", flags: []flagSpec{optImportTarget}, run: runGameImport, human: humanGameImport, available: hasGameImport},
		{name: "game-apps", args: "<mumu|ldplayer|modavd> <source>", summary: "按需启动源实例并列出第三方应用", minPos: 2, maxPos: 2, flags: []flagSpec{optImportTarget}, run: runGameImport, human: humanGameImport, available: hasGameImport},
		{name: "game-files", args: "<mumu|ldplayer|modavd> <source> <package> [path]", summary: "查看游戏公开数据目录中的文件", minPos: 3, maxPos: 4, flags: []flagSpec{optImportTarget}, run: runGameImport, human: humanGameImport, available: hasGameImport},
		{name: "import-game", args: "<mumu|ldplayer|modavd> <source> <target> <package> [--data PATH] [--overwrite]", summary: "从源模拟器或本机经典实例导入 APK、OBB 和资源", minPos: 4, maxPos: 4, flags: []flagSpec{{"data", kindStrings, "PATH", "Android/data/包名 下要复制的资源路径，可重复指定（ModAVD 源会搬整个目录，不适用）"}, {"overwrite", kindBool, "", "更新已安装的游戏并覆盖导入范围内的同名资源"}}, final: true, partial: true, run: runGameImport, human: humanGameImport, available: hasGameImport},
		{
			name: "delete", args: "<i> [<j> …] --yes", summary: "删除已关机的实例（连同游戏数据）",
			details: "删掉 avd\\mas_<i>.avd（含数据盘）、mas_<i>.ini 和 mas-avd.json 里的记录。实例在运行或正在开关机时拒绝。" +
				"给几个编号就依次删几台：在运行或正在开关机的跳过，一台没删成不影响别的；" +
				"结果分 results 和 failed，有失败时退出码是第一个失败的退出码。",
			flags:    []flagSpec{optYes},
			posNames: []string{"实例编号"}, minPos: 1, maxPos: -1,
			final: true,
			run:   runDelete, human: humanDelete, exit: exitBatch,
		},
		{
			name: "forget-storage", args: "<i> --yes", summary: "外部存放位置不可用时，移除实例的本地登记（Windows）",
			details:  "只移除整包中的登记，不删除外部目录或游戏数据。如果磁盘只是暂时断开，请先恢复原路径。移除后，恢复原路径也不会自动找回实例。",
			flags:    []flagSpec{{"yes", kindBool, "", "确认移除这台实例的本地登记"}},
			posNames: []string{"实例编号"}, minPos: 1, maxPos: 1,
			final: true,
			run:   runForgetStorage, human: humanOf(formatForgetStorage),
			available: func(h hostCaps) bool { return h.next.StorageDir },
		},
		{
			name: "clone", args: cloneArgs, summary: "把一台已关机的实例复制成一台新实例（连同游戏、登录状态和设置）",
			details: "新实例用最大编号之后的第一个空编号（后面没有了才用前面的空位；所以有自己的端口和 adb 序列号），其余设置照源实例：内存、核数、帧率、分辨率、声音、语言、时区、数据盘方式等；" +
				"--title 给新实例起名，不给就叫它的实例名。默认完整复制。加 --shared 时，源实例和副本都使用 avd/.modavd-shared 里的只读数据盘，各自保存修改。游戏更新需分别下载。请一起备份整个 avd 目录（含隐藏文件）和 mas-avd.json。使用 disk <i> detach 可恢复独立数据盘。" +
				"源实例在运行或正在开关机时拒绝（busy）。复制失败或按 Ctrl+C 取消时，复制到一半的新实例会删掉。" +
				"两台的安卓设备标识（Android ID、GSF ID）一样，同时开着登同一个游戏账号可能被顶掉。",
			flags:    cloneFlags,
			posNames: []string{"实例编号"}, minPos: 1, maxPos: 1,
			final: true,
			run:   runClone, human: humanOf(formatClone),
			available: func(h hostCaps) bool { return h.next.Clone },
		},
		instanceExportCommand(),
		instanceImportCommand(),
		{
			name: "start", args: "<i> [--window | --headless] [--timeout 300] [--no-bridge] [--launch 包名[/Activity]] [--wait]", summary: "开机，等 Android 开完并做好开机后的设置",
			details: "默认无头启动，--window 带窗口（新引擎的窗口由窗口程序提供）。运行中不能换成无头：实例已经在运行（或正被另一次 start 开着）时，" +
				"带了 --headless 而它带窗口运行，就报错（busy），不接管也不重启，要换先 stop 再 start；带 --window 而它是无头运行的，经典引擎报错，新引擎直接接上窗口程序；" +
				"两个都不带就照它现在的方式接管。第一次开机还会做首次初始化。" +
				"按 Ctrl+C 或 --timeout 到点都只是不再等：模拟器不会被结束，会接着开机。" +
				"之后再运行一次 start 会接管它，把这次开机还没做完的设置补完（包括首次初始化和客体库补丁）。" +
				"实例已经在运行、设置也都做完时，只重做每次开机都做的设置。" +
				"返回前确认 /sdcard 能写进文件（一般这时早已就绪，不多花时间；最多再等 60 秒，到点只警告）。" +
				"经典实例还没有 arm64 执行桥时，设置做完后自动装上（中间关机再开机一两次）；--no-bridge 这次不装，" +
				"用 bridge uninstall 卸过或新建时带 --no-bridge 的实例不装，接管已经在运行的实例时也不装。" +
				"--launch 包名[/Activity] 在上面都做完以后打开这个应用（桌面快捷方式、脚本里「开机并直接进游戏」用）：" +
				"只给包名就打开它的桌面启动入口，给了 Activity（.Main 或完整类名）就直接打开那个；打开后等它到前台，最多 30 秒；只给了包名而它本来就是前台时不再发 am start，直接算成功。" +
				"包名和 Activity 开机前先检查，格式不对（只许字母、数字、下划线和点）就报错、不开机。" +
				"没装这个应用不算开机失败：实例照常开着，结果的 app 里 ok 是 false、code 是 app_not_installed，退出码 3；" +
				"打不开（没有启动入口、am start 报错）是 app_launch_failed，退出码 7；30 秒没到前台是 timeout，退出码 6。" +
				"--json 的 data.app 是 {package, component, ok, state, seconds, code, message, advice}，state 只在 ok 时有：launched（这个应用的进程原本不在，这次冷启动）、resumed（进程在后台，这次切回前台）、already-running（只给了包名而它本来就是前台，没有发 am start）；读不出进程在不在按 launched 算。",
			flags:    []flagSpec{optWindow, optHeadless, optTimeout, optBootNoBridge, optLaunch, optGameWait},
			posNames: []string{"实例编号"}, minPos: 1, maxPos: 1,
			final: true,
			run:   runStart, human: humanOf(formatStart), exit: exitStart,
			options: map[string]func(hostCaps) bool{"window": hostCaps.window, "no-bridge": hasClassicBridge,
				"wait": func(h hostCaps) bool { return h.games() }},
		},
		{
			name: "play", args: "<i> <包名[/Activity]> [--timeout 300] [--wait]", summary: "start --window --launch 的别名",
			details:  "和 modavd start <i> --window --launch <包名[/Activity]> 是同一个操作，参数、JSON 结果和退出码都一样，已有脚本不用改。支持 Linux x64 和 Apple Silicon macOS，说明见 modavd help start。",
			flags:    []flagSpec{optTimeout, {"wait", kindBool, "", "等到游戏退出、实例关机或重启，按 Ctrl+C 可停止观察"}},
			posNames: []string{"实例编号", "包名[/Activity]"}, minPos: 2, maxPos: 2,
			final: true, run: runStart, human: humanOf(formatStart), exit: exitStart,
			alias: true,
		},
		{
			name: "launch", args: "<i> <包名[/Activity]>", summary: "在已开机的实例上打开一个应用，绝不开机",
			details:  "和 start --launch 打开应用的那一步一样（查装没装、找桌面启动入口、等它到前台，最多 30 秒），但只在已经运行的实例上做，绝不开机、不做开机后的设置：实例没有在运行报 unsupported（退出码 4），正在开机、做开机后的设置或正在关机报 busy（退出码 5）。只给包名就打开它的桌面启动入口，给了 包名/Activity（.Main 或完整类名）就直接打开那个；只给包名而它本来就是前台时不再发 am start。包名和 Activity 先检查，格式不对（只许字母、数字、下划线和点）报 invalid_argument，不碰实例。没装这个应用是 app_not_installed，退出码 3；打不开（没有启动入口、am start 报错）是 app_launch_failed，退出码 7；30 秒没到前台是 timeout，退出码 6；这些时信封里的 ok 仍是 true。--json 的 data 是 {instance, app}，app 是 {package, component, ok, state, seconds, code, message, advice}，state 同 start --launch：launched（进程原本不在，冷启动）、resumed（进程在后台，切回前台）、already-running（只给了包名而它本来就是前台，没有发 am start）；读不出进程在不在按 launched 算。",
			posNames: []string{"实例编号", "包名[/Activity]"}, minPos: 2, maxPos: 2,
			final: true,
			run:   runLaunch, human: humanOf(formatLaunch), exit: exitStart,
		},
		{
			name: "stop", args: "<i> [--force] [--cancel-create] | stop --all [--force]", summary: "关机",
			details: "先让 Android 正常关机，不成再 sync 后结束 qemu；--force 跳过正常关机，先 sync 再结束。" +
				"新建中的实例默认报 busy，--force 也不例外；确实要打断请加 --cancel-create，之后用 create --resume N 重做。" +
				"--all 同时关掉所有运行中或新建中的实例（包括两次开机之间），被打断的结果标记 interrupted_create: true；" +
				"结果分 results 和 failed，有失败时退出码是第一个失败的退出码。",
			flags:    []flagSpec{optForce, optAll, optCancelCreate},
			posNames: []string{"实例编号"}, minPos: 0, maxPos: 1,
			final: true,
			run:   runStop, human: humanStop, exit: exitStop,
			options: map[string]func(hostCaps) bool{"force": func(h hostCaps) bool { return h.next.ForceStop }},
		},
		{
			name: "check", args: "[--memory M]", summary: "开机前的电脑检查",
			details: "路径、组件、模拟器版本、硬件加速、Vulkan、磁盘。没通过也返回 0：看 ready（--json）或结论那一行。" +
				"不查内存：页面文件会补上物理内存的不足，真分不到内存时 start 报 insufficient_memory（退出码 10）。",
			flags: []flagSpec{optCheckMB},
			run:   runCheck, human: humanOf(formatCheck),
		},
		{
			name: "usage", summary: "查看根目录的存储用量和磁盘剩余空间",
			details: "按实际占用统计实例、组件、缓存和日志。跳过符号链接和重解析点，读不到的项目不计入合计。--json 的大小单位为字节，free_bytes 为 null 表示剩余空间未知。",
			run:     runUsage, human: humanOf(formatUsage),
		},
		{
			name: "report-config", args: "[--no-clipboard]", summary: "复制电脑配置和实例里装的游戏",
			details: "电脑、模拟器、硬件加速和开着的实例里装的游戏，显示出来并复制到剪贴板（--no-clipboard 不复制）。" +
				"只读：只在实例开着、它的 adb server 已经在监听时按 adb 主机协议去问，不起 adb server、不调用外部 adb 程序、不碰 5037；" +
				"不带用户名、电脑名和完整路径。支持 Windows、Linux x64 和 Apple Silicon macOS；Linux 上复制需要 wl-copy 或 xclip。",
			flags: []flagSpec{optNoClipboard}, final: true,
			run: runReportConfig, human: humanReportConfig, available: hasReports,
		},
		{
			name: "collect-info", args: "[--instance N]… [--out-dir 目录] [--stage-dir 目录] [--keep-stage] [--no-explorer] [--bugreport]",
			summary: "收集问题信息，打成 zip",
			details: "打成「ModAVD-问题信息-<时间>.zip」，默认放桌面，再在文件管理器中选中它（Windows 资源管理器或 macOS Finder；Linux 只打开所在文件夹；--no-explorer 不打开）。" +
				"--stage-dir 是暂存目录的父目录（默认系统临时目录），--keep-stage 保留暂存目录。每一节单独收，出错写进 summary.txt 接着收下一节。" +
				"Windows 上运行中的实例还会带上系统记录的应用崩溃和无响应（dropbox，普通 shell 权限，不需要 root）；" +
				"--bugreport 仅支持 Windows，再让每台运行中的实例生成一份完整系统报告（很慢，每台最多 5 分钟；文件几十 MB；不需要 root）。" +
				"Linux x64 和 Apple Silicon macOS 收集硬件、系统、硬件加速和显卡情况、组件版本、白名单配置和经过脱敏的模拟器日志，不收截图、系统转储或其他应用日志。" +
				"只读：不收磁盘镜像，不收 AUTO-MAS 的配置和账号数据，不起 adb server、不碰 5037。支持 Windows、Linux x64 和 Apple Silicon macOS。",
			flags: []flagSpec{optOutDir, optStageDir, optKeepStage, optNoExplorer, optInstance, optBugReport}, final: true,
			run: runCollectInfo, human: humanCollectInfo, available: hasReports,
		},
		{
			name: "components", args: componentsArgs,
			summary:  componentSummary,
			details:  componentDetails,
			flags:    componentFlags,
			posNames: []string{componentActions, "下载源或要导入的文件"}, maxPos: -1,
			final: true,
			run:   runComponents, human: formatComponents,
			options: componentOptions,
		},
		{
			name: "window", args: windowArgs(), summary: "显示、隐藏或关闭实例的窗口",
			details:  "只对带窗口的实例有效；无头开机的实例没有窗口。新引擎的窗口属于窗口程序：运行中还没有窗口时，show 会先把它起起来（已经有就不重复起）。藏起来以后照旧渲染、照旧能截图，任务栏上没有它的按钮；也可以用老板键（set --boss-key）藏起、叫回。detach 关闭新引擎实例的窗口，实例不关机，继续无头运行，要窗口时再 show；经典引擎不支持。",
			posNames: []string{"实例编号", windowActions()}, minPos: 2, maxPos: 2,
			final: true,
			run:   runWindow, human: humanOf(formatWindow),
			available: func(h hostCaps) bool { return h.next.WindowShow },
		},
		{
			name: "bridge", args: "<i> install|uninstall|verify|restore|keep-current|recover-installer|keep-stock-installer", summary: "装、卸、检查 arm64 执行桥，恢复应用安装器",
			details: "新引擎的 Google Play 实例默认不用桥。整包带有新引擎双库且启用 KernelSU 时，关机后用 install 启用、uninstall 停用，核对后再关机。verify 只读核对运行中的实例，restore 恢复原厂转译入口并开机。以下仅适用于经典引擎：用 modavd 或管理器开机时会自动装上，一般不用手动跑。调用包里的 tools\\modavd-bridge.ps1：" +
				"install 需要时关机再开机，装上；已经装了的只在载荷有变时更新。uninstall 卸掉桥、开机标记和装桥时加的 asg，" +
				"并记下以后开机不再自动装（退回更早的版本之前要先卸）；再 install 就恢复。" +
				"实例原来关着的，做完再关掉；开着的，中间冷启动后照原来的方式开回来（带窗口或无头）。" +
				"verify：只读核对，实例要开着。restore：关机后恢复更新前的执行桥。keep-current：备份失效时保留当前覆盖层。两者都会带窗口开机，核对成功后清除恢复记录和临时备份。recover-installer：原地恢复运行中的实例，或在待恢复实例关机后备份旧覆盖层，再从原版系统恢复。",
			posNames: []string{"实例编号", "install、uninstall、verify、restore、keep-current、recover-installer 或 keep-stock-installer"}, minPos: 2, maxPos: 2,
			final: true,
			run:   runBridge, human: humanOf(formatBridge), exit: exitBridge,
			available: hasClassicBridge,
		},
		{
			name: "playstore", args: "<i> install|uninstall|status|gsfid", summary: "装、卸、查看 Google Play 商店，取 GSF ID",
			details: "新建的新引擎实例自带商店，status 在关机时也返回 built-in，不支持 install 和 uninstall。经典引擎从 Android 14 Google Play 镜像取文件，先运行 " +
				playStoreFiles + "（details.reason 为 playstore_files_missing）。" +
				"经典引擎需要执行桥和五个文件。经典实例上，install 放入商店和 Google 签名的 Play 服务、GSF、合作伙伴设置，" +
				"藏起镜像自带的同名占位应用，再冷启动一次生效；uninstall 去掉 Google Play 装的更新、删掉这些文件，冷启动后恢复占位应用。" +
				"实例原来关着的，做完再关掉（没做成也关掉）；开着的，冷启动后照原来的方式开回来（带窗口或无头）。" +
				"install 中途失败时撤回这次放进去的文件；撤不干净的记为只装了一部分（list 的 play_store_partial），用 uninstall 移除或再 install 补全。" +
				"移植的商店要在开机时查询 status。gsfid：取这台实例的 GSF ID（十进制和十六进制，--json 是 decimal、hex），" +
				"设备未经 Play 保护机制认证时到 " + emu.PlayStoreUncertifiedURL + " 登记；实例要开着，还没有 ID 时报 not_ready（details.reason 为 no_gsf_id），开着网等一两分钟再试。" +
				"经典实例没有执行桥的报 not_ready（details.reason 为 no_bridge）。装了商店的实例不能卸执行桥，要先卸商店。",
			posNames: []string{"实例编号", "install、uninstall、status 或 gsfid"}, minPos: 2, maxPos: 2,
			final: true,
			run:   runPlayStore, human: humanPlayStore, exit: exitPlayStore,
		},
		{
			name: "ksu", args: "<i> install|uninstall [--purge --yes]|status|modules|module install <zip>… [--no-reboot]|module remove <id> [--no-reboot]",
			summary: "装、卸、查看 KernelSU，一键导入或移除模块（如 ReZygisk、LSPosed）",
			details: "KernelSU 的五个文件（kernelsu.ko、ksuinit、ksud、KernelSU.apk、meta-overlayfs.zip）要先用 components import-ksu 导入到根目录的 sdk\\kernelsu。" +
				"install 会为该实例单独生成带 ksuinit 和 kernelsu.ko 的 ramdisk（不改全局系统镜像），冷启动装入 ksud、KernelSU Manager 和 meta-overlayfs，再冷启动一次使其生效。" +
				"uninstall 移除实例的 KernelSU ramdisk 恢复原版启动（加 --purge --yes 清理受管理的 KernelSU 数据和管理器应用）。" +
				"module install 支持一次导入多个 .zip 模块（如 ReZygisk 与 Vector/LSPosed），自动按依赖顺序刷入并冷启动一次生效；加 --no-reboot 可暂不重启。" +
				"已知问题：启用以后系统调用会变慢，这台实例的性能会比不启用时低一些（ModAVD/ModAVD#311）。",
			flags: []flagSpec{
				{name: "yes", kind: kindBool, help: "确认清理 KernelSU 客体数据"},
				{name: "purge", kind: kindBool, help: "uninstall 时同时清理受管理的 KernelSU 数据和 KernelSU Manager"},
				{name: "no-reboot", kind: kindBool, help: "module install / remove 后暂不冷启动实例"},
			},
			posNames: []string{"实例编号", "install、uninstall、status、modules 或 module"}, minPos: 2, maxPos: -1,
			final: true,
			run:   runKernelSU, human: humanKernelSU, exit: exitKernelSU,
			available: hasClassicKernelSU,
		},
		{
			name: "app-root", args: "<i> on|off|auto|status", summary: "允许给应用 root（新引擎）",
			details:  "默认关闭，auto 目前等于 off。on 安装随包的 KernelSU 管理应用，由你选择授权。拿到 root 的应用能读写整台实例的数据，部分游戏可能查到 KernelSU 应用。off 卸载管理应用、清除授权并重启。关机时修改，下次开机生效。",
			posNames: []string{"实例编号", "on、off、auto 或 status"}, minPos: 2, maxPos: 2, final: true,
			run: runAppRoot, human: humanOf(formatAppRoot),
			available: func(h hostCaps) bool { return h.next.AppRoot },
		},
		{
			name: "gles32", args: "<i> on|off|status", summary: "实验功能：让实例报告 GLES 3.2（只改报的版本）",
			details: "实验功能。有的游戏在清单里要求 GLES 3.2，Play 商店按实例报的版本把 ModAVD（报 3.1）判成不兼容。" +
				"on 把 ro.opengles.version 报成 196610（3.2），让商店放行；实际渲染仍是 3.1，走 Vulkan 的游戏能用，" +
				"真要 GLES 3.2 渲染的应用会装得上、打不开。默认关，按实例开。" +
				"做法是在执行桥带来的可写系统镜像覆盖层里改 /vendor/build.prop，所以实例要有执行桥；" +
				"没有的报 not_ready（details.reason 为 gles32_no_bridge）。改完会冷启动一次才生效，再核对实例报的版本，对不上就报错。" +
				"实例原来关着的，做完再关掉（没做成也关掉）；开着的，冷启动后照原来的方式开回来（带窗口或无头）。" +
				"status：只读，实例要开着，on、off、pending-on、pending-off 四种（后两种是还没冷启动）。" +
				"开着的实例不能卸执行桥，要先 off。装了 Google Play 商店的实例，商店会记着旧的设备信息：" +
				"到 设置 → 应用 → Google Play 商店 → 存储，清除数据（账号不会退出）。list / info 里的 gles32 是开关的记录。",
			posNames: []string{"实例编号", "on、off 或 status"}, minPos: 2, maxPos: 2,
			final: true,
			run:   runGLES32, human: humanOf(formatGLES32), exit: exitGLES32,
			available: func(h hostCaps) bool { return h.classic.GLES32 },
		},
		{
			name: "disk", args: "<i> trim|info|compact|reclaim|share|shared|verify-shared|detach [--yes]", summary: "经典和新引擎均可查看数据盘占用、开机后触发回收、关机后整理，或一次回收并整理",
			details: "关机后，share 为已有实例按内容合并数据盘或补建哈希索引，shared 查看占用，verify-shared 校验已建索引和底盘（尚无索引时先建立校验基准），detach 恢复独立盘。合并或恢复时可能需要一整份数据盘的临时空间。请一起备份整个 avd 目录（含隐藏文件）和 mas-avd.json。共享期间暂停自动扩容，扩容、整理、回收或导出前请先用 detach 解除共享。" +
				"trim：在客体的数据盘（/data）上触发一次回收（FITRIM，经 vold 空闲维护），" +
				"让模拟器释放已删除文件在数据盘镜像里占着的空间。实例要开着并已开机完成；" +
				"命令成功只表示已触发，不等待客体回收完成，也不确认回收成功。" +
				"模拟器版本太旧、数据盘不支持回收时返回不支持（退出码 4），不会白跑。" +
				"info：报数据盘的逻辑大小、在宿主上实际占的空间，以及（实例关机时）已分配的大小和估计能回收多少；" +
				"实例开着时已分配和可回收的数要关机后才有。共享盘不估算可回收空间。info 只读，不改任何东西。" +
				"compact：关机状态下把数据盘覆盖层重写一遍、丢掉已释放的簇、把文件缩小；" +
				"转换后先校验（check + compare）再原子替换，原盘在替换成功前不动；实例有快照时拒绝。" +
				"reclaim：删了游戏以后一次做完整套，不用自己开机回收再关机整理：" +
				"实例关着就先后台无头开机（做完正常的开机后设置），回收并等客体回收做完，正常关机，再整理，保持关机；" +
				"实例开着时要加 --yes 才关机，做完（整理没做成也是）按原来的方式（带窗口或无头）开回来。" +
				"引擎不支持回收时直接报不支持，不开机；等回收最多 5 分钟，到点照常整理，结果里标回收没确认完成。" +
				"开机没有 root 时（新引擎 Play 实例关了 KernelSU）做不了回收：关着的只整理，开着的不回收、关机整理后再开回来，结果里写明没回收。",
			flags:    []flagSpec{optDiskYes},
			posNames: []string{"实例编号", "trim、info、compact、reclaim、share、shared、verify-shared 或 detach"}, minPos: 2, maxPos: 2,
			final: true,
			run:   runDisk, human: formatDiskHuman,
			available: func(h hostCaps) bool { return h.next.Disk.Info },
			options:   map[string]func(hostCaps) bool{"yes": func(h hostCaps) bool { return h.next.Disk.Compact }},
		},
		{
			name: "install", args: "<i> <apk> [--new-package 包名]", summary: "在已开机的实例上安装 APK，默认允许覆盖更新",
			details:  "最多等 900 秒（游戏安装包有 1–3 GB）。",
			flags:    []flagSpec{{"new-package", kindString, "包名", "仅当 APK 包名完全匹配且实例中尚未安装该应用时才安装"}},
			posNames: []string{"实例编号", "APK 路径"}, minPos: 2, maxPos: 2,
			final: true,
			run:   runInstall, human: humanOf(formatInstall),
		},
		{
			name: "shell", args: "<i> [--timeout 秒] <命令...>", summary: "在实例里执行一条 shell 命令",
			details: "走私有 adb server，输出 stdout 和 stderr。不带 --json 时退出码就是命令的退出码。" +
				"modavd 的选项要写在命令前面；命令本身以 - 开头时先写 --。",
			flags:    []flagSpec{optShellTO},
			posNames: []string{"实例编号"}, minPos: 1, maxPos: 1,
			passthrough: true, restName: "要执行的命令",
			run: runShell, human: humanOf(formatShell), exit: exitShell,
		},
		{
			name: "adb", args: "<i> [--] <adb 参数...>", summary: "对实例执行 adb（私有 adb server）",
			details:  "相当于 adb -P <私有端口> -s <序列号> <adb 参数>：stdin、stdout、stderr 和退出码都是 adb 的，不输出 JSON。",
			posNames: []string{"实例编号"}, minPos: 1, maxPos: 1,
			passthrough: true, restName: "adb 参数", raw: true,
			run: runAdb,
		},
		{
			name: "servers", summary: "确保私有 adb server 和脚本用的 adb server 在运行",
			details: "没在运行就以脱离方式起好，再报告两个端口的状态。",
			run:     runServers, human: humanOf(formatServers),
		},
		{
			name: "version", summary: "modavd 的版本和协议版本",
			details: "不需要根目录。protocol 是 --json 输出、退出码和 MCP 工具的版本，字段改了含义或去掉时才加一。",
			final:   true,
			run:     runVersion, human: humanOf(formatVersion),
		},
		{
			name: "update", args: "[status|check|prepare|install|recover] [--source github|mirrorchyan] [--channel stable|beta] [--cdk-dpapi BASE64] [--automas-version V] [--package ZIP --sha256 HEX] [--after-pid PID --reopen 程序 [--reopen-arg 参数]... [--handoff-id ID]]",
			summary: "更新这个根目录的 ModAVD 包（模拟器、组件、脚本和管理器）",
			details: "按管理器「设置」里选的更新源（GitHub 或 Mirror 酱，Mirror 酱下载要填 CDK）；" +
				"更新通道按这个根目录的设置：正式版，或者连预览版（X.Y.Z-beta.K）一起；切回正式版不会降级。--channel 只管这一次，由别的程序调用又没给时用正式通道。" +
				"调用方有自己的设置时用 --source 和 --cdk-dpapi 传这一次的，只盖过「设置」、不保存，status 里的 source、cdk_set 是这次生效的。" +
				"--cdk-dpapi 是用 Windows DPAPI 加密好的 CDK 的 base64，解不开或格式不对是 invalid_argument，CDK 不进日志和输出。" +
				"不自动联网，只做给出的那一步：" +
				"status（默认）只看本地；check 查最新版本（同时问 Mirror 酱和 GitHub，以 Mirror 酱为准；--source github 只问 GitHub）；prepare 下载、按清单核对、暂存好，实例开着也行；" +
				"install 需要时先 prepare，再换上 sdk\\emulator 和包里的其他文件，要先关掉所有实例和管理器（包括托盘里的），这个根目录开着的 MCP 服务由它自己关掉；" +
				"recover 补完或退回上次没做完的换上。和 AUTO-MAS 用同一个 .update 目录，能接着对方没做完的做。" +
				"--automas-version 是调用方 AUTO-MAS 的版本，新版要求更高的 AUTO-MAS 时不装。" +
				"--after-pid、--reopen、--reopen-arg、--handoff-id 是管理器「设置」里点「更新」时用的：管理器下载核对好、关掉实例后启动这条命令并退出，" +
				"命令等它退出再换上新版，然后重新打开管理器。" +
				"macOS 可用 --package ZIP --sha256 HEX 准备或安装本地完整签名包；摘要需从可信来源独立取得。" +
				"--json 时每个进度在 stderr 的日志行里多一个 progress 对象（checking、extracting、verifying、installing 开始时各一行，percent 为 -1；" +
				"downloading 第一行就带真实进度，之后约 2 秒一行，下完那行一定有）：" +
				`{"stage":"checking|downloading|extracting|verifying|installing","percent":-1 或 0–100,"done_bytes":N,"total_bytes":N}。` +
				"查不了是退出码 9（update_unavailable），下载没通过核对也是 9（update_rejected），有程序在用是 5。",
			posNames: []string{"status、check、prepare、install 或 recover"}, maxPos: 1,
			flags: []flagSpec{optUpdateSource, optUpdateChannel, optCDKDPAPI, optAutoMAS,
				{name: "package", kind: kindString, arg: "ZIP", help: "macOS 本地完整更新包"},
				{name: "sha256", kind: kindString, arg: "HEX", help: "本地更新包的独立可信 SHA-256"},
				optAfterPID, optReopen, optReopenArg, optHandoffID}, final: true,
			run: runUpdate, human: humanOf(formatUpdateStatus),
			available: func(h hostCaps) bool { return h.info.Capabilities.Update },
			options: map[string]func(hostCaps) bool{"source": installsPackage, "cdk-dpapi": installsPackage, "automas-version": installsPackage,
				"package": installsPackage, "sha256": installsPackage, "after-pid": installsPackage, "reopen": installsPackage,
				"reopen-arg": installsPackage, "handoff-id": installsPackage},
		},
		{
			name: "mcp", summary: "在 stdin / stdout 上提供 MCP 服务",
			details: "给 AI 助手用。根目录启动时找一次，没找到时每次调用工具再找；日志只写 stderr。",
			raw:     true,
			run:     runMCP,
		},
		keymapCommand,
		helpCommand(),
	}
}

var helpCmd = &command{
	name: "help", args: "[命令]", summary: "显示帮助",
	details:  "modavd help <命令> 显示一个命令的说明和选项。",
	posNames: []string{"命令"}, minPos: 0, maxPos: 1,
	final: true,
	run:   runHelp, human: humanOf(formatHelp),
}

func helpCommand() *command { return helpCmd }

// removedCommands are commands that went away, with what to run instead: an old caller is told that, not 未知命令.
var removedCommands = map[string]string{
	"restart": "0.3.0 起没有重启：先 modavd stop <i>，再 modavd start <i>（要窗口加 --window）",
}

// removedError is the error of removed command name, nil when name was never removed.
func removedError(name string) error {
	instead, ok := removedCommands[name]
	if !ok {
		return nil
	}
	return errs.Newf(errs.Usage, "modavd %s 已经去掉了", name).WithAdvice(instead)
}

func findCommand(name string) *command {
	for _, c := range commands {
		if c.name == name {
			return c
		}
	}
	return nil
}

// humanOf adapts a typed formatter to command.human.
func humanOf[T any](f func(io.Writer, *T)) func(io.Writer, any) {
	return func(w io.Writer, data any) {
		if v, ok := data.(*T); ok && v != nil {
			f(w, v)
		}
	}
}

// ---- results defined by the CLI ----------------------------------------------------------------------------------

// StatusResult is the `status` subset of emu.InstanceInfo (same JSON names and engine-specific fields).
type StatusResult struct {
	Index   int        `json:"index"`
	Name    string     `json:"name"`
	Status  emu.Status `json:"status"`
	Running bool       `json:"running"`
	Booted  bool       `json:"booted"`
	// AdbUnavailable: emu.InstanceInfo.AdbUnavailable
	AdbUnavailable bool   `json:"adb_unavailable,omitempty"`
	Window         bool   `json:"window"` // emu.InstanceInfo.Window
	Busy           string `json:"busy"`
	PID            int    `json:"pid"`
	Creation       string `json:"creation"`
	CreationError  string `json:"creation_error"`
	CreationLog    string `json:"creation_log"`
	// CreationProgress: 0–100 while status is creating (emu.InstanceInfo.CreationProgress)
	CreationProgress int `json:"creation_progress"`
	// SetupStep, SetupProgress, SetupUnfinished: emu.InstanceInfo's, the after-boot setup behind starting / online
	SetupStep       string `json:"setup_step"`
	SetupProgress   int    `json:"setup_progress"`
	SetupUnfinished string `json:"setup_unfinished"`
	// Where to reach the instance, in its root's port plan (mas-avd.json portBase): take these rather than counting
	// from 20000 (ModAVD/ModAVD#75).
	Serial     string    `json:"serial"`
	AdbAddress string    `json:"adb_address"`
	Ports      emu.Ports `json:"ports"`
	// DataSpace: emu.InstanceInfo.DataSpace (the data disk on the host, /data's free space after the last boot)
	DataSpace   emu.DataSpace      `json:"data_space"`
	DataGrowth  *emu.DataGrowth    `json:"data_growth,omitempty"`
	NextAppRoot *emu.AppRootStatus `json:"next_app_root,omitempty"`
}

// ErrorInfo is an error in JSON: the envelope's "error" and each stop --all failure.
type ErrorInfo struct {
	Code    string            `json:"code"`
	Message string            `json:"message"`
	Advice  string            `json:"advice,omitempty"`
	Output  string            `json:"output,omitempty"`
	Details map[string]string `json:"details,omitempty"` // errs.DetailsOf: boot_diag_dir ...
}

func errorInfo(err error) ErrorInfo {
	e := errs.As(err)
	msg := e.Message
	if msg == "" {
		msg = e.Code
	}
	return ErrorInfo{Code: e.Code, Message: msg, Advice: e.Advice, Details: errs.DetailsOf(e), Output: errs.OutputOf(err)}
}

// StopFailure is one instance stop --all could not stop.
type StopFailure struct {
	Index int       `json:"index"`
	Error ErrorInfo `json:"error"`
}

// StopAllResult is `stop --all`: both lists sorted by index, never null.
type StopAllResult struct {
	Results []emu.StopResult `json:"results"`
	Failed  []StopFailure    `json:"failed"`
}

type VersionResult struct {
	Version  string `json:"version"`
	Protocol int    `json:"protocol"`
	Go       string `json:"go"`
}

type HelpEntry struct {
	Name    string       `json:"name"`
	Usage   string       `json:"usage"`
	Summary string       `json:"summary"`
	Details string       `json:"details"`
	Options []HelpOption `json:"options"` // never null
}

type HelpOption struct {
	Flag string `json:"flag"` // "--timeout 秒"
	Help string `json:"help"`
}

type HelpResult struct {
	Usage    string      `json:"usage"`
	Commands []HelpEntry `json:"commands"`
	// all: the overview (global flags, exit codes) is printed too; false for `help <command>`.
	all bool
}

// ComponentsStatusResult is `components status`: check's component list (emu.ComponentStatus, every field present).
type ComponentsStatusResult struct {
	Root       string                `json:"root"`
	Components []emu.ComponentStatus `json:"components"`
	// PlayStore is the optional Google Play Store's five files (not one of Components: never counted as missing).
	PlayStore components.PlayStoreStatus `json:"play_store"`
	// KernelSU is the optional KernelSU component's five files (not one of Components: never counted as missing).
	KernelSU components.KernelSUStatus `json:"kernelsu"`
	// FrameGen: the runtimes of the frame generation test (never counted as missing). Absent where the window program
	// does not have it, so the status of such a root is unchanged.
	FrameGen *components.FrameGenStatus `json:"frame_generation,omitempty"`
	// Next is the new engine's own state, only for --engine next. Absent
	// otherwise, so a plain status (the classic list) is unchanged.
	Next *NextEngineStatus `json:"next,omitempty"`
	// SystemImage: both system images and which of them is installed, only where Android 17 may stand in for
	// Android 14 and Android 14 is not installed (the same field as check's). Absent otherwise.
	SystemImage *emu.SystemImageInfo `json:"system_image,omitempty"`
}

// NextEngineStatus is components status of the new engine itself: the files its
// directory is made of (launcher, qemu, acceleration probe) and its self-built
// marker with the reason a state is not OK.
type NextEngineStatus struct {
	Dir    string             `json:"dir"`
	Files  []NextEngineFile   `json:"files"`
	Marker EngineMarkerStatus `json:"marker"`
}

// NextEngineFile is one of the new engine's programs, relative to its directory.
type NextEngineFile struct {
	Name    string `json:"name"`
	Present bool   `json:"present"`
}

// EngineMarkerStatus is the new engine's self-built marker as components
// status shows it.
type EngineMarkerStatus struct {
	State   string `json:"state"`
	OK      bool   `json:"ok"`
	Problem string `json:"problem"`
}

// ComponentsSourceResult is `components source`: the saved per-user choice.
// Source is auto, one of the built-in mirror IDs, or custom when URLs are set.
type ComponentsSourceResult struct {
	Source     string   `json:"source"`
	Mirror     string   `json:"mirror"`
	MirrorURLs []string `json:"mirror_urls"`
	Configured bool     `json:"configured"`
}

// ---- request building (pure, tested directly) --------------------------------------------------------------------

func buildCreateRequest(inv *invocation) (emu.CreateRequest, error) {
	req := emu.CreateRequest{StorageDir: inv.strOpt("storage-dir"), Title: inv.strOpt("title"), Engine: engine.DefaultForHost(), LogToInstance: true}
	var err error
	req.Language, req.TimeZone, err = regionalOptions(inv)
	if err != nil {
		return req, err
	}
	if inv.isSet("index") {
		i, err := parseIndex(inv.strOpt("index"))
		if err != nil {
			return req, err
		}
		req.Index = &i
	}
	if inv.isSet("memory") {
		mb, err := memoryOpt(inv.strOpt("memory"))
		if err != nil {
			return req, err
		}
		req.MemoryMB = &mb
	}
	req.CPU = intPtrOpt(inv, "cpu")
	// auto and not given are the same: 自动扩盘
	gb, _, err := dataGBOpt(inv)
	if err != nil {
		return req, err
	}
	req.DataPartitionGB = gb
	if inv.isSet("data-encryption") {
		v := strings.ToLower(strings.TrimSpace(inv.strOpt("data-encryption")))
		// "encrypted" stays as written: an explicit choice, unlike an empty value (= not given)
		if v != avd.DataEncryptionNone && v != avd.DataEncryptionEncrypted && v != "" {
			return req, errs.Newf(errs.InvalidArgument, "--data-encryption 只能写 encrypted 或 %q", avd.DataEncryptionNone)
		}
		req.DataEncryption = &v
	}
	req.FPS = intPtrOpt(inv, "fps")
	req.Resolution, req.Size, err = resolutionOpt(inv)
	if err != nil {
		return req, err
	}
	if req.DPI, err = dpiOpt(inv); err != nil {
		return req, err
	}
	req.Orientation = strPtrOpt(inv, "orientation")
	if inv.isSet("engine") && inv.strOpt("engine") != "" { // --engine "" is as good as omitted
		k, ok := engine.Parse(inv.strOpt("engine"))
		if !ok {
			return req, errs.Newf(errs.InvalidArgument, "未知引擎 %q（只能是 classic 或 next）", inv.strOpt("engine"))
		}
		req.Engine = k
	}
	req.NoBridge = inv.boolOpt("no-bridge")
	req.StockInstaller = inv.boolOpt("stock-installer")
	if inv.isSet("timeout") {
		n := inv.intOpt("timeout")
		if n <= 0 {
			return req, errs.New(errs.InvalidArgument, "timeout 必须是正整数")
		}
		req.Timeout = time.Duration(n) * time.Second
	}
	if inv.isSet("resume") {
		for _, o := range []string{"index", "title", "storage-dir", "memory", "cpu", "data-gb", "data-encryption", "fps", "resolution", "dpi", "orientation", "language", "timezone", "no-bridge", "engine"} {
			if inv.isSet(o) {
				return req, errs.Newf(errs.Usage, "--resume 只重做初始化，不能再给 --%s", o)
			}
		}
		i := inv.intOpt("resume")
		if !root.ValidIndex(i) {
			return req, errs.Newf(errs.InvalidArgument, "实例编号 %d 不可用（只能是 0–9，5 除外）", i)
		}
		req.Index = &i
		req.Resume = true
		req.Engine = "" // not an engine choice: the instance already has one
		return req, nil
	}
	if _, err := avd.NewInstanceSpec(req.Engine); err != nil {
		return req, err
	}
	return req, nil
}

func buildUpdateRequest(inv *invocation) (emu.UpdateRequest, error) {
	var req emu.UpdateRequest
	var err error
	req.Language, req.TimeZone, err = regionalOptions(inv)
	if err != nil {
		return req, err
	}
	if inv.isSet("title") {
		t := inv.strOpt("title")
		req.Title = &t
	}
	if inv.isSet("memory") {
		mb, err := memoryOpt(inv.strOpt("memory"))
		if err != nil {
			return req, err
		}
		req.MemoryMB = &mb
	}
	req.CPU = intPtrOpt(inv, "cpu")
	req.FPS = intPtrOpt(inv, "fps")
	req.Resolution, req.Size, err = resolutionOpt(inv)
	if err != nil {
		return req, err
	}
	if req.DPI, err = dpiOpt(inv); err != nil {
		return req, err
	}
	req.Orientation = strPtrOpt(inv, "orientation")
	req.NextTranslator = strPtrOpt(inv, "next-translator")
	if req.NextTranslator != nil && !instsettings.ValidNextTranslator(*req.NextTranslator) {
		return req, errs.New(errs.InvalidArgument, "转译层只能是 auto、google 或 digitalis")
	}
	if inv.isSet("graphics-backend") {
		value := strings.ToLower(inv.strOpt("graphics-backend"))
		if value != engine.GraphicsVulkan && value != engine.GraphicsOpenGL {
			return req, errs.New(errs.InvalidArgument, "图形后端只能是 vulkan 或 opengl")
		}
		req.GraphicsBackend = &value
	}
	req.NextInstaller = strPtrOpt(inv, "next-installer")
	if req.NextInstaller != nil && !instsettings.ValidNextInstaller(*req.NextInstaller) {
		return req, errs.New(errs.InvalidArgument, "应用安装器只能是 auto、installerx 或 stock")
	}
	req.FrameGeneration = framegen.Change{Backend: strPtrOpt(inv, "frame-generation"), Multiplier: intPtrOpt(inv, "frame-multiplier"), Upscale: strPtrOpt(inv, "super-resolution")}
	if err := req.FrameGeneration.Validate(); err != nil {
		return req, err
	}
	gb, auto, err := dataGBOpt(inv)
	if err != nil {
		return req, err
	}
	req.DataPartitionGB, req.DataDiskAuto = gb, auto
	for _, o := range []struct {
		name string
		to   **bool
	}{{"diagnostics", &req.Diagnostics}, {"app-keepalive", &req.AppKeepalive}, {"show-window-fps", &req.ShowWindowFPS},
		{"smart-memory-optimization", &req.SmartMemoryOptimization}} {
		if !inv.isSet(o.name) {
			continue
		}
		value := strings.ToLower(inv.strOpt(o.name))
		if value != "on" && value != "off" {
			return req, errs.Newf(errs.InvalidArgument, "--%s 只能是 on 或 off", o.name)
		}
		on := value == "on"
		*o.to = &on
	}
	if inv.isSet("sound") {
		mode, ok := avd.ParseSoundMode(inv.strOpt("sound"))
		if !ok {
			return req, errs.New(errs.InvalidArgument, "--sound 只能是 always（或 on）、window 或 off")
		}
		req.Sound = &mode
	}
	if inv.isSet("device-profile") {
		value := inv.strOpt("device-profile")
		req.DeviceProfile = &value
	}
	if inv.isSet("soc-manufacturer") {
		value := inv.strOpt("soc-manufacturer")
		req.SoCManufacturer = &value
	}
	if inv.isSet("soc-model") {
		value := inv.strOpt("soc-model")
		req.SoCModel = &value
	}
	if inv.isSet("gl-vendor") {
		value := inv.strOpt("gl-vendor")
		req.GLVendor = &value
	}
	if inv.isSet("gl-renderer") {
		value := inv.strOpt("gl-renderer")
		req.GLRenderer = &value
	}
	if inv.isSet("boss-key") {
		k := inv.strOpt("boss-key")
		req.BossKey = &k
	}
	if req.Title == nil && req.MemoryMB == nil && req.CPU == nil && req.FPS == nil && req.Resolution == nil && req.Size == nil && req.DPI == nil && req.Orientation == nil && req.DataPartitionGB == nil &&
		!req.DataDiskAuto && req.Diagnostics == nil && req.Sound == nil && req.AppKeepalive == nil && req.BossKey == nil && req.NextTranslator == nil && req.NextInstaller == nil && req.GraphicsBackend == nil && req.ShowWindowFPS == nil && req.SmartMemoryOptimization == nil && !req.FrameGeneration.Any() && req.DeviceProfile == nil && !req.DeviceNames.Changed() && req.Language == nil && req.TimeZone == nil {
		return req, errs.New(errs.Usage, "没有要改的内容：至少给 --title、--memory、--cpu、--fps、--resolution、--dpi、--orientation、--data-gb、--language、--timezone、--diagnostics、--sound、--app-keepalive、--next-translator、--next-installer、--graphics-backend、--show-window-fps、--smart-memory-optimization、--frame-generation、--frame-multiplier、--super-resolution、--boss-key、--device-profile、--soc-manufacturer、--soc-model、--gl-vendor、--gl-renderer 中的一个").
			WithAdvice(findCommand("set").usageAdvice())
	}
	return req, nil
}

func regionalOptions(inv *invocation) (language, zone *string, err error) {
	if inv.isSet("language") {
		var value string
		value, err = regional.Language(inv.strOpt("language"))
		if err != nil {
			return
		}
		language = &value
	}
	if inv.isSet("timezone") {
		var value string
		value, err = regional.TimeZone(inv.strOpt("timezone"))
		if err != nil {
			return
		}
		zone = &value
	}
	return
}

func buildStartOptions(inv *invocation) (emu.StartOptions, error) {
	opt := emu.StartOptions{Window: inv.boolOpt("window"), Headless: inv.boolOpt("headless"), NoBridge: inv.boolOpt("no-bridge")}
	if opt.Window && opt.Headless {
		return opt, errs.New(errs.Usage, "--window 和 --headless 只能给一个").WithAdvice(findCommand("start").usageAdvice())
	}
	if inv.isSet("timeout") {
		s := inv.intOpt("timeout")
		if s <= 0 {
			return opt, errs.Newf(errs.InvalidArgument, "--timeout 要给大于 0 的秒数，收到 %d", s)
		}
		opt.Timeout = time.Duration(s) * time.Second
	}
	launch := inv.strOpt("launch")
	play := inv.cmd != nil && inv.cmd.name == "play"
	opt.WaitGame = inv.boolOpt("wait")
	if play {
		opt.Window, opt.Game = true, true
		launch = inv.pos[1]
	}
	if play || inv.isSet("launch") {
		t, err := emu.ParseAppTarget(launch)
		if err != nil {
			return opt, err
		}
		opt.Launch = &t
	}
	if !play {
		if opt.WaitGame && (!opt.Window || opt.Launch == nil) {
			return opt, errs.New(errs.Usage, "--wait 需要同时指定 --window 和 --launch").WithAdvice(findCommand("start").usageAdvice())
		}
		if opt.Window && opt.Launch != nil {
			opt.Game = gameSessionsSupported()
			if opt.WaitGame && !opt.Game {
				return opt, errs.New(errs.Unsupported, "当前环境不支持带窗口启动游戏")
			}
		}
	}
	return opt, nil
}

// gameSessionsSupported is emu.GameSessionsSupported; a test replaces it.
var gameSessionsSupported = emu.GameSessionsSupported

// exitStart: the instance is up but the app asked for with --launch could not be opened: the exit code of that
// failure (the envelope still says ok, the same as stop --all with a failed instance).
func exitStart(data any, _ bool) int {
	switch r := data.(type) {
	case *emu.StartResult:
		if r.Game != nil {
			switch r.Game.End {
			case "stopped", "rebooted":
				if r.Game.Interrupted {
					return errs.ExitCode(errs.New(errs.LaunchFailed, "游戏会话已中断"))
				}
			case "disconnected":
				return errs.ExitCode(errs.New(errs.Timeout, "与游戏实例失去连接"))
			case "canceled":
				return errs.ExitCode(errs.New(errs.Canceled, "已取消"))
			}
		}
		return errs.ExitCode(r.App.Err())
	case *emu.LaunchResult:
		return errs.ExitCode(r.App.Err())
	}
	return 0
}

func strPtrOpt(inv *invocation, name string) *string {
	if !inv.isSet(name) {
		return nil
	}
	v := strings.ToLower(strings.TrimSpace(inv.strOpt(name)))
	return &v
}

func resolutionOpt(inv *invocation) (*int, *avd.DisplaySize, error) {
	if !inv.isSet("resolution") {
		return nil, nil, nil
	}
	value := strings.TrimSpace(inv.strOpt("resolution"))
	if n, err := strconv.Atoi(value); err == nil {
		return &n, nil, nil
	}
	w, h, ok := strings.Cut(strings.ToLower(value), "x")
	width, we := strconv.Atoi(w)
	height, he := strconv.Atoi(h)
	if !ok || we != nil || he != nil {
		return nil, nil, errs.New(errs.Usage, "--resolution 请填写 1080、720 或宽x高，例如 1600x900")
	}
	size, err := avd.DisplayRequest(nil, &width, &height)
	return nil, size, err
}

// dpiOpt is --dpi: auto (0, the resolution's own density) or a number; nil when not given. The choices are checked
// by avd.ValidateDPI.
func dpiOpt(inv *invocation) (*int, error) {
	if !inv.isSet("dpi") {
		return nil, nil
	}
	s := strings.ToLower(strings.TrimSpace(inv.strOpt("dpi")))
	if s == "auto" {
		zero := 0
		return &zero, nil
	}
	n, err := strconv.Atoi(s)
	if err != nil {
		return nil, errs.Newf(errs.InvalidArgument, "--dpi 只能是 auto 或数字，收到 %q", inv.strOpt("dpi"))
	}
	return &n, nil
}

func intPtrOpt(inv *invocation, name string) *int {
	if !inv.isSet(name) {
		return nil
	}
	v := inv.intOpt(name)
	return &v
}

func statusOf(in *emu.InstanceInfo) *StatusResult {
	return &StatusResult{Index: in.Index, Name: in.Name, Status: in.Status, Running: in.Running, Booted: in.Booted, AdbUnavailable: in.AdbUnavailable, Window: in.Window,
		Busy: in.Busy, PID: in.PID, Creation: in.Creation, CreationError: in.CreationError, CreationLog: in.CreationLog,
		CreationProgress: in.CreationProgress, SetupStep: in.SetupStep, SetupProgress: in.SetupProgress,
		SetupUnfinished: in.SetupUnfinished, Serial: in.Serial, AdbAddress: in.AdbAddress, Ports: in.Ports, DataSpace: in.DataSpace,
		DataGrowth: in.DataGrowth, NextAppRoot: in.NextAppRoot}
}

// ---- run functions -----------------------------------------------------------------------------------------------

// indexAndManager parses <i> (the first positional) and then gets the manager.
func (c *cmdCtx) indexAndManager() (int, manager, error) {
	i, err := parseIndex(c.inv.pos[0])
	if err != nil {
		return 0, nil, err
	}
	m, err := c.mgr()
	return i, m, err
}

func runList(c *cmdCtx) (any, error) {
	m, err := c.mgr()
	if err != nil {
		return nil, err
	}
	r, err := m.List(c.ctx)
	if err != nil {
		return nil, err
	}
	if r.Instances == nil {
		r.Instances = []emu.InstanceInfo{}
	}
	return r, nil
}

func runInfo(c *cmdCtx) (any, error) {
	i, m, err := c.indexAndManager()
	if err != nil {
		return nil, err
	}
	in, err := m.Info(c.ctx, i)
	if err != nil {
		return nil, err
	}
	return in, nil
}

func runStatus(c *cmdCtx) (any, error) {
	i, m, err := c.indexAndManager()
	if err != nil {
		return nil, err
	}
	in, err := m.Info(c.ctx, i)
	if err != nil {
		return nil, err
	}
	return statusOf(in), nil
}

func runCreate(c *cmdCtx) (any, error) {
	req, err := buildCreateRequest(c.inv)
	if err != nil {
		return nil, err
	}
	count, err := createCount(c.inv)
	if err != nil {
		return nil, err
	}
	m, err := c.mgr()
	if err != nil {
		return nil, err
	}
	if count > 1 {
		return createBatch(c, m, req, count)
	}
	req.Progress = createProgressLogger(c.log, "")
	in, err := m.Create(c.ctx, req)
	if err != nil {
		return nil, err
	}
	return in, nil
}

// createProgressLogger reports transitions at Info and keeps repeat boot
// polls available with --verbose. It does not change the progress events.
func createProgressLogger(log *logx.Logger, prefix string) func(emu.Progress) {
	var last string
	return func(p emu.Progress) {
		if p.Step == "boot" && last == p.Step && !p.BootComplete {
			log.Debugf("%s%s", prefix, createProgressLine(p))
		} else {
			log.Infof("%s%s", prefix, createProgressLine(p))
		}
		last = p.Step
	}
}

// createProgressLine is one progress line of create: "新建中 35%：…" until the setup is done.
func createProgressLine(p emu.Progress) string {
	if p.Step == "done" {
		return p.Message
	}
	return fmt.Sprintf("新建中 %d%%：%s", p.Percent(), p.Message)
}

func runSet(c *cmdCtx) (any, error) {
	i, err := parseIndex(c.inv.pos[0])
	if err != nil {
		return nil, err
	}
	req, err := buildUpdateRequest(c.inv)
	if err != nil {
		return nil, err
	}
	m, err := c.mgr()
	if err != nil {
		return nil, err
	}
	r, err := m.Update(c.ctx, i, req)
	if err != nil {
		return nil, err
	}
	return r, nil
}

func runDelete(c *cmdCtx) (any, error) {
	var indexes []int
	for _, p := range c.inv.pos {
		i, err := parseIndex(p)
		if err != nil {
			return nil, err
		}
		indexes = append(indexes, i)
	}
	slices.Sort(indexes)
	indexes = slices.Compact(indexes)
	if !c.inv.boolOpt("yes") {
		if len(indexes) > 1 {
			return nil, errs.Newf(errs.Usage, "要删除实例 %s，会连同游戏数据一起删掉，确认请加 --yes", joinInts(indexes, "、"))
		}
		return nil, errs.New(errs.Usage, "删除会连同游戏数据一起删掉，确认请加 --yes")
	}
	m, err := c.mgr()
	if err != nil {
		return nil, err
	}
	if len(indexes) > 1 {
		return deleteBatch(c, m, indexes), nil
	}
	r, err := m.Delete(c.ctx, indexes[0])
	if err != nil {
		return nil, err
	}
	return r, nil
}

type ForgetStorageResult struct {
	Index int `json:"index"`
}

func runForgetStorage(c *cmdCtx) (any, error) {
	i, err := parseIndex(c.inv.pos[0])
	if err != nil {
		return nil, err
	}
	if !c.inv.boolOpt("yes") {
		return nil, errs.Newf(errs.Usage, "要移除实例 %d 的本地登记，外部数据不会删除，确认请加 --yes", i)
	}
	m, err := c.mgr()
	if err != nil {
		return nil, err
	}
	if err := m.ForgetStorage(c.ctx, i); err != nil {
		return nil, err
	}
	return &ForgetStorageResult{Index: i}, nil
}

func runClone(c *cmdCtx) (any, error) {
	i, err := parseIndex(c.inv.pos[0])
	if err != nil {
		return nil, err
	}
	m, err := c.mgr()
	if err != nil {
		return nil, err
	}
	last := -5 // so 0 % gets its line
	req := emu.CloneRequest{Shared: c.inv.boolOpt("shared"), StorageDir: c.inv.strOpt("storage-dir"), Title: c.inv.strOpt("title"), Progress: func(p emu.Progress) {
		// one line per 5 %: a copy of 100 GB takes minutes
		if pct := p.Percent(); pct/5 != last/5 {
			last = pct
			c.log.Infof("复制中 %d%%：%s", pct, p.Message)
		}
	}}
	return m.Clone(c.ctx, i, req)
}

// ---- batch create and delete (ModAVD/ModAVD#240) ----------------------------------------------------------------

// InstanceFailure is one instance a batch create or delete did not do.
type InstanceFailure struct {
	Index int       `json:"index"`
	Error ErrorInfo `json:"error"`
}

// CreateBatchResult is `create --count N` (N > 1): both lists in index order, never null.
type CreateBatchResult struct {
	Results []emu.InstanceInfo `json:"results"`
	Failed  []InstanceFailure  `json:"failed"`
}

// DeleteBatchResult is `delete <i> <j> …` with more than one index: both lists in index order, never null.
type DeleteBatchResult struct {
	Results []emu.DeleteResult `json:"results"`
	Failed  []InstanceFailure  `json:"failed"`
}

// createCount is --count: 1 when not given; more than one only without --index and --resume.
func createCount(inv *invocation) (int, error) {
	if !inv.isSet("count") {
		return 1, nil
	}
	n := inv.intOpt("count")
	if n < 1 || n > 9 {
		return 0, errs.Newf(errs.InvalidArgument, "--count 要给 1–9 的整数，收到 %d", n)
	}
	if n > 1 && (inv.isSet("index") || inv.isSet("resume")) {
		return 0, errs.New(errs.Usage, "--count 不能和 --index、--resume 一起用：一次建几台时按空闲编号的顺序取").
			WithAdvice(findCommand("create").usageAdvice())
	}
	return n, nil
}

// createBatch creates n instances one after another, on the n free indexes FreeIndexesAt takes up front (after the
// highest, then the gaps; none when fewer are free). One at a time: each create boots its instance for the setup,
// so only one of them takes memory at once.
// Before each the disk holding the instances must have the space a boot needs; when it has not, that one and the rest
// are not made. A failed create does not stop the next.
func createBatch(c *cmdCtx, m manager, req emu.CreateRequest, n int) (*CreateBatchResult, error) {
	indexes, err := m.FreeIndexesAt(n, req.StorageDir)
	if err != nil {
		return nil, err
	}
	res := &CreateBatchResult{Results: []emu.InstanceInfo{}, Failed: []InstanceFailure{}}
	fail := func(i int, err error) {
		if c.ctx.Err() != nil && errs.CodeOf(err) != errs.Canceled {
			err = errs.Wrap(errs.Canceled, err, "已取消")
		}
		c.log.Warnf("实例 %d 没建成: %s", i, errs.As(err).Error())
		res.Failed = append(res.Failed, InstanceFailure{Index: i, Error: errorInfo(err)})
	}
	reservations, err := m.ReserveCreateIndexes(c.ctx, indexes)
	if err != nil {
		if c.ctx.Err() != nil || errs.CodeOf(err) == errs.Canceled {
			// A Ctrl+C before admission still reports all selected members canceled.
			for _, i := range indexes {
				fail(i, err)
			}
			return res, nil
		}
		return nil, err
	}
	defer func() {
		for _, r := range reservations {
			r.Release()
		}
	}()
	c.log.Infof("依次新建 %d 台实例：%s", n, joinInts(indexes, "、"))
	for k, i := range indexes {
		if err := c.ctx.Err(); err != nil {
			fail(i, errs.Wrap(errs.Canceled, err, "已取消"))
			continue
		}
		if err := m.CreateSpaceError(req.StorageDir); err != nil {
			for _, rest := range indexes[k:] {
				fail(rest, err)
			}
			break
		}
		r := req
		r.Index = &i
		r.Reservation = reservations[k]
		if req.Title != "" {
			r.Title = fmt.Sprintf("%s %d", req.Title, k+1)
		}
		r.Progress = createProgressLogger(c.log, fmt.Sprintf("[%d/%d] ", k+1, n))
		in, err := m.Create(c.ctx, r)
		// A prerequisite error may have returned before Create took its lock.
		reservations[k].Release()
		if err == nil && in == nil {
			err = errs.Newf(errs.Internal, "实例 %d 新建没有返回结果", i)
		}
		if err != nil {
			fail(i, err)
			continue
		}
		res.Results = append(res.Results, *in)
	}
	return res, nil
}

// deleteBatch deletes the instances one after another; one that runs (or is being started, stopped, created) is
// refused by Delete and reported, and the others go on.
func deleteBatch(c *cmdCtx, m manager, indexes []int) *DeleteBatchResult {
	res := &DeleteBatchResult{Results: []emu.DeleteResult{}, Failed: []InstanceFailure{}}
	c.log.Infof("依次删除 %d 台实例：%s", len(indexes), joinInts(indexes, "、"))
	for _, i := range indexes {
		var r *emu.DeleteResult
		err := c.ctx.Err()
		if err != nil {
			err = errs.Wrap(errs.Canceled, err, "已取消")
		} else if r, err = m.Delete(c.ctx, i); err == nil && r == nil {
			err = errs.Newf(errs.Internal, "实例 %d 删除没有返回结果", i)
		}
		if err != nil {
			c.log.Warnf("实例 %d 没删: %s", i, errs.As(err).Error())
			res.Failed = append(res.Failed, InstanceFailure{Index: i, Error: errorInfo(err)})
			continue
		}
		res.Results = append(res.Results, *r)
	}
	return res
}

// exitBatch: a batch create or delete exits with its first failure's code, like stop --all.
func exitBatch(data any, _ bool) int {
	var failed []InstanceFailure
	switch r := data.(type) {
	case *CreateBatchResult:
		failed = r.Failed
	case *DeleteBatchResult:
		failed = r.Failed
	}
	if len(failed) > 0 {
		return errs.ExitCode(errs.New(failed[0].Error.Code, failed[0].Error.Message))
	}
	return 0
}

func humanCreate(w io.Writer, data any) {
	switch r := data.(type) {
	case *emu.InstanceInfo:
		formatCreate(w, r)
	case *CreateBatchResult:
		formatCreateBatch(w, r)
	}
}

func humanDelete(w io.Writer, data any) {
	switch r := data.(type) {
	case *emu.DeleteResult:
		formatDelete(w, r)
	case *DeleteBatchResult:
		formatDeleteBatch(w, r)
	}
}

func runStart(c *cmdCtx) (any, error) {
	i, err := parseIndex(c.inv.pos[0])
	if err != nil {
		return nil, err
	}
	opt, err := buildStartOptions(c.inv)
	if err != nil {
		return nil, err
	}
	m, err := c.mgr()
	if err != nil {
		return nil, err
	}
	r, err := m.Start(c.ctx, i, opt)
	if err != nil {
		return nil, err
	}
	if r.Warnings == nil {
		r.Warnings = []string{}
	}
	return r, nil
}

func runLaunch(c *cmdCtx) (any, error) {
	i, err := parseIndex(c.inv.pos[0])
	if err != nil {
		return nil, err
	}
	t, err := emu.ParseAppTarget(c.inv.pos[1])
	if err != nil {
		return nil, err
	}
	m, err := c.mgr()
	if err != nil {
		return nil, err
	}
	return m.LaunchApp(c.ctx, i, t)
}

func runStop(c *cmdCtx) (any, error) {
	opt := emu.StopOptions{Force: c.inv.boolOpt("force"), CancelCreate: c.inv.boolOpt("cancel-create")}
	if c.inv.boolOpt("all") {
		if len(c.inv.pos) > 0 {
			return nil, errs.New(errs.Usage, "stop --all 不能再给实例编号").WithAdvice(findCommand("stop").usageAdvice())
		}
		m, err := c.mgr()
		if err != nil {
			return nil, err
		}
		return stopAll(c, m, opt)
	}
	if len(c.inv.pos) == 0 {
		return nil, errs.New(errs.Usage, "缺少实例编号（要关掉全部请用 stop --all）").
			WithAdvice(findCommand("stop").usageAdvice())
	}
	i, m, err := c.indexAndManager()
	if err != nil {
		return nil, err
	}
	r, err := m.Stop(c.ctx, i, opt)
	if err != nil {
		return nil, err
	}
	if r.Warnings == nil {
		r.Warnings = []string{}
	}
	return r, nil
}

// stopAll stops every running or actively creating instance concurrently: the
// caller (AUTO-MAS before a power action) gives it about 30 s, the budget one stop has.
//
// The targets come from the process table and creation metadata / locks, without adb. List would
// first start the private server and run a getprop with re-registration on each instance, up to 5 s for a stuck
// adbd, before the first stop begins; and a server it started would make each Stop trust it and skip its own "start
// the server and register" step, so an instance not registered yet would be killed without a sync.
func stopAll(c *cmdCtx, m manager, opt emu.StopOptions) (*StopAllResult, error) {
	// A power action must also stop creations, with the same sync / graceful shutdown as other instances.
	opt.CancelCreate = true
	targets, err := m.StopTargets(c.ctx)
	if err != nil {
		return nil, err
	}
	targets = slices.Clone(targets)
	slices.Sort(targets)
	targets = slices.Compact(targets)
	res := &StopAllResult{Results: []emu.StopResult{}, Failed: []StopFailure{}}
	if len(targets) == 0 {
		c.log.Infof("没有正在运行的实例")
		return res, nil
	}
	c.log.Infof("同时正常关闭 %d 台 ModAVD 实例（安卓正常关机）：%s", len(targets), joinInts(targets, "、"))
	type outcome struct {
		r   *emu.StopResult
		err error
	}
	outs := make([]outcome, len(targets))
	var wg sync.WaitGroup
	for k, i := range targets {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r, err := m.Stop(c.ctx, i, opt)
			if err == nil && r == nil {
				err = errs.Newf(errs.Internal, "实例 %d 关机没有返回结果", i)
			}
			outs[k] = outcome{r, err}
		}()
	}
	wg.Wait()
	for k, o := range outs {
		if o.err != nil {
			e := o.err
			if c.ctx.Err() != nil && errs.CodeOf(e) != errs.Canceled {
				e = errs.Wrap(errs.Canceled, e, "已取消")
			}
			c.log.Warnf("ModAVD 实例 %d 关机失败: %s", targets[k], errs.As(e).Error())
			res.Failed = append(res.Failed, StopFailure{Index: targets[k], Error: errorInfo(e)})
			continue
		}
		r := *o.r
		if r.Warnings == nil {
			r.Warnings = []string{}
		}
		res.Results = append(res.Results, r)
	}
	return res, nil
}

func exitStop(data any, _ bool) int {
	if r, ok := data.(*StopAllResult); ok && len(r.Failed) > 0 {
		return errs.ExitCode(errs.New(r.Failed[0].Error.Code, r.Failed[0].Error.Message))
	}
	return 0
}

func humanStop(w io.Writer, data any) {
	switch r := data.(type) {
	case *emu.StopResult:
		formatStop(w, r)
	case *StopAllResult:
		formatStopAll(w, r)
	}
}

func runCheck(c *cmdCtx) (any, error) {
	var opt emu.CheckOptions
	if c.inv.isSet("memory") {
		mb, err := memoryOpt(c.inv.strOpt("memory"))
		if err != nil {
			return nil, err
		}
		opt.MemoryMB = mb
	}
	m, err := c.mgr()
	if err != nil {
		return nil, err
	}
	r, err := m.Check(c.ctx, opt)
	if err != nil {
		return nil, err
	}
	return r, nil
}

func runReportConfig(c *cmdCtx) (any, error) {
	r, err := c.deps.resolveRoot(c.inv.root)
	if err != nil {
		return nil, err
	}
	return report.BuildConfig(c.ctx, r, report.ConfigOptions{NoClipboard: c.inv.boolOpt("no-clipboard")})
}

// humanReportConfig prints what report-config.ps1 prints: a blank line, the lines, a blank line, then whether they
// were copied.
func humanReportConfig(w io.Writer, data any) {
	r, ok := data.(*report.ConfigResult)
	if !ok || r == nil {
		return
	}
	fmt.Fprintln(w)
	for _, l := range r.Lines {
		fmt.Fprintln(w, l)
	}
	fmt.Fprintln(w)
	if r.Message != "" {
		fmt.Fprintln(w, r.Message)
	}
}

func collectInstances(values []string) ([]int, error) {
	var indices []int
	for _, value := range values {
		index, err := parseIndex(value)
		if err != nil {
			return nil, err
		}
		if !slices.Contains(indices, index) {
			indices = append(indices, index)
		}
	}
	return indices, nil
}

func runCollectInfo(c *cmdCtx) (any, error) {
	indices, err := collectInstances(c.inv.strsOpt("instance"))
	if err != nil {
		return nil, err
	}
	r, err := c.deps.resolveRoot(c.inv.root)
	if err != nil {
		return nil, err
	}
	return report.Collect(c.ctx, r, report.CollectOptions{
		Instances: indices, OutDir: c.inv.strOpt("out-dir"), StageDir: c.inv.strOpt("stage-dir"),
		KeepStage: c.inv.boolOpt("keep-stage"), NoExplorer: c.inv.boolOpt("no-explorer"),
		BugReport: c.inv.boolOpt("bugreport"),
		Progress:  func(msg string) { c.log.Infof("%s", msg) },
	})
}

// humanCollectInfo prints the end of collect-info.ps1's output (its progress lines went to the log).
func humanCollectInfo(w io.Writer, data any) {
	r, ok := data.(*report.CollectResult)
	if !ok || r == nil {
		return
	}
	if r.StageError != "" {
		fmt.Fprintln(w, "暂存目录没删掉："+r.Stage)
	}
	fmt.Fprintln(w)
	fmt.Fprintln(w, "收集完成。")
	fmt.Fprintln(w, "文件："+r.ZipPath)
	fmt.Fprintln(w, "大小："+r.ZipSize)
	for _, l := range strings.Split(r.PrivacyNote, "\r\n") {
		fmt.Fprintln(w, l)
	}
	if !r.MasFound {
		fmt.Fprintln(w, report.MasMissingNote)
	}
	if len(r.Problems) > 0 {
		fmt.Fprintf(w, "有 %d 节没收集成功，原因写在 zip 里的 summary.txt，照样提交就行。\n", len(r.Problems))
	}
	if r.StageKept && r.StageError == "" {
		fmt.Fprintln(w, "暂存目录保留在："+r.Stage)
	}
}

func runComponents(c *cmdCtx) (any, error) {
	action := "status"
	if len(c.inv.pos) > 0 {
		action = strings.ToLower(c.inv.pos[0])
	}
	if action != "fetch" && action != "status" && action != "source" && action != "prune-legacy" && action != "import-playstore" && action != "import-ksu" {
		cmd := findCommand("components")
		return nil, errs.Newf(errs.Usage, "只能是 %s，收到「%s」", cmd.posNames[0], c.inv.pos[0]).WithAdvice(cmd.usageAdvice())
	}
	if action != "prune-legacy" && c.inv.isSet("yes") {
		return nil, errs.New(errs.Usage, "--yes 只用于 components prune-legacy").WithAdvice(findCommand("components").usageAdvice())
	}
	if action != "import-ksu" && c.inv.isSet("lkm-sha256") {
		return nil, errs.New(errs.Usage, "--lkm-sha256 只用于 components import-ksu")
	}
	if action == "import-playstore" {
		return runImportPlayStore(c)
	}
	if action == "import-ksu" {
		return runImportKernelSU(c)
	}
	if action == "source" {
		for _, f := range fetchFlags {
			if c.inv.isSet(f.name) {
				return nil, errs.Newf(errs.Usage, "%s 只用于 components fetch", strings.Join([]string{"--" + f.name}, "、")).
					WithAdvice(findCommand("components").usageAdvice())
			}
		}
		if len(c.inv.pos) > 2 {
			return nil, errs.New(errs.Usage, "components source 最多带一个下载源").WithAdvice(findCommand("components").usageAdvice())
		}
		if len(c.inv.pos) == 1 {
			return componentsSourceResult(components.LoadSourceSettings()), nil
		}
		choice := strings.ToLower(strings.TrimSpace(c.inv.pos[1]))
		if choice == "auto" {
			choice = ""
		}
		if choice != "" {
			if _, err := components.ChooseMirrors(choice, nil); err != nil {
				return nil, err
			}
		}
		s, err := components.SaveSourceSettings(choice, nil)
		if err != nil {
			return nil, err
		}
		return componentsSourceResult(s), nil
	}
	if len(c.inv.pos) > 1 {
		return nil, errs.Newf(errs.Usage, "components %s 只接受一个参数", action).WithAdvice(findCommand("components").usageAdvice())
	}
	if action == "prune-legacy" {
		for _, f := range fetchFlags {
			if c.inv.isSet(f.name) {
				return nil, errs.Newf(errs.Usage, "%s 只用于 components fetch", "--"+f.name).
					WithAdvice(findCommand("components").usageAdvice())
			}
		}
		r, err := c.deps.resolveRoot(c.inv.root)
		if err != nil {
			return nil, err
		}
		if !c.inv.boolOpt("yes") {
			// Without --yes: only what could be cleaned.
			return components.Legacy(r)
		}
		return components.PruneLegacy(r)
	}
	if action == "status" {
		var given []string
		for _, f := range fetchFlags {
			if f.name == optEngine.name {
				continue // status takes --engine too
			}
			if c.inv.isSet(f.name) {
				given = append(given, "--"+f.name)
			}
		}
		if len(given) > 0 {
			return nil, errs.Newf(errs.Usage, "%s 只用于 components fetch", strings.Join(given, "、")).
				WithAdvice(findCommand("components").usageAdvice())
		}
		kind, err := engineOption(c.inv)
		if err != nil {
			return nil, err
		}
		r, err := c.deps.resolveRoot(c.inv.root)
		if err != nil {
			return nil, err
		}
		if !c.inv.isSet("engine") && r.NextOnlyPackage() {
			kind = engine.Next
		}
		res := &ComponentsStatusResult{Root: r.Dir, Components: emu.ComponentStatuses(r.Components()),
			KernelSU: components.KernelSUState(r)}
		if st := components.FrameGenState(r); st.Supported {
			res.FrameGen = &st
		}
		if root.CurrentPlatform().ManualSDKAdvice() != "" || engine.Next.Runtime().Process == engine.DarwinNextProcess {
			res.PlayStore = components.BuiltInPlayStore(r)
			return res, nil
		}
		if kind != engine.Next {
			// Where Android 17 may stand in for Android 14 and Android 14 is not installed: both images and which
			// of them is there. A root that has Android 14 prints what it always did.
			res.SystemImage = emu.SystemImageInfoFor(emu.ImageChoiceOf(r))
			res.PlayStore = components.PlayStoreState(r)
		} else {
			res.PlayStore = components.BuiltInPlayStore(r)
			next := &NextEngineStatus{Dir: r.EngineEmulatorDir()}
			for _, f := range r.NextEngineFiles() {
				next.Files = append(next.Files, NextEngineFile{Name: f.Name, Present: f.Present})
			}
			_, state := root.ReadEngineMarker(r.EngineEmulatorDir())
			next.Marker = EngineMarkerStatus{
				State: string(state), OK: state == root.EngineMarkerOK, Problem: state.CheckProblem(),
			}
			res.Next = next
			res.Components = emu.ComponentStatuses(r.EngineComponents(root.NextEngineName))
		}
		return res, nil
	}
	if c.inv.isSet(optFetchFrameGen.name) {
		return runFetchFrameGen(c)
	}
	// Before the questions about the source and the license.
	if err := components.RequireFetch(); err != nil {
		return nil, err
	}
	if c.inv.boolOpt("kernelsu") {
		for _, option := range fetchFlags {
			if option.name != "kernelsu" && c.inv.isSet(option.name) {
				return nil, errs.New(errs.Usage, "--kernelsu 单独下载，不能与其他 fetch 选项一起使用")
			}
		}
		r, err := c.deps.resolveRoot(c.inv.root)
		if err != nil {
			return nil, err
		}
		return components.FetchKernelSU(c.ctx, r, components.Options{Log: c.log})
	}
	var (
		r   *root.Root
		err error
	)
	// Legacy releases kept the choice in <root>\downloads\source.txt. Read it
	// once before the first interactive fetch, then use the per-user setting.
	if !c.inv.isSet("mirror") && !c.inv.isSet("mirror-url") && !c.inv.json && !c.inv.boolOpt("accept-license") && c.deps.stdinTerminal(c.stdin) {
		r, err = c.deps.resolveRoot(c.inv.root)
		if err != nil {
			return nil, err
		}
		if _, _, err := components.ImportLegacySource(r.Dir); err != nil {
			return nil, err
		}
	}
	opt, err := fetchOptions(c)
	if err != nil {
		return nil, err
	}
	if r == nil {
		r, err = c.deps.resolveRoot(c.inv.root)
		if err != nil {
			return nil, err
		}
	}
	fetch := c.deps.fetchComponents
	if fetch == nil {
		fetch = components.Fetch
	}
	result, err := fetch(c.ctx, r, opt)
	if err != nil {
		return nil, err
	}
	return result, nil
}

func componentsSourceResult(s components.SourceSettings) *ComponentsSourceResult {
	source := "auto"
	if len(s.MirrorURLs) > 0 {
		source = "custom"
	} else if strings.TrimSpace(s.Mirror) != "" {
		source = strings.ToLower(strings.TrimSpace(s.Mirror))
	}
	urls := append([]string{}, s.MirrorURLs...)
	return &ComponentsSourceResult{Source: source, Mirror: s.Mirror, MirrorURLs: urls, Configured: s.Set}
}

// engineOption reads --engine for components status and fetch.
func engineOption(inv *invocation) (engine.Kind, error) {
	if !inv.isSet("engine") {
		return engine.Kind(root.CurrentPlatform().SDKEngine()), nil
	}
	kind, ok := engine.Parse(inv.strOpt("engine"))
	if !ok {
		return "", errs.Newf(errs.InvalidArgument, "未知引擎 %q（只能是 classic 或 next）", inv.strOpt("engine"))
	}
	if _, err := avd.EngineSpec(kind); err != nil {
		return "", err
	}
	return kind, nil
}

// fetchOptions checks every option of components fetch (before the root is looked up) and wires the output: the
// script's messages and progress lines go to the log, progress at most every 2 s like update; the license text and
// the question are written whatever the log level (raw on stderr, or one log line each with --json).
func fetchOptions(c *cmdCtx) (components.Options, error) {
	inv := c.inv
	input := c.stdin
	if input == nil {
		input = os.Stdin
	}
	o := components.Options{
		AcceptLicense: inv.boolOpt("accept-license"), JSON: inv.json, Input: input,
		KeepDownloads: inv.boolOpt("keep-downloads"), Mirror: inv.strOpt("mirror"), MirrorURLs: inv.strsOpt("mirror-url"),
		PlayStore: inv.boolOpt("play-store"),
		Log:       c.log,
	}
	kind := engine.DefaultForHost()
	if inv.isSet("engine") && inv.strOpt("engine") != "" {
		var err error
		kind, err = engineOption(inv)
		if err != nil {
			return o, err
		}
	}
	if _, err := avd.NewInstanceSpec(kind); err != nil {
		return o, err
	}
	if o.PlayStore && engine.Next.Runtime().Process == engine.DarwinNextProcess {
		return o, errs.New(errs.Usage, "Android 17 镜像已包含 Google Play 商店")
	}
	if o.PlayStore && root.CurrentPlatform().Windows() {
		return o, errs.New(errs.Usage, root.ClassicImageDownloadRetired)
	}
	o.EngineNext = kind == engine.Next
	if o.EngineNext {
		o.PlayStore = false
	}
	// --mirror / --mirror-url win. Otherwise the saved per-user source; with none saved, someone at a console is
	// asked once (and the answer saved), while --accept-license (automation), --json and a stdin that is not a
	// console (pipe, file, NUL) are never asked: they use the default order and save nothing.
	if !inv.isSet("mirror") && !inv.isSet("mirror-url") {
		saved := components.LoadSourceSettings()
		if !saved.Set && !o.AcceptLicense && !o.JSON && c.deps.stdinTerminal(input) {
			buffered := bufio.NewReader(input)
			choice, err := askComponentSource(c, buffered)
			if err != nil {
				return o, err
			}
			// Keep the reader that may already have buffered the answer to the
			// subsequent license question.
			o.Input = buffered
			saved = choice
		}
		if saved.Set {
			o.Mirror, o.MirrorURLs = saved.Mirror, append([]string(nil), saved.MirrorURLs...)
			o.SourceOrigin = components.SourceFromSettings
		}
	}
	for _, t := range []struct {
		name string
		d    *time.Duration
		max  time.Duration
	}{
		{"connect-timeout", &o.ConnectTimeout, components.MaxConnectTimeout},
		{"stall-timeout", &o.StallTimeout, components.MaxStallTimeout},
		{"manifest-timeout", &o.ManifestTimeout, components.MaxManifestTimeout},
	} {
		if !inv.isSet(t.name) {
			continue
		}
		n := inv.intOpt(t.name)
		if n < 1 || int64(n) > int64(t.max/time.Second) {
			return o, errs.Newf(errs.InvalidArgument, "--%s 要在 1–%.0f 秒之间，收到 %d", t.name, t.max.Seconds(), n)
		}
		*t.d = time.Duration(n) * time.Second
	}
	if inv.isSet("test-free-space-mb") {
		n := int64(inv.intOpt("test-free-space-mb"))
		if n < 0 {
			return o, errs.New(errs.InvalidArgument, "--test-free-space-mb 不能是负数")
		}
		o.TestFreeSpaceMB = &n
	}
	if _, err := components.ChooseMirrors(o.Mirror, o.MirrorURLs); err != nil {
		return o, err
	}
	// whatever the root holds: a script that sometimes gets ok and sometimes usage for the same command line (by
	// whether components were missing) would only learn of the license at the worst moment
	if o.JSON && !o.AcceptLicense {
		return o, components.JSONNeedsLicense()
	}
	var last time.Time
	o.Progress = func(p components.Progress) {
		if !p.Final && !last.IsZero() && time.Since(last) < 2*time.Second {
			return
		}
		last = time.Now()
		c.log.Infof("%s", p.Message)
	}
	o.Notice = c.showLicense
	return o, nil
}

// showLicense prints a license and the question under it whatever the log level is.
func (c *cmdCtx) showLicense(text string) {
	if !c.inv.json {
		fmt.Fprint(c.stderr, text)
	} else if s := strings.Trim(text, "\n"); s != "" {
		logx.JSONSink(c.stderr, logx.Debug)(logx.Info, s)
	}
}

func askComponentSource(c *cmdCtx, input io.Reader) (components.SourceSettings, error) {
	fmt.Fprintln(c.stderr, "组件下载源还没有设置，请选择：")
	fmt.Fprintln(c.stderr, "  1. 自动（googledownloads_cn、tencent、google，按顺序尝试）")
	fmt.Fprintln(c.stderr, "  2. googledownloads_cn")
	fmt.Fprintln(c.stderr, "  3. tencent")
	fmt.Fprintln(c.stderr, "  4. google")
	fmt.Fprint(c.stderr, "选择 [1]：")
	line, err := bufio.NewReader(input).ReadString('\n')
	if err == io.EOF {
		// EOF without an interactive answer means automatic order for this run;
		// do not persist a choice inferred from a closed pipe.
		return components.SourceSettings{}, nil
	}
	choice := strings.TrimSpace(line)
	if choice == "" || choice == "1" {
		return components.SaveSourceSettings("", nil)
	}
	ids := map[string]string{"2": "googledownloads_cn", "3": "tencent", "4": "google"}
	mirror, ok := ids[choice]
	if !ok {
		return components.SourceSettings{}, errs.Newf(errs.InvalidArgument, "组件下载源编号无效：%s", choice)
	}
	return components.SaveSourceSettings(mirror, nil)
}

// endsWindow: the window is a program of its own that the manager can end (Windows). macOS asks its window to detach.
func endsWindow() bool { return engine.Next.Runtime().Process == engine.WindowsNextProcess }

// opensLinuxWindow: Linux has no way to hide a window, only to open and close it.
func opensLinuxWindow() bool { return engine.Next.Runtime().Process == engine.LinuxNextProcess }

// windowArgs and windowActions list what works on this host; on macOS without a window program detach is left out.
func windowArgs() string {
	switch {
	case endsWindow():
		return "<i> show|hide|detach"
	case opensLinuxWindow():
		return "<i> show|detach"
	}
	return "<i> show|hide"
}

func windowActions() string {
	switch {
	case endsWindow():
		return "show、hide 或 detach"
	case opensLinuxWindow():
		return "show 或 detach"
	}
	return "show 或 hide"
}

func hasWindowDetach() bool {
	return endsWindow() || engine.Next.Runtime().UsesDisplaySession() && gameSessionsSupported()
}

func runWindow(c *cmdCtx) (any, error) {
	i, err := parseIndex(c.inv.pos[0])
	if err != nil {
		return nil, err
	}
	if strings.EqualFold(c.inv.pos[1], "detach") {
		m, err := c.mgr()
		if err != nil {
			return nil, err
		}
		return m.Detach(c.ctx, i)
	}
	var visible bool
	switch strings.ToLower(c.inv.pos[1]) {
	case "show":
		visible = true
	case "hide":
	default:
		if opensLinuxWindow() {
			return nil, errs.Newf(errs.Usage, "第二个参数只能是 show 或 detach，收到「%s」", c.inv.pos[1]).
				WithAdvice(findCommand("window").usageAdvice())
		}
		if hasWindowDetach() {
			return nil, errs.Newf(errs.Usage, "第二个参数只能是 show、hide 或 detach，收到「%s」", c.inv.pos[1]).
				WithAdvice(findCommand("window").usageAdvice())
		}
		return nil, errs.Newf(errs.Usage, "第二个参数只能是 show 或 hide，收到「%s」", c.inv.pos[1]).
			WithAdvice(findCommand("window").usageAdvice())
	}
	m, err := c.mgr()
	if err != nil {
		return nil, err
	}
	r, err := m.SetWindowVisible(c.ctx, i, visible)
	if err != nil {
		return nil, err
	}
	return r, nil
}

func runBridge(c *cmdCtx) (any, error) {
	i, err := parseIndex(c.inv.pos[0])
	if err != nil {
		return nil, err
	}
	action := strings.ToLower(c.inv.pos[1])
	switch action {
	case "install", "uninstall", "verify", "restore", "keep-current", "recover-installer", "keep-stock-installer":
	default:
		return nil, errs.Newf(errs.Usage, "第二个参数只能是 install、uninstall、verify、restore、keep-current、recover-installer 或 keep-stock-installer，收到「%s」", c.inv.pos[1]).
			WithAdvice(findCommand("bridge").usageAdvice())
	}
	m, err := c.mgr()
	if err != nil {
		return nil, err
	}
	return m.Bridge(c.ctx, i, action)
}

func runPlayStore(c *cmdCtx) (any, error) {
	i, err := parseIndex(c.inv.pos[0])
	if err != nil {
		return nil, err
	}
	action := strings.ToLower(c.inv.pos[1])
	switch action {
	case "install", "uninstall", "status", "gsfid":
	default:
		return nil, errs.Newf(errs.Usage, "第二个参数只能是 install、uninstall、status 或 gsfid，收到「%s」", c.inv.pos[1]).
			WithAdvice(findCommand("playstore").usageAdvice())
	}
	m, err := c.mgr()
	if err != nil {
		return nil, err
	}
	if action == "gsfid" {
		return m.PlayStoreGSFID(c.ctx, i)
	}
	return m.PlayStore(c.ctx, i, action)
}

func runAppRoot(c *cmdCtx) (any, error) {
	i, err := parseIndex(c.inv.pos[0])
	if err != nil {
		return nil, err
	}
	action := strings.ToLower(c.inv.pos[1])
	switch action {
	case "on", "off", "auto", "status":
	default:
		return nil, errs.New(errs.Usage, "只能是 on、off、auto 或 status").WithAdvice(findCommand("app-root").usageAdvice())
	}
	m, err := c.mgr()
	if err != nil {
		return nil, err
	}
	return m.AppRoot(c.ctx, i, action)
}

func runGLES32(c *cmdCtx) (any, error) {
	i, err := parseIndex(c.inv.pos[0])
	if err != nil {
		return nil, err
	}
	action := strings.ToLower(c.inv.pos[1])
	switch action {
	case "on", "off", "status":
	default:
		return nil, errs.Newf(errs.Usage, "第二个参数只能是 on、off 或 status，收到「%s」", c.inv.pos[1]).
			WithAdvice(findCommand("gles32").usageAdvice())
	}
	m, err := c.mgr()
	if err != nil {
		return nil, err
	}
	return m.GLES32(c.ctx, i, action)
}

// exitGLES32: 1 when the switch did not end up as asked (on after on, off after off). status and --json: 0, the
// result says it.
func exitGLES32(data any, json bool) int {
	r, ok := data.(*emu.GLES32Result)
	if json || !ok {
		return 0
	}
	if r.Action == "on" && r.State != "on" || r.Action == "off" && r.State != "off" {
		return 1
	}
	return 0
}

func humanPlayStore(w io.Writer, data any) {
	switch r := data.(type) {
	case *emu.PlayStoreResult:
		formatPlayStore(w, r)
	case *emu.PlayStoreGSFIDResult:
		formatPlayStoreGSFID(w, r)
	}
}

// exitPlayStore: 1 when the store did not end up as asked (installed after install, absent after uninstall). status
// and --json: 0, the result says it.
func exitPlayStore(data any, json bool) int {
	r, ok := data.(*emu.PlayStoreResult)
	if json || !ok {
		return 0
	}
	if r.Action == "install" && !r.Installed || r.Action == "uninstall" && r.State != "absent" {
		return 1
	}
	return 0
}

// runDisk dispatches `disk <i> <action>` (trim, info, compact, reclaim); add a case per new action.
func runDisk(c *cmdCtx) (any, error) {
	i, err := parseIndex(c.inv.pos[0])
	if err != nil {
		return nil, err
	}
	action := strings.ToLower(c.inv.pos[1])
	yes := c.inv.boolOpt("yes")
	switch action {
	case "trim", "info", "compact", "reclaim", "share", "shared", "verify-shared", "detach":
	default:
		return nil, errs.Newf(errs.Usage, "第二个参数只能是 trim、info、compact、reclaim、share、shared、verify-shared 或 detach，收到「%s」", c.inv.pos[1]).
			WithAdvice(findCommand("disk").usageAdvice())
	}
	if yes && action != "reclaim" {
		return nil, errs.New(errs.Usage, "--yes 只用于 disk <i> reclaim（实例开着时确认关机）").
			WithAdvice(findCommand("disk").usageAdvice())
	}
	m, err := c.mgr()
	if err != nil {
		return nil, err
	}
	switch action {
	case "trim":
		return m.DiskTrim(c.ctx, i)
	case "info":
		return m.DiskInfo(c.ctx, i)
	case "compact":
		return m.DiskCompact(c.ctx, i)
	case "share", "shared", "verify-shared", "detach":
		lastStep, lastPct := "", -5
		return m.SharedDisk(c.ctx, i, action, func(p emu.Progress) {
			if p.Step != lastStep || p.Percent()/5 != lastPct/5 {
				c.log.Infof("%s", p.Message)
				lastStep, lastPct = p.Step, p.Percent()
			}
		})
	case "reclaim":
		lastStep, lastPct := "", -5
		return m.DiskReclaim(c.ctx, i, emu.DiskReclaimOptions{Yes: yes, Progress: func(p emu.Progress) {
			// One line per step; for a long rewrite report local progress every 5%.
			if p.Step == "reclaim_compact" {
				if p.StepPercent/5 != lastPct/5 {
					c.log.Infof("整理进度 %d%%：%s", p.StepPercent, p.Message)
					lastPct = p.StepPercent
				}
			} else if p.Step != lastStep && p.Step != "done" {
				c.log.Infof("%s", p.Message)
			}
			lastStep = p.Step
		}})
	}
	return nil, errs.Newf(errs.Internal, "disk 动作 %s 没有实现", action)
}

// exitBridge: 1 when the bridge did not end up as asked (installed after install, gone after uninstall), the script's
// exit code for verify. --json: 0, the result says it.
func exitBridge(data any, json bool) int {
	r, ok := data.(*emu.BridgeResult)
	if json || !ok {
		return 0
	}
	switch r.Action {
	case "install":
		if !r.Installed {
			return 1
		}
	case "uninstall":
		if r.Installed {
			return 1
		}
	default:
		if r.ExitCode < 0 || r.ExitCode > 255 {
			return 1
		}
		return r.ExitCode
	}
	return 0
}

func runInstall(c *cmdCtx) (any, error) {
	i, err := parseIndex(c.inv.pos[0])
	if err != nil {
		return nil, err
	}
	apk := c.inv.pos[1]
	if abs, err := filepath.Abs(apk); err == nil {
		apk = abs
	}
	m, err := c.mgr()
	if err != nil {
		return nil, err
	}
	var r *emu.InstallResult
	if c.inv.isSet("new-package") {
		r, err = m.InstallNewAPK(c.ctx, i, apk, c.inv.strOpt("new-package"))
	} else {
		r, err = m.InstallAPK(c.ctx, i, apk)
	}
	if err != nil {
		return nil, err
	}
	return r, nil
}

func runShell(c *cmdCtx) (any, error) {
	i, err := parseIndex(c.inv.pos[0])
	if err != nil {
		return nil, err
	}
	var timeout time.Duration
	if c.inv.isSet("timeout") {
		s := c.inv.intOpt("timeout")
		if s <= 0 {
			return nil, errs.Newf(errs.InvalidArgument, "--timeout 要给大于 0 的秒数，收到 %d", s)
		}
		timeout = time.Duration(s) * time.Second
	}
	m, err := c.mgr()
	if err != nil {
		return nil, err
	}
	// Joined like `adb shell a b c`: the guest shell parses the words again.
	r, err := m.Shell(c.ctx, i, strings.Join(c.inv.rest, " "), timeout)
	if err != nil {
		return nil, err
	}
	return r, nil
}

func exitShell(data any, json bool) int {
	r, ok := data.(*emu.ShellResult)
	if json || !ok {
		return 0
	}
	if r.ExitCode < 0 || r.ExitCode > 255 {
		return 1
	}
	return r.ExitCode
}

func runAdb(c *cmdCtx) (any, error) {
	i, m, err := c.indexAndManager()
	if err != nil {
		return nil, err
	}
	code, err := m.AdbPassthrough(c.ctx, i, c.inv.rest, c.stdin, c.stdout, c.stderr)
	if err != nil {
		return nil, err
	}
	return rawExit(code), nil
}

func runServers(c *cmdCtx) (any, error) {
	m, err := c.mgr()
	if err != nil {
		return nil, err
	}
	r, err := m.EnsureServers(c.ctx)
	if err != nil {
		return nil, err
	}
	return r, nil
}

func runVersion(c *cmdCtx) (any, error) {
	return &VersionResult{Version: buildinfo.Version, Protocol: buildinfo.Protocol, Go: runtime.Version()}, nil
}

func runUpdate(c *cmdCtx) (any, error) {
	action := "status"
	if len(c.inv.pos) > 0 {
		action = strings.ToLower(c.inv.pos[0])
	}
	switch action {
	case "status", "check", "prepare", "install", "recover":
	default:
		return nil, errs.Newf(errs.Usage, "只能是 status、check、prepare、install 或 recover，收到「%s」", c.inv.shownPos(c.inv.pos[0])).
			WithAdvice(findCommand("update").usageAdvice())
	}
	if (c.inv.strOpt("package") != "" || c.inv.strOpt("sha256") != "") && action != "prepare" && action != "install" {
		return nil, errs.New(errs.Usage, "--package 和 --sha256 只用于 update prepare 或 install")
	}
	afterPID, reopen, reopenArgs := c.inv.intOpt("after-pid"), c.inv.strOpt("reopen"), c.inv.strsOpt("reopen-arg")
	idArg := c.inv.strOpt("handoff-id")
	handoff := afterPID != 0 || reopen != "" || len(reopenArgs) > 0 || idArg != ""
	switch {
	case handoff && action != "install":
		return nil, errs.New(errs.Usage, "--after-pid、--reopen、--reopen-arg、--handoff-id 只能和 install 一起用").
			WithAdvice(findCommand("update").usageAdvice())
	case afterPID < 0:
		return nil, errs.Newf(errs.Usage, "--after-pid 要给进程号，收到 %d", afterPID)
	case len(reopenArgs) > 0 && reopen == "":
		return nil, errs.New(errs.Usage, "--reopen-arg 要和 --reopen 一起用")
	case reopen != "" && !filepath.IsAbs(reopen):
		return nil, errs.Newf(errs.Usage, "--reopen 要给程序的完整路径，收到「%s」", reopen)
	case idArg != "" && reopen == "":
		return nil, errs.New(errs.Usage, "--handoff-id 要和 --reopen 一起用")
	}
	var id update.HandoffID
	if reopen != "" {
		var err error
		if idArg != "" {
			id, err = update.ParseHandoffID(idArg)
		} else {
			id, err = update.NewHandoffID()
		}
		if err != nil {
			return nil, err
		}
	}
	opt := update.Options{AutoMASVersion: c.inv.strOpt("automas-version"),
		PackagePath: c.inv.strOpt("package"), PackageSHA256: c.inv.strOpt("sha256")}
	if err := updateCallerSettings(c.inv, action, &opt); err != nil {
		return nil, err
	}
	r, err := c.deps.resolveRoot(c.inv.root)
	if err != nil {
		return nil, err
	}
	// Stage changes are logged by the updater. Report counted download and
	// Classic retention progress at the start, every ~2 s, and at completion.
	var last time.Time
	lastStage := ""
	opt.Progress = func(p update.Progress) {
		// In the installing stage, the counted events are the Classic copy;
		// ordinary swap messages have no byte total and already get logged.
		if p.Stage != "downloading" && (p.Stage != "installing" || p.Total <= 0) {
			lastStage = ""
			return
		}
		first := p.Stage != lastStage
		lastStage = p.Stage
		if !first && time.Since(last) < 2*time.Second && p.Done != p.Total {
			return
		}
		last = time.Now()
		message := p.Message
		if p.Stage == "installing" && p.Done == p.Total {
			const copied = "已复制已安装的经典引擎"
			message = copied
			if !c.inv.json {
				message = i18n.T(copied)
			}
			// Only the copy finished. The swap can still fail; keep the
			// structured byte counter and its stage exactly as before.
			c.log.LogFields(logx.Info, fmt.Sprintf("%s（%.1f / %.1f MB）", message,
				float64(p.Done)/(1<<20), float64(p.Total)/(1<<20)), p.Fields())
			return
		}
		if p.Stage == "installing" && !c.inv.json {
			message = i18n.T(message)
		}
		c.log.LogFields(logx.Info, fmt.Sprintf("%s：%.1f%%（%.1f / %.1f MB）", message, p.Percent,
			float64(p.Done)/(1<<20), float64(p.Total)/(1<<20)), p.Fields())
	}
	u := update.New(r, c.log, opt)
	switch action {
	case "check":
		return u.Check(c.ctx)
	case "prepare":
		return u.Prepare(c.ctx)
	case "install":
		if handoff {
			return installHandoff(c, r, u, afterPID, reopen, reopenArgs, id)
		}
		return c.deps.updateInstall(c.ctx, u)
	case "recover":
		return u.Recover(c.ctx)
	}
	return u.Status(), nil
}

// updateCallerSettings puts --source, --channel and --cdk-dpapi into opt: this run's settings, never saved. Checked before
// the root is looked up; no message quotes the --cdk-dpapi value or the CDK.
func updateCallerSettings(inv *invocation, action string, opt *update.Options) error {
	hasSource, hasChannel, hasCDK := inv.isSet("source"), inv.isSet("channel"), inv.isSet("cdk-dpapi")
	if hasChannel && action == "recover" {
		return errs.New(errs.Usage, "--channel 不能和 recover 一起用").WithAdvice(findCommand("update").usageAdvice())
	}
	if (hasSource || hasCDK) && action == "recover" {
		return errs.New(errs.Usage, "--source、--cdk-dpapi 不能和 recover 一起用").WithAdvice(findCommand("update").usageAdvice())
	}
	if hasSource {
		s, err := update.CheckSource(strings.ToLower(strings.TrimSpace(inv.strOpt("source"))))
		if err != nil {
			return err
		}
		opt.Source = s
	}
	if hasChannel {
		s, err := update.CheckChannel(strings.ToLower(strings.TrimSpace(inv.strOpt("channel"))))
		if err != nil {
			return err
		}
		opt.Channel = s
	}
	if hasCDK {
		cdk, err := update.CallerCDK(inv.strOpt("cdk-dpapi"))
		if err != nil {
			return err
		}
		opt.CDK = &cdk
	}
	return nil
}

// installHandoff is `update install` for the manager's 更新 (update/handoff.go): wait for the manager (afterPID) to exit,
// install, then, with reopen, leave the result for the manager and start it again whatever happened, so the user is
// never left without a manager.
func installHandoff(c *cmdCtx, r *root.Root, u *update.Updater, afterPID int, reopen string, args []string, id update.HandoffID) (*update.Status, error) {
	var st *update.Status
	var err error
	waitCtx := c.ctx
	var guard *update.HandoffGuard
	if reopen != "" {
		guard, err = update.BeginHandoff(r, id)
		if err != nil {
			// Another owner must not get an extra restart or result from us.
			return u.Status(), err
		}
		defer guard.Close()
		var cancel context.CancelFunc
		waitCtx, cancel = guard.WaitContext(c.ctx)
		defer cancel()
	}
	if afterPID > 0 {
		c.log.Infof("等管理器（pid %d）退出", afterPID)
		if !c.deps.waitExit(waitCtx, afterPID, update.AfterPIDWait) {
			st = u.Status()
			err = errs.Newf(errs.Busy, "管理器在 %d 秒内未退出，新版没有换上", int(update.AfterPIDWait/time.Second)).WithOutput(fmt.Sprintf("pid=%d", afterPID)).
				WithAdvice("关掉管理器窗口后再在「设置」里点「更新」；下载好的新版留着，不用重新下载")
		}
	}
	if waitCtx.Err() != nil || guard != nil && guard.Canceled() {
		// The manager stayed and canceled its own hand-off. Nothing was swapped,
		// and no restart should reopen a window or publish an obsolete result.
		return u.Status(), errs.Wrap(errs.Canceled, context.Canceled, "已取消更新交接，新版没有换上")
	}
	if err == nil {
		if reopen != "" {
			st, err = c.deps.updateHandoff(c.ctx, u)
		} else {
			st, err = c.deps.updateInstall(c.ctx, u)
		}
	}
	if reopen != "" {
		if serr := update.SaveHandoff(r, update.NewHandoffResult(id, st, err, time.Now())); serr != nil {
			c.log.Warnf("无法保存本次更新结果")
			c.log.Infof("%s", errs.LogText(serr))
		}
		guard.Close() // a restart can take the gate, including result forwarding
		args = append(args, update.HandoffArg, string(id))
		if rerr := c.deps.reopen(reopen, args); rerr != nil {
			update.TakeHandoff(r, id, time.Now())
			c.log.Warnf("更新结束后未能重新打开管理器")
			c.log.Infof("%s: %s", reopen, errs.LogText(rerr))
		} else {
			c.log.Infof("已重新打开管理器")
		}
	}
	return st, err
}

func formatUpdateStatus(w io.Writer, r *update.Status) {
	cur := "未知"
	if r.CurrentVersion != "" {
		cur = strings.TrimPrefix(r.CurrentVersion, "v")
	}
	if r.CurrentBuild != "" && r.CurrentBuild != strings.TrimPrefix(r.CurrentVersion, "v") {
		cur += "（" + r.CurrentBuild + "）"
	}
	fmt.Fprintf(w, "ModAVD：%s，根目录 %s\n", cur, r.Root)
	src := "GitHub"
	if r.Source == update.SourceMirrorChyan {
		src = "Mirror 酱（CDK " + map[bool]string{true: "已填", false: "没填，只能从 GitHub 下载"}[r.CDKSet] + "）"
	}
	fmt.Fprintf(w, "更新源：%s\n", src)
	if r.Channel == update.ChannelBeta {
		fmt.Fprintln(w, "更新通道：预览版")
	}
	if !r.Updatable {
		fmt.Fprintf(w, "不能更新：%s\n", r.NotUpdatableReason)
	}
	if r.Checked && r.LatestVersion != "" {
		fmt.Fprintf(w, "最新版本：%s（%s）\n", strings.TrimPrefix(r.LatestVersion, "v"), r.LatestSource)
	}
	if r.PreparedVersion != "" {
		fmt.Fprintf(w, "已下载并核对好、待安装：%s\n", strings.TrimPrefix(r.PreparedVersion, "v"))
	}
	if r.Recovered != "" {
		fmt.Fprintln(w, r.Recovered)
	}
	for _, n := range r.Notices {
		fmt.Fprintln(w, n)
	}
	if r.Message != "" {
		fmt.Fprintln(w, r.Message)
	}
	if r.Advice != "" {
		fmt.Fprintln(w, r.Advice)
	}
}
func runMCP(c *cmdCtx) (any, error) {
	r, rerr := c.deps.resolveRoot(c.inv.root)
	if rerr != nil {
		c.log.Warnf("没找到根目录：%s（之后每次调用工具时再找）", errs.As(rerr).Error())
	} else {
		c.log.Infof("MCP 服务已就绪，根目录 %s", r.Dir)
	}
	var mu sync.Mutex
	// An update of the root this program belongs to asks the server to exit (ModAVD/ModAVD#461).
	exe, _ := os.Executable()
	opt := mcp.Options{
		Version: buildinfo.Version,
		Log:     c.log,
		Exit:    update.WatchMCPExit(c.ctx, exe),
		NewManager: func(log *logx.Logger) (*emu.Manager, error) {
			mu.Lock()
			defer mu.Unlock()
			if r == nil {
				var err error
				if r, err = c.deps.resolveRoot(c.inv.root); err != nil {
					r = nil
					return nil, err
				}
			}
			return emu.New(r, log), nil
		},
	}
	if err := c.deps.serveMCP(c.ctx, c.stdin, c.stdout, opt); err != nil {
		return nil, err
	}
	return rawExit(0), nil
}

func runHelp(c *cmdCtx) (any, error) {
	if len(c.inv.pos) == 0 {
		return helpAll(), nil
	}
	cmd := findCommand(c.inv.pos[0])
	if cmd == nil {
		if err := removedError(c.inv.pos[0]); err != nil {
			return nil, err
		}
		return nil, errs.Newf(errs.Usage, "未知命令 %s", c.inv.pos[0]).WithAdvice(helpAdvice)
	}
	return helpFor(cmd), nil
}

const globalUsage = "modavd [--root <目录>] [--json] [--quiet] [--verbose] <命令> [参数]"

func entryOf(c *command) HelpEntry { return commandHelp(c, thisHost()) }

func helpAll() *HelpResult {
	r := &HelpResult{Usage: globalUsage, Commands: []HelpEntry{}, all: true}
	h := thisHost()
	for _, c := range commands {
		if c.listed(h) {
			r.Commands = append(r.Commands, commandHelp(c, h))
		}
	}
	return r
}

func helpFor(c *command) *HelpResult {
	return &HelpResult{Usage: globalUsage, Commands: []HelpEntry{entryOf(c)}}
}

func runDeviceOptions(c *cmdCtx) (any, error) {
	i, m, err := c.indexAndManager()
	if err != nil {
		return nil, err
	}
	return m.DeviceOptions(c.ctx, i)
}
