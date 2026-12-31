// Package instsettings is the instance's own settings file, <root>\avd\mas_<i>.avd\modavd.toml (ModAVD/ModAVD#491):
// advanced switches a person edits by hand, with a comment on each. It lives in the instance's folder, so copying an
// instance copies it and deleting one deletes it. mas-avd.json keeps what the manager itself maintains and what the
// manager's pages and `modavd set` change; the app root switch is also editable in the UI and CLI.
//
// Every switch is "auto" unless the person pins it: a switch not written, or written "auto", follows what this version
// of ModAVD recommends (option.auto, one place per switch in the table below), and a later version may recommend
// something else without touching anyone's file. Only true / false (one of the fixed values of a string switch, a list
// of one's own for a list) pins a switch, the recommended value written out included.
//
// Each start reads it once (Load): a switch's environment variable when set (non-empty), not auto and understood
// (1 / 0, also on / off, true / false, yes / no) wins, then the file, then auto. A variable set to auto (any case) is
// as if unset. A file that is broken in any way never stops a start: a syntax error makes the whole file count as
// absent (all auto), an unknown switch or value only that line, and each is one warning naming the line. An
// environment variable whose value is not understood is not used (one warning naming the variable). A warning never
// repeats what the person wrote (the line, a name, a value): it can end up in the manager's log and the problem report,
// and a hand-edited file may hold anything. It names the line, our own switch or table name where it is a known one,
// the kind of error and the fix.
//
// An existing file is completed at each start before it is read (Complete, ModAVD/ModAVD#572): the switches of the
// template it does not mention yet are added as comments at the end of the table they belong to (a table the file has
// not got is added at its end), so an old file shows the new switches too; nothing the person wrote is changed.
//
// A switch is one entry of options: the template, the parser, what auto stands for and the summary of what is pinned
// all come from there, so the next one is an entry plus a field. A switch is a boolean, a string out of a fixed set,
// a private HTTPS probe URL, or a list of package names (bridge_games, ModAVD/ModAVD#506; ndk_fast_sigsegv, ModAVD/ModAVD#488; ndk_direct_chain,
// ModAVD/ModAVD#489).
package instsettings

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"

	"github.com/pelletier/go-toml/v2"
	"github.com/pelletier/go-toml/v2/unstable"

	"modavd/internal/engine"
	"modavd/internal/errs"
	"modavd/internal/hostdns"
	"modavd/internal/root"
)

// FileName is the file in the instance's folder.
const FileName = "modavd.toml"

// Path is the settings file of the instance whose folder is dir.
func Path(dir string) string { return filepath.Join(dir, FileName) }

// EffectiveFileName is the tidied version of the file in a problem report (Summary).
const EffectiveFileName = FileName + ".effective.txt"

// The switches' keys, section.name as written in the file.
const (
	KeyWHPXKernelIRQChip = "emulator.whpx_kernel_irqchip"
	KeyNextHostComposer  = "emulator.next_host_composer"
	KeyNextSystemGPUMem  = "emulator.next_system_gpu_memory"
	KeyNextGPUCheck      = "emulator.next_gpu_check"
	KeyNextCPUXSave      = "emulator.next_cpu_xsave"
	KeyNextCPUInvTSC     = "emulator.next_cpu_invariant_tsc"
	KeyNextGPULowLat     = "emulator.next_gpu_low_latency"
	KeyNextWindowGPU     = "emulator.next_window_gpu"
	KeyNextTexCompress   = "emulator.next_texture_compression"
	KeyNextRenderMode    = "emulator.next_render_mode"
	KeyNextGraphics      = "emulator.next_graphics_backend"
	KeyNextDNS           = "emulator.next_dns"
	KeyResolution        = "emulator.resolution"
	KeySyncIO            = "emulator.sync_io"
	KeyCCDAffinity       = "host.ccd_affinity"
	KeyQoSBoost          = "host.qos_boost"
	KeyDataPrefetch      = "host.data_prefetch"
	KeyDownloadDisk      = "guest.download_disk"
	KeyResourceWatch     = "guest.resource_watch"
	KeyBridgeGames       = "guest.bridge_games"
	KeyNDKFastSigsegv    = "guest.ndk_fast_sigsegv"
	KeyNDKDirectChain    = "guest.ndk_direct_chain"
	KeyGfxWatchdogPatch  = "guest.gfx_watchdog_patch"
	KeyNDKTablePatch     = "guest.ndk_table_patch"
	KeyNextKernelSU      = "guest.next_kernelsu"
	KeyNextLinkerAlias   = "guest.next_linker_alias"
	KeyNextTranslator    = "guest.next_translator"
	KeyNextBalloon       = "guest.next_balloon"
	KeyNextMinitouch     = "guest.next_minitouch"
	KeyNextWiFi          = "guest.next_wifi"
	KeyNextControl       = "guest.next_control"
	KeyNextAppRoot       = "guest.next_app_root"
	KeyNextSoCMaker      = "guest.next_soc_manufacturer"
	KeyNextSoCModel      = "guest.next_soc_model"
	KeyNextGLVendor      = "guest.next_gl_vendor"
	KeyNextGLRenderer    = "guest.next_gl_renderer"
	KeyNextInstaller     = "guest.next_installer"
	KeyLaunchPrefetch    = "guest.launch_prefetch"
	KeyBakeLibPatches    = "guest.bake_lib_patches"

	KeyCaptivePortalHTTPSURL = "guest.captive_portal_https_url"
)

// AutoValue is what a switch is written as (in quotes in the file, as is in its variable) to follow this version's
// recommendation; not writing it at all is the same.
const AutoValue = "auto"

// BridgeGamesEnv is the variable of bridge_games: package names separated by commas, 0 for none, or auto.
const BridgeGamesEnv = "MODAVD_BRIDGE_GAMES"

// bridgeGamesAuto is what bridge_games' auto stands for, joined: the games the execution bridge is for in this version
// (ModAVD/ModAVD#506), the same as the list built into the bridge. Onmyoji's 7 channel packages and Ruyuan's China
// server only start with it (their hardening calls arm64 hooks from native code); Ruyuan also for its protection of
// the translation layer's locks across a fork its ARM code makes itself. Arknights is not on it (12-11: pretranslation
// saved it no time, and it was never seen to fork); a list of package names can add it.
const bridgeGamesAuto = "com.netease.onmyoji,com.netease.onmyoji.wyzymnqsd_cps,com.netease.onmyoji.bili," +
	"com.netease.onmyoji.huawei,com.netease.onmyoji.nearme.gamecenter,com.netease.onmyoji.vivo,com.tencent.tmgp.yys.zqb," +
	"com.lingxigames.yuan.cn"

// NDKFastSigsegvEnv is the variable of ndk_fast_sigsegv: package names separated by commas, 0 for none (it then also
// empties the file's list and the recommended one), or auto (as if unset).
const NDKFastSigsegvEnv = "MODAVD_NDK_FAST_SIGSEGV"

// ndkFastSigsegvAuto is what ndk_fast_sigsegv's auto stands for, joined: Arknights, official and Bilibili servers
// (ModAVD/ModAVD#488: home screen 8 % sooner with 15 % less game CPU on a loaded host, a full round of daily tasks with
// no hang or crash on the official server; the Bilibili server is the same game, not tested on its own).
const ndkFastSigsegvAuto = "com.hypergryph.arknights,com.hypergryph.arknights.bilibili"

// NDKDirectChainEnv is the variable of ndk_direct_chain: package names separated by commas, 0 for none, or auto.
const NDKDirectChainEnv = "MODAVD_NDK_DIRECT_CHAIN"

// ndkDirectChainAuto is what ndk_direct_chain's auto stands for, joined: Arknights, official and Bilibili servers
// (ModAVD/ModAVD#489: on the official server the chainer at stage 3 ran to the home screen and on, with clean counters
// and the cold start unchanged within the noise; the frame CPU of the home screen 11-12 % lower with the same change
// made by hand. The Bilibili server is the same game, not tested on its own).
const ndkDirectChainAuto = "com.hypergryph.arknights,com.hypergryph.arknights.bilibili"

// MaxPackageLen is the longest package name the list takes: the bridge shim reads the package out of the app's
// code-cache path into 128 bytes.
const MaxPackageLen = 127

// The values of whpx_kernel_irqchip.
const (
	IRQChipAuto = AutoValue
	IRQChipOn   = "on"
	IRQChipOff  = "off"
)

// IRQChipEnv is the emulator's own variable for the local APIC under WHPX (ModAVD/ModAVD#487): 2 forces it into the
// hypervisor, 0 keeps it in QEMU, unset leaves it to the emulator (Windows 11 yes, Windows 10 no). The manager always
// sets it on Windows (EmulatorEnv), so auto means the hypervisor on Windows 10 too. modavd's own environment reaches
// the emulator as it is, so when it is set the file's value is not used.
const IRQChipEnv = "ANDROID_EMU_WHPX_KERNEL_IRQCHIP"

// Settings is what a start goes by: each field the value in effect, auto already resolved. The zero value is not
// the recommendation: use Defaults or Load.
type Settings struct {
	WHPXKernelIRQChip string // auto | on | off (auto is resolved by EmulatorEnv)
	SyncIO            bool
	CCDAffinity       string
	QoSBoost          bool
	DataPrefetch      bool
	DownloadDisk      bool
	ResourceWatch     bool
	// BridgeGames are the packages the execution bridge is for (ModAVD/ModAVD#506): every other app runs as without
	// it. In the order written, each once; nil: none
	BridgeGames []string
	// NDKFastSigsegv are the packages whose processes run the ARM translation layer without accurate-sigsegv
	// (ModAVD/ModAVD#488), in the order written, each once; nil: none
	NDKFastSigsegv []string
	// NDKDirectChain are the packages whose processes get the translation layer's direct chaining (ModAVD/ModAVD#489,
	// the execution bridge's chainer), in the order written, each once; nil: none
	NDKDirectChain []string
	// GfxWatchdogPatch mounts the guest graphics library without gfxstream's watchdog thread
	GfxWatchdogPatch bool
	// NDKTablePatch mounts the ARM translation layer variant with the smaller second-level translation table
	NDKTablePatch bool
	// LaunchPrefetch replays the last-played game's start-up reads into the guest page cache after a boot
	LaunchPrefetch  bool
	NextKernelSU    string
	NextLinkerAlias bool
	NextTranslator  string
	// NextInstaller is the package installer of a Windows new-engine Google Play instance: installerx | stock
	NextInstaller string
	// HostGPU is the physical Vulkan GPU for this instance, or auto. It is
	// file-only: no manager or emulator environment variable replaces it.
	HostGPU          string
	NextBalloon      string
	NextMinitouch    string
	NextWiFi         string
	NextControl      string // a way to shut down that does not need adb: on | off
	NextHostComposer string
	// NextSystemGPUMemory lets the guest take graphics memory from ordinary system memory too: on | off
	NextSystemGPUMemory string
	// NextGPUCheck keeps the new engine's own check of the graphics card and driver before a start: on | off
	NextGPUCheck string
	// on | off, passed to the engine or its window (nextEnv)
	NextCPUXSave, NextCPUInvariantTSC, NextGPULowLatency, NextWindowGPU, NextTextureCompression string
	NextAppRoot                                                                                 bool
	// NextRenderMode: auto (config.ini's hw.gpu.mode) | hardware | software (avd.Instance.GPUMode)
	NextRenderMode string
	// NextGraphicsBackend: vulkan | opengl (avd.Instance.GraphicsChoice)
	NextGraphicsBackend string
	// The CPU and GPU names Android reports, "" when not set here (avd.Instance.DeviceNames)
	NextSoCManufacturer, NextSoCModel, NextGLVendor, NextGLRenderer string
	// NextDNS is where Android's names are looked up: auto (hostdns decides at each start) | off (the engine reads the
	// computer's list itself) | up to 4 addresses separated by commas
	NextDNS string
	// Resolution is the display's size: auto (config.ini's) | WxH (FormatResolution)
	Resolution string
	// BakeLibPatches writes the guest library patches into the overlay of an instance with a writable system image
	BakeLibPatches bool
	// CaptivePortalHTTPSURL is an explicitly pinned URL; "" (auto) leaves the probe to the manager: the guest's own
	// setting stays, and a Windows new-engine Play guest without one switches only when the stock probe fails.
	CaptivePortalHTTPSURL string

	engine     engine.Kind       // whose switches Fixed, Describe and Summary speak of (BootSettings, Summary)
	origins    map[string]origin // by key; a key that is not there is auto
	invalid    map[string]int    // by key: line of a value that was written but not understood
	unreadable bool              // the file exists but could not be read or parsed as a whole: every value is the default
}

// Unreadable reports that the settings file exists but could not be read, or did not parse as a whole: every value
// is this version's recommendation then, not what the person wrote. A caller about to act on an "off" (revoke
// something, restart an instance) must not take that fallback for a choice.
func (s Settings) Unreadable() bool { return s.unreadable }

// Invalid reports an unrecognized value (or a likely typo in next_app_root): the value in effect is
// this version's recommendation, not the person's choice (the file as a whole was readable). A caller about to act
// on an "off" (revoke something, restart an instance) must not take that fallback for a choice either.
func (s Settings) Invalid(key string) bool { _, ok := s.invalid[key]; return ok }

// Source is where a switch's value came from.
type Source int

const (
	// Auto: not written, written "auto", or its variable set to auto: what this version recommends (option.auto)
	Auto Source = iota
	// File: pinned in the file (true / false, a fixed value, a list)
	File
	// Env: pinned by the switch's environment variable
	Env
)

type origin struct {
	source Source
	text   string // Env: NAME=value as set; File: the value as written
	line   int    // File: its line
}

// option is one switch: a boolean, a string out of values, an HTTPS probe URL, or a list of package names.
type option struct {
	key    string
	env    string   // the environment variable that wins over the file
	values []string // the allowed values of a string switch (AutoValue among them)
	// privateHTTPSURL is file-only: its pinned value is not emitted by Origin, Fixed, or Summary.
	privateHTTPSURL bool
	// dnsServers: besides values, the switch takes DNS server addresses separated by commas (hostdns.ParseList).
	dnsServers bool
	// displaySize: besides values, the switch takes a size (ParseResolution).
	displaySize bool
	// deviceName: a CPU or GPU name (ValidDeviceName); file-only, and like privateHTTPSURL its value is never shown.
	deviceName bool
	// list: a list of package names, written in the file as an array of strings and kept here as one string, the names
	// joined by commas ("" for none); the variable holds them separated by commas, 0 for none
	list bool
	// auto is what auto stands for in this version, as a pinned value would be written: true / false, one of values
	// (a string switch whose own value auto is resolved later: AutoValue), or the joined list. This is the one place to
	// change a recommendation; nobody's file needs to change with it.
	auto string
	// autoZh / autoEn say in words what auto is now, for the template and the summary; empty for a boolean (开 / 关)
	autoZh, autoEn string
	zh, en         string // the comment above it in the template: what it does, when to pin it
	// nextZh / nextEn replace zh / en in a new-engine instance's template (empty: the same).
	nextZh, nextEn string
	// passThrough: the variable belongs to the emulator, which inherits it as is; when it is set the switch counts as
	// auto here and its value is the emulator's business. Otherwise a boolean's variable takes 1 / 0 (also on / off,
	// true / false, yes / no; any case, spaces around), a list's package names, auto is as if unset, and any other
	// value is not used.
	passThrough bool
	// classicOnly: the new engine does not read it. Its template leaves the switch out, and the start's log and the
	// problem report say that a written value has no effect there.
	classicOnly bool
	field       func(s *Settings) any // *bool, *string or *[]string
}

// systemGPUMemoryAuto is what next_system_gpu_memory's auto stands for on this host.
var systemGPUMemoryAuto = systemGPUMemoryAutoFor(engine.Next.Runtime().Process)

// The launcher hides this memory from the guest on AMD because KVM may fail to map it.
func systemGPUMemoryAutoFor(p engine.ProcessModel) platformAuto {
	if p == engine.WindowsNextProcess {
		return platformAuto{"on", "开"}
	}
	return platformAuto{"off", "关"}
}

// translatorAuto is what next_translator's auto stands for on this host.
var translatorAuto = translatorAutoFor(engine.Next.Runtime().Process)

type platformAuto struct{ value, name string }

func translatorAutoFor(p engine.ProcessModel) platformAuto {
	if p == engine.WindowsNextProcess || p == engine.LinuxNextProcess {
		return platformAuto{"digitalis", "Digitalis"}
	}
	return platformAuto{"google", "Google"}
}

// The words the four CPU and GPU names share.
const (
	deviceNameZh = "只改名称，不改变性能；游戏按名称决定能选哪些画质时才需要改。需要 Google Play 镜像和 KernelSU，Linux 上还要明确写 next_kernelsu = \"on\"。" +
		"也可以在实例设置的「机型」里改。下次冷启动生效。"
	deviceNameEn = "Only the name changes, not the performance; it matters when a game offers graphics settings by that name. Requires a Google Play image and KernelSU, " +
		"on Linux also next_kernelsu = \"on\" written out. Can also be changed under Device profile in the instance settings. Takes effect on the next cold boot."
	deviceNameAutoZh = "config.ini 里有旧版保存的名称就沿用，没有就是安卓自己的名称"
	deviceNameAutoEn = "the name an earlier version saved in config.ini if there is one, otherwise Android's own name"
)

var options = []option{
	{
		key: KeyWHPXKernelIRQChip, env: IRQChipEnv, values: []string{IRQChipAuto, IRQChipOn, IRQChipOff}, auto: IRQChipAuto,
		autoZh: "交给虚拟化层，Windows 10、11 都交", autoEn: "hand it to the hypervisor, on Windows 10 and 11 alike",
		zh: "把本地 APIC 交给 Windows 的虚拟化层，开机和游戏加载时 CPU 占用更低（只在 Windows 上）。" +
			"on：交（Windows 10、11 都交）；off：不交，留在模拟器里。开不了机、卡住或游戏异常时改成 off。",
		en: "Hands the local APIC to the Windows hypervisor, which lowers CPU use while starting and loading games " +
			"(Windows only). on: hand it over (Windows 10 and 11 alike); off: keep it in the emulator. " +
			"Set off if the instance does not start, hangs or a game misbehaves.",
		// the variable reaches the emulator as is: what it means is the emulator's business, auto here means "not ours"
		passThrough: true,
		// The new QEMU does not read the variable, and its launcher does not pass it on.
		classicOnly: true,
		field:       func(s *Settings) any { return &s.WHPXKernelIRQChip },
	},
	{
		key: KeySyncIO, env: "MODAVD_SYNC_IO", auto: "true",
		zh: "开机带两个读写参数（-global virtio-blk-pci.ioeventfd=off 和空闲状态表），游戏下载这类小块写盘快得多（只在 Windows 上）。" +
			"只在排查读写问题、做对比时改成 false。",
		en: "Starts with two disk I/O arguments (-global virtio-blk-pci.ioeventfd=off and the idle state table), which make " +
			"small synchronous writes such as game downloads much faster (Windows only). Set false only to look into a " +
			"disk problem or to compare.",
		// The new engine's launcher sets ioeventfd=off itself on every Windows start (goldfish launch_qemu.cc,
		// VirtioIoeventfdConfig), and NextArgs passes no QEMU arguments of ours, so no idle state table: what the table
		// is worth there has not been measured (ModAVD/ModAVD#821).
		classicOnly: true,
		field:       func(s *Settings) any { return &s.SyncIO },
	},
	{
		key: KeyCCDAffinity, values: []string{AutoValue, "off", "balanced"}, auto: AutoValue,
		autoZh: "沿用开机时的进程调度", autoEn: "keep the default process scheduling at boot",
		zh:    "Windows 和 Linux 新引擎、多组三级缓存的 AMD 主机。off 交给系统，balanced 按负载调度虚拟核，指定组号写成字符串（如 \"0\"）。切换默认策略后请冷启动。",
		en:    "Windows and Linux Next on AMD with multiple L3 groups. Use off for OS scheduling, balanced for load-based vCPU placement or a quoted group ID such as \"0\". Cold boot when switching to or from the default.",
		field: func(s *Settings) any { return &s.CCDAffinity },
	},
	{
		key: KeyQoSBoost, env: "MODAVD_QOS_BOOST", auto: "true",
		zh: "不让 Windows 给 qemu 降速（EcoQoS：放到能效核、降频），无头和在后台的实例也全速跑（只在 Windows 上）。" +
			"想让后台实例省电、少占性能核时改成 false。",
		en: "Keeps Windows from slowing qemu down (EcoQoS: efficiency cores, lower clocks), so headless and background " +
			"instances run at full speed (Windows only). Set false to let background instances save power.",
		field: func(s *Settings) any { return &s.QoSBoost },
	},
	{
		key: KeyDataPrefetch, env: "MODAVD_DATA_PREFETCH", auto: "true",
		zh: "开机时在后台把实例数据盘文件（userdata-qemu.img.qcow2）的前 2 GB 顺序读一遍、放进 Windows 的文件缓存，" +
			"目的是缓存是冷的时候开机少等磁盘（冷缓存下的收益还没实测）；只读，不改文件，可用内存不到 4 GB 时不读（只在 Windows 上）。" +
			"觉得开机时磁盘太忙、内存不够时改成 false。",
		en: "While the instance starts, reads the first 2 GB of the instance's data disk file (userdata-qemu.img.qcow2) " +
			"front to back in the background to put it into the Windows file cache, so that a boot with a cold cache waits less " +
			"for the disk (the gain with a cold cache has not been measured). Read-only, the file is not changed; skipped when less than 4 GB of memory is available (Windows only). " +
			"Set false if the disk is too busy or memory too short during a boot.",
		nextZh: "新引擎开机时在后台顺序读取 userdata.img.qcow2 的前 2 GB，放进 Windows 文件缓存。可用内存不到 4 GB 时跳过。新建过程中的立即重启默认跳过，设为 true 可保留。设为 false 关闭预读。",
		nextEn: "At startup, the new engine reads the first 2 GB of userdata.img.qcow2 sequentially into the Windows file cache in the background. Skipped when less than 4 GB of memory is available. The immediate restart during creation skips this by default. Set true to keep it or false to disable prefetch.",
		field:  func(s *Settings) any { return &s.DataPrefetch },
	},
	{
		key: KeyDownloadDisk, env: "MODAVD_DL_DISK", auto: "true",
		zh: "明日方舟、终末地的下载目录放在单独的下载盘上，下载快得多（只在 Windows 上）。" +
			"怀疑下载出问题和它有关时改成 false：下次开机把没下完的搬回原来的目录、删掉下载盘。",
		en: "Puts the download folders of Arknights and Arknights: Endfield on a download disk of their own, which makes " +
			"downloads much faster (Windows only). Set false if a download problem may come from it: the next start " +
			"moves unfinished downloads back and deletes the disk.",
		field: func(s *Settings) any { return &s.DownloadDisk },
	},
	{
		key: KeyResourceWatch, env: "MODAVD_RES_WATCH", auto: "true",
		zh: "客体里监视明日方舟的资源文件，游戏报资源加载失败时把当时的情况写进日志，问题包会带上；只读，不改游戏文件（只在 Windows 上）。" +
			"不想要它时改成 false。",
		en: "Watches Arknights' resource files in the guest and logs what they held when the game fails to load them; " +
			"the problem report carries that log. Read-only, the game's files are not changed (Windows only). " +
			"Set false if you do not want it.",
		field: func(s *Settings) any { return &s.ResourceWatch },
	},
	{
		key: KeyBridgeGames, env: BridgeGamesEnv, list: true, auto: bridgeGamesAuto,
		autoZh: "阴阳师（7 个渠道包）、如鸢国服",
		autoEn: "Onmyoji (7 channel packages), Ruyuan China server",
		zh: "执行桥只对这些游戏（写包名）生效，别的应用和没装执行桥一样。阴阳师各渠道包、如鸢国服要靠它才开得了；" +
			"如鸢加进来也是为了它给转译层加的 fork 保护。自己写的名单整个替换推荐名单，要留着的游戏也要写上：" +
			"去掉阴阳师、如鸢，它们就开不了。实例要带执行桥（默认带）。",
		en: "The execution bridge works for these games (package names) only; every other app runs as without it. " +
			"The Onmyoji channel packages and the China server of Ruyuan only start with it; Ruyuan is also on " +
			"it for the fork protection it adds to the translation layer. A list of your own replaces the recommended " +
			"one as a whole, so write the games to keep too: without it Onmyoji and Ruyuan do not start. Needs the " +
			"execution bridge (installed by default).",
		field: func(s *Settings) any { return &s.BridgeGames },
	},
	{
		key: KeyNDKFastSigsegv, env: NDKFastSigsegvEnv, list: true, auto: ndkFastSigsegvAuto,
		autoZh: "明日方舟官服、B 服", autoEn: "Arknights, official and Bilibili servers",
		zh: "这些游戏（写包名）关掉 ARM 转译层的 accurate-sigsegv：NEON、浮点多的代码快不少，CPU 吃紧的机器上加载更快。" +
			"有的游戏靠 SIGSEGV 恢复执行，关掉后会卡死，只加验证过的游戏；写进去的游戏卡死、闪退就把它删掉。实例要带执行桥（默认带）。",
		en: "These games (package names) run the ARM translation layer without accurate-sigsegv: code heavy in NEON and " +
			"floating point runs much faster, and games load faster on a busy CPU. Some games resume after SIGSEGV and " +
			"hang without it, so add only games checked to work, and remove a game that hangs or crashes. Needs the " +
			"execution bridge (installed by default).",
		field: func(s *Settings) any { return &s.NDKFastSigsegv },
	},
	{
		key: KeyNDKDirectChain, env: NDKDirectChainEnv, list: true, auto: ndkDirectChainAuto,
		autoZh: "明日方舟官服、B 服", autoEn: "Arknights, official and Bilibili servers",
		zh: "这些游戏（写包名）打开 ARM 转译层的直接链接：优化过的代码块之间直接跳转，少一次查表，进游戏以后每帧少用一些 CPU。" +
			"只加验证过的游戏；写进去的游戏卡死、闪退就把它删掉。改了要下次开机才生效。实例要带执行桥（默认带）。",
		en: "These games (package names) get the ARM translation layer's direct chaining: optimized code blocks jump " +
			"straight to each other instead of through a table lookup, so a game uses a bit less CPU per frame. Add only " +
			"games checked to work, and remove a game that hangs or crashes. A change takes effect at the next start of " +
			"the instance. Needs the execution bridge (installed by default).",
		field: func(s *Settings) any { return &s.NDKDirectChain },
	},
	{
		key: KeyGfxWatchdogPatch, env: "MODAVD_GFX_WD_PATCH", auto: "true",
		zh: "给客体图形库打补丁，关掉每个用 GL / Vulkan 的进程里的看门狗线程（它只打日志），游戏少占 1–5 % 单核（只对 x86_64 实例）。" +
			"要看客体日志里「图形调用等宿主超过 5 秒」的记录、或者怀疑这个补丁出了问题时改成 false。",
		en: "Patches the guest graphics library so that GL / Vulkan processes run without its watchdog thread (it only " +
			"writes logs); games use 1–5 % of a core less (x86_64 instances only). Set false to get its \"graphics call " +
			"waited over 5 s for the host\" lines in the guest log back, or if the patch may cause a problem.",
		// No patched graphics library for the API 37 image (guestpatch.ForImage, PlayLibraries).
		classicOnly: true,
		field:       func(s *Settings) any { return &s.GfxWatchdogPatch },
	},
	{
		key: KeyNDKTablePatch, env: "MODAVD_NDK_TABLE_PATCH", auto: "true",
		zh: "把经典引擎 x86_64 实例的 ARM 二级翻译表缩到四分之一，每个游戏进程实测少占约 90–230 MB。游戏崩溃、卡住或算错时可改成 false。",
		en: "Shrinks ARM second-level translation tables to a quarter on classic x86_64 instances, saving about 90–230 MB " +
			"per game process in tests. Set false if games crash, hang or misbehave.",
		classicOnly: true,
		field:       func(s *Settings) any { return &s.NDKTablePatch },
	},
	{
		key: KeyNextHostComposer, values: []string{AutoValue, "on", "off"}, auto: "on", autoZh: "开", autoEn: "on",
		zh:    "新引擎默认由宿主拼合画面。排查花屏时可设为 off，让客体完成合成；下次冷启动生效。",
		en:    "The next engine uses host composition by default. To investigate display corruption, set off to compose in Android. Takes effect on the next cold boot.",
		field: func(s *Settings) any { return &s.NextHostComposer },
	},
	{
		key: KeyNextSystemGPUMem, values: []string{AutoValue, "on", "off"},
		auto: systemGPUMemoryAuto.value, autoZh: systemGPUMemoryAuto.name, autoEn: systemGPUMemoryAuto.value,
		zh: "显存用满后，让游戏继续借用电脑内存（只影响 AMD 显卡，核显上最有用）。Windows 上默认开，Linux 上默认关，因为 KVM 可能映射不了这部分内存。" +
			"出现花屏或闪退时可改成 off 对比；下次冷启动生效。",
		en: "Let games use more system memory once graphics memory is full (AMD graphics only, most useful on integrated ones). " +
			"On by default on Windows. Off on Linux, where KVM may fail to map this memory. If the picture breaks or games crash, " +
			"set off to compare. Takes effect on the next cold boot.",
		field: func(s *Settings) any { return &s.NextSystemGPUMemory },
	},
	{
		key: KeyNextGPUCheck, values: []string{AutoValue, "on", "off"}, auto: "on", autoZh: "开", autoEn: "on",
		zh: "开机前检查显卡和驱动够不够新，不够就不开机。显卡更新驱动也达不到要求（比如第 6–10 代 Intel 核显）、又想试试显卡加速时，" +
			"可改成 off 跳过检查；画面可能花屏，游戏可能闪退，不行就改回来。下次开机生效。",
		en: "Checks before a start that the graphics card and its driver are new enough, and refuses to start otherwise. If even the " +
			"latest driver of your card does not meet the requirement (for example Intel graphics of the 6th to 10th generation) and " +
			"you want to try graphics acceleration anyway, set off to skip the check. The picture may break and games may crash; " +
			"set it back if so. Takes effect at the next start.",
		field: func(s *Settings) any { return &s.NextGPUCheck },
	},
	{
		key: KeyNextCPUXSave, values: []string{AutoValue, "on", "off"}, auto: "on", autoZh: "开", autoEn: "on",
		zh:    "只影响 Windows 10 加 AMD 处理器的电脑。更新 ModAVD 后开不了机时，改成 off 再试。下次开机生效。",
		en:    "Only matters on Windows 10 with an AMD processor. If instances stop starting after an update of ModAVD, set off and try again. Takes effect at the next start.",
		field: func(s *Settings) any { return &s.NextCPUXSave },
	},
	{
		key: KeyNextCPUInvTSC, values: []string{AutoValue, "on", "off"}, auto: "on", autoZh: "开", autoEn: "on",
		zh:    "Windows 10 加 AMD 处理器更新后开不了机，把 next_cpu_xsave 改成 off 还是不行时，把这个也改成 off。关掉后安卓整体可能变慢，没用就改回来。下次开机生效。",
		en:    "If instances on Windows 10 with an AMD processor still do not start after next_cpu_xsave is off, set this off too. Android as a whole may get slower with it off, so set it back if it does not help. Takes effect at the next start.",
		field: func(s *Settings) any { return &s.NextCPUInvariantTSC },
	},
	{
		key: KeyNextGPULowLat, values: []string{AutoValue, "on", "off"}, auto: "on", autoZh: "开", autoEn: "on",
		zh:    "让画面指令更快送到显卡，多用一点 CPU。部分游戏卡顿或画面不对时，改成 off 对比。下次开机生效。",
		en:    "Hands drawing commands to the graphics card sooner, for a little more CPU. If some games stutter or look wrong, set off to compare. Takes effect at the next start.",
		field: func(s *Settings) any { return &s.NextGPULowLatency },
	},
	{
		key: KeyNextWindowGPU, values: []string{AutoValue, "on", "off"}, auto: "on", autoZh: "开", autoEn: "on",
		zh:    "用显卡显示模拟器窗口里的画面，少占 CPU。窗口闪烁、发黑或花屏，但用标题栏「截图」存下来的图正常时，改成 off。下次打开窗口生效。",
		en:    "Shows the picture in the emulator window with the graphics card, which takes less CPU. If the window flickers, goes black or looks corrupted but a picture saved with Screenshot in the title bar is fine, set off. Takes effect the next time the window opens.",
		field: func(s *Settings) any { return &s.NextWindowGPU },
	},
	{
		key: KeyNextTexCompress, values: []string{AutoValue, "on", "off"}, auto: "on", autoZh: "开", autoEn: "on",
		zh:    "让显卡用压缩格式存放游戏的 ASTC 贴图，贴图多的游戏少占很多显存。显卡不支持时自动不用。贴图颜色或细节不对时，改成 off 对比；显存小的电脑关掉后，游戏可能闪退。下次开机生效。",
		en:    "Keeps the ASTC textures of games in a compressed format on the graphics card, so games with many textures take much less graphics memory. Not used when the card does not support it. If colours or details of textures look wrong, set off to compare; with little graphics memory, games may then crash. Takes effect at the next start.",
		field: func(s *Settings) any { return &s.NextTextureCompression },
	},
	{
		key: KeyNextRenderMode, values: []string{AutoValue, engine.RenderHardware, engine.RenderSoftware}, auto: AutoValue,
		autoZh: "跟随 config.ini 的 hw.gpu.mode，新建的实例是 hardware", autoEn: "what hw.gpu.mode in config.ini says, hardware for a new instance",
		zh: "用什么画安卓的画面。hardware 用显卡；software 只用处理器，很慢，游戏会占满 CPU。显卡或驱动有问题、开不了机或花屏时，改成 software 对比。下次开机生效。",
		en: "What draws the Android picture. hardware uses the graphics card. software uses only the processor, which is slow, and games take all of the CPU. " +
			"If the instance does not start or the picture is corrupted because of the graphics card or its driver, set software to compare. Takes effect at the next start.",
		field: func(s *Settings) any { return &s.NextRenderMode },
	},
	{
		key: KeyNextGraphics, values: []string{AutoValue, engine.GraphicsVulkan, engine.GraphicsOpenGL}, auto: engine.GraphicsVulkan,
		autoZh: "config.ini 里有旧版保存的选择就沿用，没有就是 Vulkan", autoEn: "the choice an earlier version saved in config.ini if there is one, otherwise Vulkan",
		zh: "安卓应用的 OpenGL ES 画面交给电脑的哪种图形接口（只用于 Linux 新引擎的 Google Play 实例，需要用显卡渲染）。某个游戏花屏、闪退时可换成 opengl 对比。" +
			"opengl 会加载 KernelSU，允许 adb shell 使用 root，第一次开机会多冷启动一次；next_kernelsu = \"off\" 时不起作用。下次冷启动生效。",
		en: "The graphics API of the computer that draws the OpenGL ES picture of Android apps (only for Google Play instances on the Linux new engine, with hardware rendering). " +
			"If the picture of a game is corrupted or it crashes, set opengl to compare. opengl loads KernelSU, which gives adb shell root access, and the first start " +
			"needs one more cold boot. It has no effect with next_kernelsu = \"off\". Takes effect on the next cold boot.",
		field: func(s *Settings) any { return &s.NextGraphicsBackend },
	},
	{
		key: KeyNextDNS, values: []string{AutoValue, "off"}, auto: AutoValue, dnsServers: true,
		autoZh: "开机前检查，优先用电脑自带的 DNS", autoEn: "checked before each start, the computer's own DNS first",
		zh: "安卓解析域名用的 DNS（只在 Windows 上）。auto：开机前检查电脑自带的 DNS，跳过没有回应的，全都没有回应时改用常用的公共 DNS。" +
			"off：不检查，由模拟器直接用电脑的第一个 DNS。安卓里打不开网页、电脑却能上网时，可以固定写一个 DNS 试试。",
		en: "The DNS servers Android looks names up with (Windows only). auto: check the computer's DNS servers before each " +
			"start, skip those that do not answer, and use a common public one when none does. off: no check, the emulator uses " +
			"the computer's first DNS server. If pages do not open in Android while the computer is online, try a fixed server.",
		field: func(s *Settings) any { return &s.NextDNS },
	},
	{
		key: KeyResolution, values: []string{AutoValue}, auto: AutoValue, displaySize: true,
		autoZh: "沿用 config.ini 里的宽高，新建的实例是 1920x1080", autoEn: "the size in config.ini, 1920x1080 for a new instance",
		zh:    "安卓画面的宽和高。宽高为 160 到 4096 的偶数，宽度不小于高度，竖屏在实例设置的「方向」里改。在管理器里选「自定义」也会写到这里。下次冷启动生效。",
		en:    "The width and height of the Android display. Use even numbers from 160 to 4096 with width at least height; portrait is set under Orientation in the instance settings. Choosing Custom in the manager writes it here too. Takes effect at the next cold boot.",
		field: func(s *Settings) any { return &s.Resolution },
	},
	{
		key: KeyNextKernelSU, values: []string{AutoValue, "on", "off"}, auto: "on", autoZh: "开", autoEn: "on",
		zh:    "新引擎 Google Play 镜像开机加载 KernelSU，允许 adb shell 使用 root，默认不给应用。改成 off 可用原版系统，跳过需要 root 的开机步骤。",
		en:    "Load KernelSU on the next engine's Google Play image. The adb shell gets root access. Apps get none by default. Set off to boot the stock system and skip steps that require root.",
		field: func(s *Settings) any { return &s.NextKernelSU },
	},
	{
		key: KeyNextLinkerAlias, auto: "false",
		zh:    `仅用于 Linux 新引擎的 Google Play 实例（API 37 x86_64）。设为 true 可为 linker64 添加兼容旧版的符号别名。还需显式设置 next_kernelsu = "on"，允许 adb shell 使用 root 权限。下次冷启动生效。`,
		en:    `Only for Google Play instances on the Linux Next engine (API 37 x86_64). Set true to add legacy symbol aliases to linker64. You must also explicitly set next_kernelsu = "on" to allow root access from adb shell. Changes take effect on the next cold boot.`,
		field: func(s *Settings) any { return &s.NextLinkerAlias },
	},
	{
		key: KeyNextTranslator, values: []string{AutoValue, "google", "digitalis"},
		auto: translatorAuto.value, autoZh: translatorAuto.name, autoEn: translatorAuto.name,
		zh:    `新引擎 Google Play 实例的 ARM64 转译层，冷启动后生效。自动模式优先使用 Digitalis，用不了时改用 Google。Linux 上会为通过校验的 Digitalis 自动加载 KernelSU，允许 adb shell 使用 root。设为 google 可使用原生转译，设 next_kernelsu = "off" 可关闭 KernelSU。Windows 上装了执行桥的实例继续用执行桥。`,
		en:    `ARM64 translator for Google Play instances on the new engine. Auto prefers Digitalis and falls back to Google. On Linux, verified Digitalis loads KernelSU automatically, giving adb shell root access. Set google for stock translation or next_kernelsu = "off" to disable KernelSU. Changes take effect on the next cold boot. Windows instances with the execution bridge keep using it.`,
		field: func(s *Settings) any { return &s.NextTranslator },
	},
	{
		key: KeyNextBalloon, values: []string{AutoValue, "on", "off"}, auto: "on", autoZh: "开", autoEn: "on",
		zh:    "Windows 新引擎的 Google Play 实例空闲时把用不着的内存还给电脑。需要 KernelSU 和支持空闲页上报的 QEMU。改成 off 可单独关闭气球设备，下次冷启动生效。",
		en:    "An idle Google Play instance on the new Windows engine returns unused memory to your PC. Requires KernelSU and a QEMU build with free page reporting. Set this to off to disable only the balloon device at the next cold boot.",
		field: func(s *Settings) any { return &s.NextBalloon },
	},
	{
		key: KeyNextMinitouch, values: []string{AutoValue, "on", "off"}, auto: "on", autoZh: "开", autoEn: "on",
		zh:    "Windows 新引擎的 Google Play 实例允许 adb shell 写入主屏触控设备，使 minitouch 触控正常工作。需要 KernelSU；SELinux 保持 Enforcing，普通应用及键盘、非主屏触控设备不受影响。改成 off 可恢复原版策略，下次冷启动生效。",
		en:    "Allow adb shell to write only the primary touchscreen device on Windows new-engine Google Play instances so minitouch works. Requires KernelSU; SELinux stays enforcing, and apps, keyboards and secondary virtual touch devices remain unchanged. Set off to keep the stock policy at the next cold boot.",
		field: func(s *Settings) any { return &s.NextMinitouch },
	},
	{
		key: KeyNextWiFi, values: []string{AutoValue, "on", "off"}, auto: "on", autoZh: "开", autoEn: "on",
		zh:    "Windows 新引擎的 Google Play 实例在安卓里显示已连接 Wi-Fi，网速和移动数据一样，移动数据留作备用。需要 KernelSU。改成 off 后只有移动数据，下次冷启动生效。",
		en:    "Google Play instances on the Windows new engine show a connected Wi-Fi network, as fast as mobile data, which stays as a fallback. Requires KernelSU. Set off for mobile data only at the next cold boot.",
		field: func(s *Settings) any { return &s.NextWiFi },
	},
	{
		key: KeyNextControl, values: []string{AutoValue, "on", "off"}, auto: "on", autoZh: "开", autoEn: "on",
		zh:    "Windows 新引擎的 Google Play 实例多一条不经过 adb 的通道，adb 连不上时也能保存数据、正常关机。只有本机当前用户能用，安卓里的应用用不了。数据盘不加密的实例还会自动信任这台电脑的 adb，不弹授权框。需要 KernelSU。改成 off 后关机只走 adb，也不再自动授权，下次冷启动生效。",
		en:    "Google Play instances on the Windows new engine get a channel besides adb, so that they can save their data and shut down properly while adb cannot connect. Only your Windows account can use it, no app in Android. Instances whose data disk is not encrypted also trust this PC's adb without a dialog. Requires KernelSU. Set off to shut down through adb only and authorize by hand from the next cold boot.",
		field: func(s *Settings) any { return &s.NextControl },
	},
	{
		key: KeyNextAppRoot, auto: "false",
		zh:    "允许给应用 root。需要加载 KernelSU。打开后会安装官方管理应用，由你选择授权。拿到 root 的应用能读写整台实例的数据，部分游戏可能查到 KernelSU 应用。关闭会卸载管理应用、清除授权并重启。",
		en:    "Allow root access for apps. Requires KernelSU. Choose apps in the official Manager installed when enabled. Apps with root can read and write all instance data. Some games may detect the Manager. Turning this off removes it, clears grants and restarts the instance.",
		field: func(s *Settings) any { return &s.NextAppRoot },
	},
	{
		key: KeyNextSoCMaker, deviceName: true, autoZh: deviceNameAutoZh, autoEn: deviceNameAutoEn,
		zh:    "安卓报告的 CPU 厂商名称，比如 \"QTI\"。" + deviceNameZh,
		en:    "The CPU manufacturer Android reports, such as \"QTI\". " + deviceNameEn,
		field: func(s *Settings) any { return &s.NextSoCManufacturer },
	},
	{
		key: KeyNextSoCModel, deviceName: true, autoZh: deviceNameAutoZh, autoEn: deviceNameAutoEn,
		zh:    "安卓报告的 CPU 型号，比如 \"SM8850\"。" + deviceNameZh,
		en:    "The CPU model Android reports, such as \"SM8850\". " + deviceNameEn,
		field: func(s *Settings) any { return &s.NextSoCModel },
	},
	{
		key: KeyNextGLVendor, deviceName: true, autoZh: deviceNameAutoZh, autoEn: deviceNameAutoEn,
		zh:    "安卓报告的 GPU 厂商名称，比如 \"Qualcomm\"。" + deviceNameZh,
		en:    "The GPU vendor Android reports, such as \"Qualcomm\". " + deviceNameEn,
		field: func(s *Settings) any { return &s.NextGLVendor },
	},
	{
		key: KeyNextGLRenderer, deviceName: true, autoZh: deviceNameAutoZh, autoEn: deviceNameAutoEn,
		zh:    "安卓报告的 GPU 名称，比如 \"Adreno (TM) 840\"。" + deviceNameZh,
		en:    "The GPU name Android reports, such as \"Adreno (TM) 840\". " + deviceNameEn,
		field: func(s *Settings) any { return &s.NextGLRenderer },
	},
	{
		key: KeyNextInstaller, values: []string{AutoValue, "installerx", "stock"}, auto: "stock",
		autoZh: "安卓自带，新建的实例会写成 installerx", autoEn: "Android's own, with installerx written into new instances",
		zh: "Windows 新引擎的 Google Play 实例里，打开 APK 和卸载应用时用哪个应用安装器。installerx：InstallerX-Revived，还能装 XAPK、APKS，" +
			"需要 KernelSU。stock：安卓自带的。下次冷启动生效，第一次换成 InstallerX 时会多重启一次。换回 stock 会删除 InstallerX 自己的设置，" +
			"不影响已装的应用。InstallerX 让安卓开不了机时，会自动改用自带的。",
		en: "Which package installer opens APK files and uninstalls apps in a Google Play instance on the Windows new engine. " +
			"installerx: InstallerX-Revived, which also installs XAPK and APKS files and requires KernelSU. stock: Android's own. " +
			"Takes effect at the next cold boot; the first switch to InstallerX restarts the instance once more. Going back to " +
			"stock deletes InstallerX's own settings, not the apps it installed. If Android cannot start with InstallerX, its " +
			"own installer is used again automatically.",
		field: func(s *Settings) any { return &s.NextInstaller },
	},
	{
		key: KeyLaunchPrefetch, env: "MODAVD_LAUNCH_PREFETCH", auto: "true",
		zh: "开机后预读指定应用的文件，没指定时选最近玩的游戏。小内存实例会按内存压力减少或跳过预读。只读，不改游戏文件（只在 Windows 上）。" +
			"怀疑开机后卡、内存不够时可以改成 false。",
		en: "After boot, prefetch files for the requested app or, if none was specified, the last game played. " +
			"Small guests reduce or skip prefetch under memory pressure. Game files stay unchanged (Windows only). " +
			"Set false if the instance seems slow or short of memory right after boot.",
		field: func(s *Settings) any { return &s.LaunchPrefetch },
	},
	{
		key: KeyBakeLibPatches, env: "MODAVD_BAKE_LIB_PATCHES", auto: "true",
		zh: "带执行桥的实例（默认带）把上面这些客体库补丁写进实例自己的系统覆盖层，之后每次开机不用再挂补丁、重启 zygote，" +
			"开机快约 3 秒（只对 x86_64 实例）。怀疑和它有关时改成 false：下次开机删掉写进去的文件，再下一次起回到每次开机挂补丁。",
		en: "On instances with the execution bridge (installed by default), writes the guest library patches above into the " +
			"instance's own system overlay, so that later starts need neither the mount nor a zygote restart and finish " +
			"about 3 s sooner (x86_64 instances only). Set false if it may cause a problem: the next start deletes the " +
			"written files, and the starts after it mount the patches as before.",
		// The new engine's guest library patches go through its own service, not into the system image.
		classicOnly: true,
		field:       func(s *Settings) any { return &s.BakeLibPatches },
	},
	{
		key:    KeyCaptivePortalHTTPSURL,
		autoZh: "安卓已有地址就不改；Windows 新引擎 Google Play 实例没有地址、默认检测又不通时，改用小米的检测地址",
		autoEn: "keep Android's own probe URL; a Windows new-engine Google Play instance without one switches to Xiaomi's probe " +
			"when the stock probe fails",
		zh: "安卓的 HTTPS 联网检测地址。默认检测不通、联网被判受限时，Windows 新引擎 Google Play 实例会自动改用小米的地址并重连一次网络。" +
			"想用别的地址，填一个你信任、能从实例访问并直接返回 HTTP 204 的 HTTPS 地址；不关闭证书校验。",
		en: "Android's HTTPS connectivity probe URL. When the stock probe fails and Android reports limited connectivity, a Windows " +
			"new-engine Google Play instance switches to Xiaomi's probe and reconnects once. To use another one, set a trusted " +
			"HTTPS address the guest can reach and that returns HTTP 204 directly. Certificate checks stay on.",
		field:           func(s *Settings) any { return &s.CaptivePortalHTTPSURL },
		privateHTTPSURL: true,
	},
}

// sections are the file's tables, in template order.
var sections = []string{"emulator", "host", "guest"}

func (o option) section() string { s, _, _ := strings.Cut(o.key, "."); return s }
func (o option) name() string    { _, n, _ := strings.Cut(o.key, "."); return n }

// autoText is what auto is now, in words: 开 / 关 for a boolean.
func (o option) autoText() string {
	switch {
	case o.autoZh != "":
		return o.autoZh
	case o.auto == "true":
		return "开"
	}
	return "关"
}

func (o option) autoTextEn() string {
	switch {
	case o.autoEn != "":
		return o.autoEn
	case o.auto == "true":
		return "on"
	}
	return "off"
}

func optionOf(key string) (option, bool) {
	for _, o := range options {
		if o.key == key {
			return o, true
		}
	}
	return option{}, false
}

// optionAt is the switch at path: the table path and the key's parts together are exactly two segments, a known
// table and a known switch. "guest.download_disk" in quotes is one segment that happens to hold a dot, not that switch.
func optionAt(path []string) (option, bool) {
	if len(path) != 2 {
		return option{}, false
	}
	for _, o := range options {
		if o.section() == path[0] && o.name() == path[1] {
			return o, true
		}
	}
	return option{}, false
}

// set puts value (valid for o) into s.
func (o option) set(s *Settings, value string) {
	switch p := o.field(s).(type) {
	case *bool:
		*p = value == "true"
	case *string:
		*p = value
	case *[]string:
		*p = nil
		if value != "" {
			*p = strings.Split(value, ",")
		}
	}
}

// current is o's value in s as the file would write it (a list: the names joined by commas).
func (o option) current(s Settings) string {
	switch p := o.field(&s).(type) {
	case *bool:
		return strconv.FormatBool(*p)
	case *string:
		return *p
	case *[]string:
		return strings.Join(*p, ",")
	}
	return ""
}

// isAuto says whether v (a string value in the file, or a variable) is auto: any case, spaces around.
func isAuto(v string) bool { return strings.EqualFold(strings.TrimSpace(v), AutoValue) }

// ValidPackage says whether name is an Android package name the list takes: at least two parts separated by dots,
// each a letter followed by letters, digits or underscores, at most MaxPackageLen bytes in all. Only such names reach
// the guest's shell and property names, and the warnings never need to quote one.
func ValidPackage(name string) bool {
	if name == "" || len(name) > MaxPackageLen {
		return false
	}
	parts := strings.Split(name, ".")
	if len(parts) < 2 {
		return false
	}
	for _, part := range parts {
		if part == "" {
			return false
		}
		for k, c := range part {
			letter := c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'
			if !letter && (k == 0 || !(c >= '0' && c <= '9' || c == '_')) {
				return false
			}
		}
	}
	return true
}

// packageList joins names (all valid, each once in the order first written); ok=false when one is not a valid
// package name.
func packageList(names []string) (string, bool) {
	var out []string
	for _, n := range names {
		if !ValidPackage(n) {
			return "", false
		}
		if !slices.Contains(out, n) {
			out = append(out, n)
		}
	}
	return strings.Join(out, ","), true
}

// envList reads a list's variable: package names separated by commas (spaces around each, empty pieces skipped), or 0
// for none. ok=false for anything else, a variable with no name in it included.
func envList(v string) (string, bool) {
	v = strings.TrimSpace(v)
	if v == "0" {
		return "", true
	}
	var names []string
	for _, n := range strings.Split(v, ",") {
		if n = strings.TrimSpace(n); n != "" {
			names = append(names, n)
		}
	}
	if len(names) == 0 {
		return "", false
	}
	return packageList(names)
}

// Defaults is every switch at auto: what this version recommends.
func Defaults() Settings {
	var s Settings
	for _, o := range options {
		o.set(&s, o.auto)
	}
	return s
}

// Load reads dir's modavd.toml and the environment through getenv (os.Getenv outside tests): a switch's variable when
// set, not auto and understood wins, then the file, then auto. warnings say what was not used and why, one line each:
// a missing file is no warning, one that cannot be read or does not parse as a whole counts as absent with a warning
// (and Unreadable), and a variable whose value is not understood is not used, with a warning.
func Load(dir string, getenv func(string) string) (Settings, []string) {
	var file map[string]fileValue
	var warnings []string
	unreadable := false
	data, err := os.ReadFile(Path(dir))
	switch {
	case err == nil:
		file, warnings = parse(data)
		// A document that does not parse as a whole gives no switch at all: like an unreadable file, the
		// defaults are then not what the person chose.
		unreadable = file == nil
	case !errors.Is(err, fs.ErrNotExist):
		warnings = append(warnings, fmt.Sprintf("%s 读不了，这次全按 auto: %v", FileName, err))
		unreadable = true
	}
	s, envWarnings := resolve(file, getenv)
	s.unreadable = unreadable
	return s, append(warnings, envWarnings...)
}

// resolve applies the order: environment, file, auto. The warnings are the variables whose value is not understood.
func resolve(file map[string]fileValue, getenv func(string) string) (Settings, []string) {
	s := Defaults()
	s.origins = map[string]origin{}
	var warnings []string
	for _, o := range options {
		// auto in our own variable is as if unset; the emulator's own is the emulator's business whatever it holds
		if v := envOf(o, getenv); v != "" && (o.passThrough || !isAuto(v)) {
			if value, ok := o.envValue(v); ok {
				o.set(&s, value)
				s.origins[o.key] = origin{source: Env, text: o.env + "=" + v}
				continue
			}
			// never the value: it is whatever was typed, and this goes to the log and the problem report
			if o.list {
				warnings = append(warnings, fmt.Sprintf("环境变量 %s 的值不认识，这次没用它：写英文逗号隔开的包名，写 0 表示一个都不要，写 auto 跟随推荐", o.env))
			} else {
				warnings = append(warnings, fmt.Sprintf("环境变量 %s 的值不认识，这次没用它：写 1 打开、0 关闭、auto 跟随推荐", o.env))
			}
		}
		if fv, ok := file[o.key]; ok {
			if fv.invalid {
				if s.invalid == nil {
					s.invalid = map[string]int{}
				}
				s.invalid[o.key] = fv.line
				continue
			}
			if !fv.auto {
				o.set(&s, fv.value)
				text := quoted(o, fv.value)
				if fv.listFalse {
					text = "false" // the same empty list as [], but keep the spelling in logs
				}
				s.origins[o.key] = origin{source: File, text: text, line: fv.line}
			}
		}
	}
	if fv, ok := file[KeyHostGPU]; ok && !fv.invalid && !fv.auto {
		s.HostGPU = fv.value
	}
	return s, warnings
}

// envValue is the value o's variable set to v (non-empty, not auto) means; ok=false when it is not understood.
func (o option) envValue(v string) (string, bool) {
	switch {
	case o.passThrough:
		return o.auto, true
	case o.privateHTTPSURL, o.deviceName:
		return "", false // file-only
	case o.list:
		return envList(v)
	case o.values == nil:
		b, ok := envBool(v)
		return strconv.FormatBool(b), ok
	}
	return "", false // a string switch of our own with a variable: none so far
}

// envBool reads a switch's variable: 1 / true / on / yes turn it on, 0 / false / off / no off (any case, spaces around).
func envBool(v string) (on, ok bool) {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "1", "true", "on", "yes":
		return true, true
	case "0", "false", "off", "no":
		return false, true
	}
	return false, false
}

func envOf(o option, getenv func(string) string) string {
	if o.env == "" || getenv == nil {
		return ""
	}
	return getenv(o.env)
}

// Source is where key's value came from: Auto, or pinned in the File or by the Env variable.
func (s Settings) Source(key string) Source { return s.origins[key].source }

// Origin names where key's value came from, for a log line: "MODAVD_DL_DISK=0", "modavd.toml 第 12 行
// download_disk = false", or "auto（这一版的推荐）".
func (s Settings) Origin(key string) string {
	o := s.origins[key]
	switch o.source {
	case Env:
		return o.text
	case File:
		opt, _ := optionOf(key)
		return fmt.Sprintf("%s 第 %d 行 %s = %s", FileName, o.line, opt.name(), o.text)
	}
	return "auto（这一版的推荐）"
}

// Fixed lists the switches pinned this start, each as "key = 固定为 value（where）", the recommended value written out
// included; the rest are auto. An environment variable that is set always counts (whpx_kernel_irqchip's means
// whatever the emulator makes of it). The line goes to the manager's log and so into problem reports: a variable is
// named, never quoted (its value is whatever was typed), the same as in Summary.
func (s Settings) Fixed() []string {
	var out []string
	for _, o := range options {
		if line, pinned := s.describe(o); pinned {
			out = append(out, line)
		}
	}
	return out
}

// describe is o's line in Fixed and Summary, "key = " and its Describe, and whether o is pinned (not auto).
func (s Settings) describe(o option) (string, bool) {
	text, pinned := s.value(o)
	return o.key + " = " + text, pinned
}

// Describe is what key is set to, in the words of Fixed and Summary: "auto（阴阳师……）", "固定为 [\"com.a.b\"]（modavd.toml
// 第 3 行）", "固定为 []（环境变量 MODAVD_…）". For a log line of the step that applies the switch; "" for a key that is
// not a switch.
func (s Settings) Describe(key string) string {
	o, ok := optionOf(key)
	if !ok {
		return ""
	}
	text, _ := s.value(o)
	return text
}

// value is Describe of o, and whether o is pinned.
func (s Settings) value(o option) (string, bool) {
	org := s.origins[o.key]
	if o.classicOnly && s.engine == engine.Next {
		if org.source == Auto {
			return "新引擎不用这个开关", false
		}
		written := s
		written.engine = engine.Classic
		text, _ := written.value(o)
		return text + "，新引擎不用这个开关", true
	}
	switch {
	case org.source == Env && o.passThrough:
		// the variable is the emulator's own: what it makes of it is the emulator's business
		return fmt.Sprintf("由模拟器按环境变量 %s 决定", o.env), true
	case org.source == Env:
		return fmt.Sprintf("固定为 %s（环境变量 %s）", quoted(o, o.current(s)), o.env), true
	case org.source == File:
		return fmt.Sprintf("固定为 %s（%s 第 %d 行）", org.text, FileName, org.line), true
	}
	return fmt.Sprintf("auto（%s）", o.autoText()), false
}

// Summary is, for an instance of engine k, what the problem report carries in place of the file itself (ModAVD/ModAVD#491): a hand-edited file can
// hold anything (notes, names, paths), so it is never copied. One line per known switch: auto and what it is now, or
// pinned to which value where (the file's line, or the environment variable's name, not its value), then this read's
// warnings. Only our own words and the person's choice of a known switch's value appear in it; a private URL is hidden.
func Summary(dir string, k engine.Kind, getenv func(string) string) []string {
	s, warnings := Load(dir, getenv)
	s.engine = k
	out := []string{
		"modavd.toml 整理后的内容：每个已识别的开关的有效值和来源，再加上这次读文件的警告。",
		"auto 是跟随这一版 ModAVD 的推荐，括号里是它现在是什么；固定为 … 是用户写死的值。",
		"文件里用户自己写的注释和其它文字不收集；环境变量以生成问题包这一刻的为准。",
		"",
	}
	for _, o := range options {
		line, _ := s.describe(o)
		out = append(out, line)
	}
	out = append(out, "")
	if len(warnings) == 0 {
		return append(out, "警告：无")
	}
	out = append(out, "警告：")
	for _, w := range warnings {
		out = append(out, "- "+w)
	}
	return out
}

// EmulatorEnv is what emulator.exe gets on top of what it inherits from modavd for these settings, on Windows only:
// whpx_kernel_irqchip off is ANDROID_EMU_WHPX_KERNEL_IRQCHIP=0, on and auto are =2. The emulator by itself keeps the
// local APIC in QEMU on Windows 10 (ModAVD/ModAVD#487); auto hands it to the hypervisor there too, as on Windows 11,
// where 2 is what the emulator does anyway. Nothing when the variable is set in modavd's environment: it is inherited
// as is.
func (s Settings) EmulatorEnv(windows bool) []string {
	if !windows || s.Source(KeyWHPXKernelIRQChip) == Env {
		return nil
	}
	if s.WHPXKernelIRQChip == IRQChipOff {
		return []string{IRQChipEnv + "=0"}
	}
	return []string{IRQChipEnv + "=2"}
}

// quoted formats a switch for display. A private URL is never shown, even though its source can be reported.
func quoted(o option, v string) string {
	switch {
	case o.privateHTTPSURL:
		return "已隐藏的地址"
	case o.deviceName:
		return "已隐藏的名称"
	case o.list:
		if v == "" {
			return "[]"
		}
		names := strings.Split(v, ",")
		for k, n := range names {
			names[k] = strconv.Quote(n)
		}
		return "[" + strings.Join(names, ", ") + "]"
	case o.values != nil:
		return strconv.Quote(v)
	}
	return v
}

// ---- parsing -----------------------------------------------------------------------------------------------------

// fileValue is one switch as the file sets it: its value (valid for the switch) and line; auto: written "auto" (value
// is then the switch's auto, and the switch is not pinned); invalid: written with a value the switch does not take
// (value is not set, and the switch counts as auto but is remembered as not a choice).
type fileValue struct {
	value     string
	line      int
	auto      bool
	listFalse bool // a list explicitly turned off with false, not []
	invalid   bool
}

var utf8BOM = []byte{0xef, 0xbb, 0xbf}

// parse reads the file's switches. A document that is not valid TOML gives nothing and one warning (the whole file
// at auto); otherwise each unknown table, switch or value is left out with a warning naming its line.
func parse(data []byte) (map[string]fileValue, []string) {
	data = bytes.TrimPrefix(data, utf8BOM) // Notepad may write one
	// the full decoder first: it also rejects what the parser below lets through (a key set twice, a table defined twice)
	var doc map[string]any
	if err := toml.Unmarshal(data, &doc); err != nil {
		var de *toml.DecodeError
		if errors.As(err, &de) {
			// the decoder's own words ("expected keyword \"nan\"") mean nothing to the user, and may quote the line: name the
			// line and the usual fix only
			row, _ := de.Position()
			return nil, []string{fmt.Sprintf("%s 第 %d 行写得不对（值要写成 true / false，或者用英文双引号括起来的文字，比如 \"auto\"），这次整份按 auto",
				FileName, row)}
		}
		return nil, []string{"modavd.toml 读不懂，这次整份按 auto"}
	}
	vals := map[string]fileValue{}
	var warnings []string
	warn := func(format string, args ...any) { warnings = append(warnings, fmt.Sprintf(format, args...)) }
	var p unstable.Parser
	p.Reset(data)
	var table []string // the current [table]; nil at the top
	skip := false      // the current table is unknown (warned once at its header)
	for p.NextExpression() {
		e := p.Expression()
		switch e.Kind {
		case unstable.Table, unstable.ArrayTable:
			parts, line := keyOf(&p, e.Key())
			table, skip = parts, false
			if e.Kind == unstable.ArrayTable || len(parts) != 1 || !slices.Contains(sections, parts[0]) {
				warn("%s 第 %d 行有一个不认识的段，它下面的开关都不用（认识的段：%s）", FileName, line, strings.Join(sections, "、"))
				skip = true
			}
		case unstable.KeyValue:
			if !skip {
				keyValue(&p, table, e, vals, warn)
			} else {
				parts, line := keyOf(&p, e.Key())
				rememberAppRootTypo(vals, parts, line)
			}
		}
	}
	if p.Error() != nil {
		// not expected after Unmarshal accepted the document
		return nil, []string{"modavd.toml 读不懂，这次整份按 auto"}
	}
	return vals, warnings
}

// keyOf is a (dotted) key's parts and the line it starts on.
func keyOf(p *unstable.Parser, it unstable.Iterator) ([]string, int) {
	var parts []string
	line := 0
	for it.Next() {
		n := it.Node()
		if line == 0 {
			line = p.Shape(n.Raw).Start.Line
		}
		parts = append(parts, string(n.Data))
	}
	return parts, line
}

// rememberAppRootTypo never grants access or guesses a value. If an unknown
// key looks like a misplaced or misspelled next_app_root, automatic cleanup
// must not treat it as an intentional omission. An exact key (even "auto")
// takes precedence in either order. Unrelated unknown switches stay ignored.
func rememberAppRootTypo(vals map[string]fileValue, parts []string, line int) {
	if _, set := vals[KeyNextAppRoot]; set || len(parts) == 0 {
		return
	}
	if appRootKeyLooksMisspelled(parts) {
		vals[KeyNextAppRoot] = fileValue{line: line, invalid: true}
	}
}

func appRootKeyLooksMisspelled(parts []string) bool {
	name := strings.ToLower(strings.Join(parts, ""))
	name = strings.NewReplacer("_", "", "-", "", ".", "", " ", "").Replace(name)
	name = strings.TrimPrefix(name, "guest")
	// Keep the prior fail-closed cases: a key previously treated as
	// ambiguous must not turn into consent to revoke on upgrade.
	priorTypo := strings.HasSuffix(name, "approot") || strings.HasPrefix(name, "nextappr") ||
		strings.HasPrefix(name, "nextapp") && strings.HasSuffix(name, "oot") ||
		strings.HasPrefix(name, "next") && strings.HasSuffix(name, "root")
	return priorTypo || nearAppRootKey(name)
}

// nearAppRootKey recognizes up to two edits to the normalized key, counting
// an adjacent swap as one edit. Keep the matrix bounded by the fixed key, even
// for arbitrary unknown TOML keys.
func nearAppRootKey(name string) bool {
	const want = "nextapproot"
	const maxEdits = 2
	if len(name) < len(want)-maxEdits || len(name) > len(want)+maxEdits {
		return false
	}
	var distance [len(want) + maxEdits + 1][len(want) + 1]int
	for i := 0; i <= len(name); i++ {
		distance[i][0] = i
	}
	for j := range distance[0] {
		distance[0][j] = j
	}
	for i := 1; i <= len(name); i++ {
		for j := 1; j <= len(want); j++ {
			sub := 0
			if name[i-1] != want[j-1] {
				sub = 1
			}
			d := min(distance[i-1][j]+1, distance[i][j-1]+1, distance[i-1][j-1]+sub)
			if i > 1 && j > 1 && name[i-1] == want[j-2] && name[i-2] == want[j-1] {
				d = min(d, distance[i-2][j-2]+1)
			}
			distance[i][j] = d
		}
	}
	return distance[len(name)][len(want)] <= maxEdits
}

// keyValue takes one key = value under table into vals. An inline table is walked into.
func keyValue(p *unstable.Parser, table []string, e *unstable.Node, vals map[string]fileValue, warn func(string, ...any)) {
	parts, line := keyOf(p, e.Key())
	path := append(slices.Clone(table), parts...)
	v := e.Value()
	if v.Kind == unstable.InlineTable {
		it := v.Children()
		for it.Next() {
			if c := it.Node(); c.Kind == unstable.KeyValue {
				keyValue(p, path, c, vals, warn)
			}
		}
		return
	}
	o, ok := optionAt(path)
	if !ok {
		if len(path) == 2 && path[0] == "emulator" && path[1] == "host_gpu" {
			if v.Kind != unstable.String || !ValidHostGPU(string(v.Data)) {
				warn("%s 第 %d 行 emulator.host_gpu 的值不认识（只能是 auto 或管理器保存的显卡键），按 auto", FileName, line)
				vals[KeyHostGPU] = fileValue{line: line, invalid: true}
				return
			}
			text := string(v.Data)
			if isAuto(text) {
				vals[KeyHostGPU] = fileValue{value: AutoValue, line: line, auto: true}
				return
			}
			vals[KeyHostGPU] = fileValue{value: text, line: line}
			return
		}
		rememberAppRootTypo(vals, parts, line)
		if appRootKeyLooksMisspelled(parts) && parts[len(parts)-1] != "next_app_root" {
			warn("%s 第 %d 行有一个不认识的开关，不用它（是不是要写 %s？）", FileName, line, KeyNextAppRoot)
		} else {
			warn("%s 第 %d 行有一个不认识的开关，不用它%s", FileName, line, suggestion(path))
		}
		return
	}
	value, auto, ok := valueOf(o, v)
	if !ok {
		warn("%s 第 %d 行 %s 的值不认识（只能是 %s），按 auto（%s）", FileName, line, o.key, allowed(o), o.autoText())
		vals[o.key] = fileValue{line: line, invalid: true}
		return
	}
	vals[o.key] = fileValue{value: value, line: line, auto: auto, listFalse: o.list && v.Kind == unstable.Bool && !auto}
}

// ValidCCDAffinity checks syntax only. Host group availability is checked at save and use.
func ValidCCDAffinity(s string) bool {
	if s == AutoValue || s == "off" || s == "balanced" {
		return true
	}
	id, err := strconv.Atoi(s)
	return err == nil && id >= 0 && id < 64 && strconv.Itoa(id) == s
}

// valueOf is v as a value of o: the string "auto" (any case) for any switch; a TOML boolean for a boolean switch, one
// of the listed strings (any case) for a string switch, an array of package names (strings, each a valid name; the
// empty array is none) for a list. auto says it was auto (value is then o.auto).
func valueOf(o option, v *unstable.Node) (value string, auto, ok bool) {
	if v.Kind == unstable.String && isAuto(string(v.Data)) {
		return o.auto, true, true
	}
	if o.list {
		// false is off, as [] is, and true follows the recommendation, as "auto" does (ModAVD/ModAVD#572): a
		// boolean reads the same as for a boolean switch, so neither has to be written as a quoted "auto" or []
		if v.Kind == unstable.Bool {
			if string(v.Data) == "false" {
				return "", false, true
			}
			return o.auto, true, true
		}
		if v.Kind != unstable.Array {
			return "", false, false
		}
		var names []string
		it := v.Children()
		for it.Next() {
			c := it.Node()
			if c.Kind == unstable.Comment {
				continue
			}
			if c.Kind != unstable.String {
				return "", false, false
			}
			names = append(names, string(c.Data))
		}
		value, ok := packageList(names)
		return value, false, ok
	}
	if o.privateHTTPSURL {
		if v.Kind != unstable.String {
			return "", false, false
		}
		s := string(v.Data)
		return s, false, ValidCaptivePortalHTTPSURL(s)
	}
	if o.deviceName {
		s := string(v.Data)
		return s, false, v.Kind == unstable.String && ValidDeviceName(s)
	}
	if o.values == nil {
		if v.Kind == unstable.Bool {
			return string(v.Data), false, true
		}
		return "", false, false
	}
	if v.Kind != unstable.String {
		return "", false, false
	}
	s := strings.ToLower(strings.TrimSpace(string(v.Data)))
	if o.key == KeyCCDAffinity {
		return s, false, ValidCCDAffinity(s)
	}
	if o.dnsServers && !slices.Contains(o.values, s) {
		s, ok := hostdns.ParseList(s)
		return s, false, ok
	}
	if o.displaySize {
		width, height, ok := ParseResolution(s)
		return FormatResolution(width, height), false, ok
	}
	return s, false, slices.Contains(o.values, s)
}

func allowed(o option) string {
	if o.key == KeyCCDAffinity {
		return `"auto" / "off" / "balanced" 或英文双引号括起来的组号（如 "0"）`
	}
	if o.privateHTTPSURL {
		return `"auto" 或英文双引号括起来的 HTTPS 地址（无账号、查询参数或片段）`
	}
	if o.deviceName {
		return `"auto" 或英文双引号括起来的名称，以英文字母或数字开头，最多 63 个字符`
	}
	if o.list {
		return `"auto" 或 true（跟随推荐），false（关掉，等于 []），或者英文双引号括起来的包名列表，比如 ["com.hypergryph.arknights"]`
	}
	if o.values == nil {
		return `true / false / "auto"`
	}
	q := make([]string, len(o.values))
	for k, v := range o.values {
		q[k] = strconv.Quote(v)
	}
	if o.dnsServers {
		q = append(q, `英文双引号括起来的 DNS 地址，比如 "8.8.8.8"，多个用英文逗号隔开，最多 4 个`)
	}
	if o.displaySize {
		q = append(q, `英文双引号括起来的宽x高，比如 "1600x900"`)
	}
	return strings.Join(q, " / ")
}

// suggestion points a known switch name written under the wrong table (or none) to where it belongs.
func suggestion(path []string) string {
	last := path[len(path)-1]
	for _, o := range options {
		if o.name() == last {
			return "（是不是要写在 [" + o.section() + "] 下面？）"
		}
	}
	return ""
}

// ---- template ----------------------------------------------------------------------------------------------------

// Template is the file a new instance gets, and an instance without one at its next start: every switch commented
// out as "auto", with what auto is now and how to pin it. Its engine decides the wording where an engine's steps
// differ (the data disk prefetch). Only the switches that do something on this computer are in it.
func Template(k engine.Kind) []byte {
	var b strings.Builder
	b.WriteString("# ModAVD 实例设置。改完下次开机生效；删掉这个文件等于全部 auto（下次开机会再写一份这样的模板）。\n")
	b.WriteString("# ModAVD instance settings. Changes take effect at the next start; deleting this file means all auto " +
		"(the next start writes this template again).\n")
	b.WriteString("# 开关不写或写 \"auto\"，都跟随这一版 ModAVD 的推荐，新版本可能改推荐。想固定，就去掉那一行开头的 #，" +
		"写 true / false（名单写自己的列表）。写错了的行不会挡开机，按 auto 处理，管理器日志里有警告。\n")
	b.WriteString("# A switch left out or written \"auto\" follows what this version of ModAVD recommends, and a new version " +
		"may recommend something else. To pin one, remove the # at the start of its line and write true / false (or " +
		"your own list). A line written wrong does not stop a start: it is taken as auto, with a warning in the " +
		"manager's log.\n")
	for _, sec := range sections {
		if !slices.ContainsFunc(options, func(o option) bool { return o.section() == sec && inTemplate(o, k) }) {
			continue
		}
		fmt.Fprintf(&b, "\n[%s]\n", sec)
		for _, o := range options {
			if o.section() == sec && inTemplate(o, k) {
				writeOption(&b, o, k)
			}
		}
		if sec == "emulator" && !stockNext(k) {
			b.WriteString("\n# 仅 Windows。按实例指定物理显卡，默认 \"auto\"：可在实例设置里选择，或写显卡的稳定键。" +
				"已选显卡不可用时，下次开机自动回退到 auto 并在日志中记录警告。修改下次开机生效。\n")
			b.WriteString("# Windows only. Pick the physical GPU for this instance, auto by default: choose one in the instance " +
				"settings, or write its stable key. If the selected card is unavailable, the next start falls back to auto " +
				"and logs a warning. Changes take effect at the next start.\n")
			b.WriteString("# auto 现在是：自动选择。想固定就写实例设置里那张显卡的稳定键。\n")
			b.WriteString("# auto is now: automatic. To pin it, write the stable key of a card from the instance settings.\n")
			b.WriteString("# host_gpu = \"auto\"\n")
		}
	}
	return []byte(b.String())
}

// stockNext: the new engine on Linux and macOS boots the stock image, without the setup most switches belong to.
func stockNext(k engine.Kind) bool {
	return k == engine.Next && k.Runtime().Setup == engine.SetupStock
}

// Filter the template by engine and host. Only Linux Next has a separate linker64 alias switch.
func inTemplate(o option, k engine.Kind) bool {
	if o.classicOnly && k == engine.Next {
		return false
	}
	switch o.key {
	case KeyNextLinkerAlias:
		return k == engine.Next && k.Runtime().Process == engine.LinuxNextProcess
	case KeyCCDAffinity:
		return k == engine.Next && engine.SupportsCCDAffinity(k.Runtime().Process)
	case KeyNextCPUXSave, KeyNextCPUInvTSC, KeyNextGPULowLat, KeyNextWindowGPU, KeyNextTexCompress, KeyNextDNS, KeyNextControl:
		return k == engine.Next && k.Runtime().Process == engine.WindowsNextProcess
	case KeyNextGraphics:
		return k == engine.Next && engine.GraphicsBackends(k.Runtime().Process) != nil
	case KeyNextTranslator, KeyNextSystemGPUMem, KeyNextGPUCheck, KeyNextKernelSU, KeyNextHostComposer, KeyNextRenderMode, KeyNextSoCMaker, KeyNextSoCModel, KeyNextGLVendor, KeyNextGLRenderer:
		return k == engine.Next && k.Runtime().Process != engine.DarwinNextProcess
	case KeyNextBalloon, KeyNextMinitouch, KeyNextWiFi, KeyNextAppRoot, KeyNextInstaller:
		return k == engine.Next && !stockNext(k)
	case KeyCaptivePortalHTTPSURL, KeyResolution:
		return true
	default:
		return !stockNext(k)
	}
}

// writeOption writes one switch as the template does: its comment in both languages, what auto is now and how to pin
// it, then the switch commented out at "auto".
func writeOption(b *strings.Builder, o option, k engine.Kind) {
	zh, en := o.zh, o.en
	if k == engine.Next {
		if o.nextZh != "" {
			zh = o.nextZh
		}
		if o.nextEn != "" {
			en = o.nextEn
		}
	}
	zhPin, enPin := o.pinHint()
	fmt.Fprintf(b, "\n# %s\n# %s\n# %s\n# %s\n", zh, en, zhPin, enPin)
	line := "# " + o.name() + " = " + strconv.Quote(AutoValue)
	if o.values != nil {
		line += "   # " + strings.Join(o.values, " | ")
	}
	if o.key == KeyCCDAffinity {
		line += " | ID"
	}
	if o.displaySize {
		line += " | 1600x900"
	}
	b.WriteString(line + "\n")
}

// pinHint is the template's line under a switch's comment: what auto is now and how to pin it, in both languages.
func (o option) pinHint() (zh, en string) {
	switch {
	case o.privateHTTPSURL:
		return "不写或写 \"auto\"：安卓已有地址就不改，Windows 新引擎 Google Play 实例只在默认检测不通时改用小米的地址。固定地址时用英文双引号，不带账号、查询参数或片段；固定了就不再自动切换。",
			"Left out or \"auto\": Android's own URL stays, and a Windows new-engine Google Play instance switches to Xiaomi's probe " +
				"only when the stock probe fails. Quote a fixed URL and leave out credentials, query parameters and fragments; a " +
				"fixed URL turns the automatic switch off."
	case o.deviceName:
		return fmt.Sprintf("auto 现在是：%s。想固定就写英文双引号括起来的名称。", o.autoText()),
			fmt.Sprintf("auto is now: %s. To pin it, write the name in double quotes.", o.autoTextEn())
	case o.list:
		return fmt.Sprintf("auto 现在是：%s。想固定就写包名列表，比如 [\"com.hypergryph.arknights\"]，写了就整个替换推荐名单；写 [] 或 false 表示一个都不要，写 true 表示跟随推荐。", o.autoText()),
			fmt.Sprintf("auto is now: %s. To pin it, write a list of package names, such as [\"com.hypergryph.arknights\"], "+
				"which replaces the recommended list as a whole; [] or false means none, true follows the recommendation.", o.autoTextEn())
	case o.dnsServers:
		return fmt.Sprintf("auto 现在是：%s。想固定就写 DNS 地址，比如 \"8.8.8.8\"，多个用英文逗号隔开，最多 4 个；写 \"off\" 不检查。", o.autoText()),
			fmt.Sprintf("auto is now: %s. To pin it, write DNS server addresses such as \"8.8.8.8\", up to 4, separated by "+
				"commas; \"off\" turns the check off.", o.autoTextEn())
	case o.displaySize:
		return fmt.Sprintf("auto 现在是：%s。想固定就写宽x高，比如 \"1600x900\"。", o.autoText()),
			fmt.Sprintf("auto is now: %s. To pin it, write width x height, such as \"1600x900\".", o.autoTextEn())
	case o.values != nil:
		var fixed []string
		for _, v := range o.values {
			if v != AutoValue {
				fixed = append(fixed, strconv.Quote(v))
			}
		}
		return fmt.Sprintf("auto 现在是：%s。想固定就写 %s。", o.autoText(), strings.Join(fixed, " 或 ")),
			fmt.Sprintf("auto is now: %s. To pin it, write %s.", o.autoTextEn(), strings.Join(fixed, " or "))
	}
	return fmt.Sprintf("auto 现在是：%s。想固定就写 true 或 false。", o.autoText()),
		fmt.Sprintf("auto is now: %s. To pin it, write true or false.", o.autoTextEn())
}

// EnsureTemplate writes Template for engine k into dir when it has no modavd.toml; one that is there, whatever it
// holds, is never replaced. created says whether this call wrote it.
func EnsureTemplate(dir string, k engine.Kind) (created bool, err error) {
	path := Path(dir)
	if _, err := os.Lstat(path); err == nil || !errors.Is(err, fs.ErrNotExist) {
		return false, err
	}
	// O_EXCL: a file that appeared meanwhile (another start, the user) stays as it is
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		if errors.Is(err, fs.ErrExist) {
			return false, nil
		}
		return false, err
	}
	_, err = f.Write(Template(k))
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		// half a template would only be warned about at every start: none is better, the next start tries again
		os.Remove(path)
		return false, err
	}
	return true, nil
}

// Complete adds the switches of Template(k) that an existing modavd.toml does not mention yet (ModAVD/ModAVD#572): the
// comment and the commented-out line exactly as the template has them, at the end of the table they belong to (before
// the next [table] header, or at the end of the file for the last one), and a [table] header at the end of the file when
// the file has no such table. Nothing the person wrote is changed. A switch counts as mentioned by its name, commented
// out included, so it is added at most once. What the file decodes to is checked before and after: when adding would
// change the document, nothing is written and it is an error. added lists the switches written (section.name).
// A section defined by an inline table or a dotted key cannot take another header. Leave these files alone and
// report that layout only once per revision. The caller holds the instance start lock across completion.
// No file: nothing to do. A file that is not valid TOML is left alone (Load says why). A file saved while the additions
// are made is kept as saved, with no error: the next start completes it. A file shared with another path (a symbolic
// link or a hard link) is read as it is and left alone too: replacing it would leave the other path on the old content.
func Complete(dir string, k engine.Kind) (added []string, err error) {
	path := Path(dir)
	data, info, err := currentFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if sharedFile(path, info) {
		return nil, nil
	}
	removeCompletionTemps(dir)
	before, _ := parse(data)
	if before == nil {
		return nil, nil
	}
	if nonSectionLayout(data) {
		if alreadyReportedLayout(path, data) {
			return nil, nil
		}
		return nil, errs.New(errs.Internal, "当前设置文件的格式不支持自动补充说明，原文件未改动").WithOutput(FileName + ": inline table or root-level dotted key")
	}
	switches := mentioned(data)
	type insertion struct {
		at   int
		text string
	}
	var inserts []insertion
	var tail strings.Builder
	for _, sec := range sections {
		var missing []option
		for _, o := range options {
			if o.section() == sec && inTemplate(o, k) && !switches[o.name()] {
				missing = append(missing, o)
			}
		}
		if len(missing) == 0 {
			continue
		}
		var block strings.Builder
		for _, o := range missing {
			writeOption(&block, o, k)
			added = append(added, o.key)
		}
		end, ok := sectionEnd(data, sec)
		if !ok {
			fmt.Fprintf(&tail, "\n[%s]\n", sec)
			tail.WriteString(block.String())
			continue
		}
		text := block.String()
		switch {
		case end > 0 && data[end-1] != '\n':
			text = "\n" + text // the file's last line has no newline yet: close it first, then the template's empty line
		case blankLineBefore(data, end):
			text = strings.TrimPrefix(text, "\n") // the template's empty line before a switch is already there
		}
		inserts = append(inserts, insertion{end, text})
	}
	if len(added) == 0 {
		return nil, nil
	}
	// Only the new blocks follow the first line ending. Never normalize
	// existing bytes, even in a mixed file or a multiline TOML string.
	newline := "\n"
	if i := bytes.IndexByte(data, '\n'); i > 0 && data[i-1] == '\r' {
		newline = "\r\n"
	}
	slices.SortFunc(inserts, func(a, b insertion) int { return a.at - b.at })
	var out bytes.Buffer
	last := 0
	for _, in := range inserts {
		out.Write(data[last:in.at])
		out.WriteString(strings.ReplaceAll(in.text, "\n", newline))
		last = in.at
	}
	out.Write(data[last:])
	out.WriteString(strings.ReplaceAll(tail.String(), "\n", newline))
	if !sameDocument(data, out.Bytes()) {
		return nil, errors.New("补充说明会改变现有设置，原文件未改动")
	}
	if err := replaceFile(path, out.Bytes(), data, info); err != nil {
		if errors.Is(err, errFileChanged) {
			return nil, nil // the person saved it meanwhile: their file is kept, the next start completes it
		}
		return nil, err
	}
	return added, nil
}

// Save sets switches in the modavd.toml of the instance of engine k whose folder is dir: {key, value} pairs of string
// switches, "auto" to leave one to ModAVD again. Everything else in the file stays as it is. The file is replaced as a
// whole or not at all, and a file that is not valid TOML is not touched. The caller holds the instance's start lock.
func Save(dir string, k engine.Kind, values [][2]string) error {
	path := Path(dir)
	failed := func(err error) error {
		return errs.Wrap(errs.Internal, err, "无法保存实例的设置文件").WithOutput(path + ": " + err.Error())
	}
	data, err := root.ReadFileShared(path)
	if errors.Is(err, fs.ErrNotExist) {
		data, err = Template(k), nil
	}
	if err != nil {
		return failed(err)
	}
	for _, kv := range values {
		data, err = withSetting(data, kv[0], strconv.Quote(kv[1]), errs.New(errs.Internal, "无法修改实例的设置文件").
			WithOutput(FileName+": "+kv[0]).WithAdvice("请先修正实例目录中 modavd.toml 的格式"))
		if err != nil {
			return err
		}
	}
	// the name is one removeCompletionTemps clears up after a crash
	tmp := filepath.Join(dir, completionTempPrefix+strconv.Itoa(os.Getpid())+".tmp")
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o644)
	if err != nil {
		return failed(err)
	}
	_, err = f.Write(data)
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = root.ReplaceWithRetry(tmp, path)
	}
	if err != nil {
		os.Remove(tmp)
		return failed(err)
	}
	return nil
}

// nonSectionLayout recognizes e.g. guest = { ... } and guest.x = ...
// at the root, not "guest.x" (one key), comments or keys in another table.
func nonSectionLayout(data []byte) bool {
	var p unstable.Parser
	p.Reset(bytes.TrimPrefix(data, utf8BOM))
	for p.NextExpression() {
		e := p.Expression()
		switch e.Kind {
		case unstable.Table, unstable.ArrayTable:
			return false // the rest of the keys belong to a table
		case unstable.KeyValue:
			parts, _ := keyOf(&p, e.Key())
			if len(parts) != 0 && slices.Contains(sections, parts[0]) && (len(parts) > 1 || e.Value().Kind == unstable.InlineTable) {
				return true
			}
		}
	}
	return false
}

// A CLI start can be a new process each time. Keep a single digest next
// to the file, never its contents. This is best effort: an unwritable or
// unrelated marker must not prevent a start or overwrite someone's file.
func alreadyReportedLayout(path string, data []byte) bool {
	const prefix = "modavd-comments-v1:"
	marker := path + ".modavd-comments.sha256"
	stamp := []byte(fmt.Sprintf("%s%x\n", prefix, sha256.Sum256(data)))
	st, err := os.Lstat(marker)
	if errors.Is(err, fs.ErrNotExist) {
		f, err := os.OpenFile(marker, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err == nil {
			_, _ = f.Write(stamp)
			_ = f.Close()
		}
		return false
	}
	if err != nil || !st.Mode().IsRegular() || st.Size() != int64(len(stamp)) || sharedFile(marker, st) {
		return false
	}
	old, info, err := currentFile(marker)
	if err != nil || !os.SameFile(st, info) || !bytes.HasPrefix(old, []byte(prefix)) {
		return false
	}
	if bytes.Equal(old, stamp) {
		return true
	}
	_ = replaceFile(marker, stamp, old, info)
	return false
}

// sectionEnd is where table sec ends in data: the offset of the next [table] header, or the end of the file. ok is
// false when data has no [sec] header. The table headers come from the TOML parser, so a [ inside a string (a
// multi-line one included) is not taken for one.
func sectionEnd(data []byte, sec string) (end int, ok bool) {
	bom := 0
	if bytes.HasPrefix(data, utf8BOM) {
		bom = len(utf8BOM)
		data = data[bom:]
	}
	var p unstable.Parser
	p.Reset(data)
	found := false
	for p.NextExpression() {
		e := p.Expression()
		if e.Kind != unstable.Table && e.Kind != unstable.ArrayTable {
			continue
		}
		parts, at := headerStart(&p, e, data)
		if found {
			return at + bom, true
		}
		if e.Kind == unstable.Table && len(parts) == 1 && parts[0] == sec {
			found = true
		}
	}
	if found {
		return len(data) + bom, true
	}
	return 0, false
}

// headerStart is a table header's key parts and the offset of the line it starts on (the parser has no range for the
// header itself, the first key part's is inside it).
func headerStart(p *unstable.Parser, e *unstable.Node, data []byte) (parts []string, at int) {
	it := e.Key()
	first := true
	for it.Next() {
		n := it.Node()
		if first {
			first = false
			at = int(p.Shape(n.Raw).Start.Offset)
			if i := bytes.LastIndexByte(data[:at], '\n'); i >= 0 {
				at = i + 1
			}
		}
		parts = append(parts, string(n.Data))
	}
	return parts, at
}

// blankLineBefore reports whether the line that ends just before pos is empty (spaces only).
func blankLineBefore(data []byte, pos int) bool {
	i := bytes.LastIndexByte(data[:pos], '\n')
	if i < 0 {
		return true
	}
	j := bytes.LastIndexByte(data[:i], '\n')
	return len(bytes.TrimSpace(data[j+1:i])) == 0
}

// mentioned lists the switches a file mentions, commented out or not: by the last part of the key (data_prefetch,
// guest.data_prefetch) on a line with =.
func mentioned(data []byte) (switches map[string]bool) {
	switches = map[string]bool{}
	for _, line := range strings.Split(string(bytes.TrimPrefix(data, utf8BOM)), "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "[") {
			continue
		}
		key, _, ok := strings.Cut(strings.TrimSpace(strings.TrimLeft(line, "#")), "=")
		if !ok {
			continue
		}
		key = strings.TrimSpace(key)
		if i := strings.LastIndexByte(key, '.'); i >= 0 {
			key = key[i+1:]
		}
		key = strings.Trim(key, "\"'")
		for _, o := range options {
			if o.name() == key {
				switches[key] = true
			}
		}
	}
	return switches
}

// sameDocument: both read as TOML, and the whole decoded document is the same. An empty table added on purpose (a
// [table] header with only comments under it, for a table the file had not got) is not a change, so every table left
// empty is dropped before the comparison.
func sameDocument(before, after []byte) bool {
	var b, a map[string]any
	if toml.Unmarshal(bytes.TrimPrefix(before, utf8BOM), &b) != nil ||
		toml.Unmarshal(bytes.TrimPrefix(after, utf8BOM), &a) != nil {
		return false
	}
	dropEmptyTables(b)
	dropEmptyTables(a)
	if len(b) == 0 {
		b = nil
	}
	if len(a) == 0 {
		a = nil
	}
	return reflect.DeepEqual(b, a)
}

// dropEmptyTables removes from m every table that is empty (recursively), so an added [table] header alone counts as
// no change.
func dropEmptyTables(m map[string]any) {
	for key, v := range m {
		sub, ok := v.(map[string]any)
		if !ok {
			continue
		}
		dropEmptyTables(sub)
		if len(sub) == 0 {
			delete(m, key)
		}
	}
}

// currentFile reads path as it is now: its bytes and what identifies it (for os.SameFile).
func currentFile(path string) (data []byte, info fs.FileInfo, err error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, nil, err
	}
	defer f.Close()
	if info, err = f.Stat(); err != nil {
		return nil, nil, err
	}
	data, err = io.ReadAll(f)
	return data, info, err
}

// errFileChanged: the file was saved (or deleted) while the additions were made: nothing is written over it.
var errFileChanged = errors.New("modavd.toml changed meanwhile")

const completionTempPrefix = FileName + ".modavd-"

// The start lock rules out another completion in this directory. Only
// CreateTemp's decimal uint32 names can be leftovers of our replaceFile.
// Do not recurse, follow links, or remove a similarly named user backup.
func removeCompletionTemps(dir string) {
	entries, _ := os.ReadDir(dir)
	for _, entry := range entries {
		s, ok := strings.CutPrefix(entry.Name(), completionTempPrefix)
		if !ok {
			continue
		}
		s, ok = strings.CutSuffix(s, ".tmp")
		n, err := strconv.ParseUint(s, 10, 32)
		if !ok || err != nil || strconv.FormatUint(n, 10) != s {
			continue
		}
		path := filepath.Join(dir, entry.Name())
		if info, err := entry.Info(); err == nil && info.Mode().IsRegular() && !sharedFile(path, info) {
			_ = os.Remove(path)
		}
	}
}

// replaceFile writes data over path through a temporary file in the same folder and a rename, as the manager does
// elsewhere: a crash leaves either the old file or the new one, never half of it. It replaces only the file it was
// made from: when path is now another file, or holds other content than old, the save is kept and errFileChanged is
// returned.
func replaceFile(path string, data, old []byte, info fs.FileInfo) error {
	f, err := os.CreateTemp(filepath.Dir(path), completionTempPrefix+"*.tmp")
	if err != nil {
		return err
	}
	tmp := f.Name()
	_, err = f.Write(data)
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Chmod(tmp, info.Mode().Perm())
	}
	if err == nil {
		// right before the rename: what is there now must be what was read, or the old content would go back over it
		var now []byte
		var nowInfo fs.FileInfo
		now, nowInfo, err = currentFile(path)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			err = errFileChanged // deleted meanwhile: not written back
		case err == nil && (!os.SameFile(info, nowInfo) || !bytes.Equal(now, old) || sharedFile(path, nowInfo)):
			err = errFileChanged
		}
	}
	if err == nil {
		err = os.Rename(tmp, path)
	}
	if err != nil {
		os.Remove(tmp)
	}
	return err
}
