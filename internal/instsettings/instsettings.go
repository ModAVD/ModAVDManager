// Package instsettings is the instance's own settings file, <root>\avd\mas_<i>.avd\modavd.toml (ModAVD/ModAVD#491):
// advanced switches a person edits by hand, with a comment on each. It lives in the instance's folder, so copying an
// instance copies it and deleting one deletes it. mas-avd.json keeps what the manager itself maintains and what the
// manager's pages and `modavd set` change; nothing moves from there to here.
//
// Each start reads it once (Load): a switch's environment variable when set (non-empty) and understood (1 / 0, also
// on / off, true / false, yes / no) wins, then the file, then the default. A file that is broken in any way never
// stops a start: a syntax error makes the whole file count as absent, an unknown switch or value only that line, and
// each is one warning naming the line. An environment variable whose value is not understood is not used (one warning
// naming the variable). A warning never repeats what the person wrote (the line, a name, a value): it can end up in
// the manager's log and the problem report, and a hand-edited file may hold anything. It names the line, our own
// switch or table name where it is a known one, the kind of error and the fix.
//
// A switch is one entry of options: the template, the parser and the summary of what is not default all come from
// there, so the next one is an entry plus a field. A switch is a boolean, a string out of a fixed set, or a list of
// package names (ndk_fast_sigsegv, ModAVD/ModAVD#488; ndk_direct_chain, ModAVD/ModAVD#489).
package instsettings

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/pelletier/go-toml/v2"
	"github.com/pelletier/go-toml/v2/unstable"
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
	KeySyncIO            = "emulator.sync_io"
	KeyQoSBoost          = "host.qos_boost"
	KeyDownloadDisk      = "guest.download_disk"
	KeyResourceWatch     = "guest.resource_watch"
	KeyNDKFastSigsegv    = "guest.ndk_fast_sigsegv"
	KeyNDKDirectChain    = "guest.ndk_direct_chain"
	KeyGfxWatchdogPatch  = "guest.gfx_watchdog_patch"
	KeyNDKTablePatch     = "guest.ndk_table_patch"
	KeyLaunchPrefetch    = "guest.launch_prefetch"
)

// NDKFastSigsegvEnv is the variable of ndk_fast_sigsegv: package names separated by commas, or 0 for none (it then
// also empties the file's list and the default).
const NDKFastSigsegvEnv = "MODAVD_NDK_FAST_SIGSEGV"

// ndkFastSigsegvDefault is ndk_fast_sigsegv's default, joined: Arknights, official and Bilibili servers (ModAVD/ModAVD#488:
// home screen 8 % sooner with 15 % less game CPU on a loaded host, a full round of daily tasks with no hang or crash on
// the official server; the Bilibili server is the same game, not tested on its own).
const ndkFastSigsegvDefault = "com.hypergryph.arknights,com.hypergryph.arknights.bilibili"

// NDKDirectChainEnv is the variable of ndk_direct_chain: package names separated by commas, or 0 for none.
const NDKDirectChainEnv = "MODAVD_NDK_DIRECT_CHAIN"

// ndkDirectChainDefault is ndk_direct_chain's default, joined: Arknights, official and Bilibili servers
// (ModAVD/ModAVD#489: on the official server the chainer at stage 3 ran to the home screen and on, with clean counters
// and the cold start unchanged within the noise; the frame CPU of the home screen 11-12 % lower with the same change
// made by hand. The Bilibili server is the same game, not tested on its own).
const ndkDirectChainDefault = "com.hypergryph.arknights,com.hypergryph.arknights.bilibili"

// MaxPackageLen is the longest package name the list takes: the bridge shim reads the package out of the app's
// code-cache path into 128 bytes.
const MaxPackageLen = 127

// The values of whpx_kernel_irqchip.
const (
	IRQChipAuto = "auto"
	IRQChipOn   = "on"
	IRQChipOff  = "off"
)

// IRQChipEnv is the emulator's own variable for the local APIC under WHPX (ModAVD/ModAVD#487): 2 forces it into the
// hypervisor, 0 keeps it in QEMU, unset leaves it to the emulator (Windows 11 yes, Windows 10 no). The manager always
// sets it on Windows (EmulatorEnv), so auto means the hypervisor on Windows 10 too. modavd's own environment reaches
// the emulator as it is, so when it is set the file's value is not used.
const IRQChipEnv = "ANDROID_EMU_WHPX_KERNEL_IRQCHIP"

// Settings is what a start goes by. The zero value is not the defaults: use Defaults or Load.
type Settings struct {
	WHPXKernelIRQChip string // auto | on | off
	SyncIO            bool
	QoSBoost          bool
	DownloadDisk      bool
	ResourceWatch     bool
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
	LaunchPrefetch bool

	origins map[string]origin // by key; a key that is not there has its default
}

// Source is where a switch's value came from.
type Source int

const (
	Default Source = iota
	File
	Env
)

type origin struct {
	source Source
	text   string // Env: NAME=value as set; File: the value as written
	line   int    // File: its line
}

// option is one switch: a boolean, a string out of values, or a list of package names.
type option struct {
	key    string
	env    string   // the environment variable that wins over the file
	values []string // the allowed values of a string switch; nil: a boolean or a list
	// list: a list of package names, written in the file as an array of strings and kept here as one string, the names
	// joined by commas ("" for none); the variable holds them separated by commas, 0 for none
	list bool
	def  string // the default as written in the file: true / false, one of values, or the joined list
	zh   string // the comment above it in the template: what it does, when to change it
	en   string
	// passThrough: the variable belongs to the emulator, which inherits it as is; when it is set the switch counts as
	// def here and its value is the emulator's business. Otherwise a boolean's variable takes 1 / 0 (also on / off,
	// true / false, yes / no; any case, spaces around), a list's package names, and any other value is not used.
	passThrough bool
	field       func(s *Settings) any // *bool, *string or *[]string
}

var options = []option{
	{
		key: KeyWHPXKernelIRQChip, env: IRQChipEnv, values: []string{IRQChipAuto, IRQChipOn, IRQChipOff}, def: IRQChipAuto,
		zh: "把本地 APIC 交给 Windows 的虚拟化层，开机和游戏加载时 CPU 占用更低（只在 Windows 上）。" +
			"auto 和 on：交（Windows 10、11 都交）；off：不交，留在模拟器里。默认 auto。开不了机、卡住或游戏异常时改成 off。",
		en: "Hands the local APIC to the Windows hypervisor, which lowers CPU use while starting and loading games " +
			"(Windows only). auto and on: hand it over (Windows 10 and 11 alike); off: keep it in the emulator. " +
			"Default auto. Set off if the instance does not start, hangs or a game misbehaves.",
		// the variable reaches the emulator as is: what it means is the emulator's business, auto here means "not ours"
		passThrough: true,
		field:       func(s *Settings) any { return &s.WHPXKernelIRQChip },
	},
	{
		key: KeySyncIO, env: "MODAVD_SYNC_IO", def: "true",
		zh: "开机带两个读写参数（-global virtio-blk-pci.ioeventfd=off 和空闲状态表），游戏下载这类小块写盘快得多（只在 Windows 上）。" +
			"默认 true。只在排查读写问题、做对比时改成 false。",
		en: "Starts with two disk I/O arguments (-global virtio-blk-pci.ioeventfd=off and the idle state table), which make " +
			"small synchronous writes such as game downloads much faster (Windows only). Default true. Set false only " +
			"to look into a disk problem or to compare.",
		field: func(s *Settings) any { return &s.SyncIO },
	},
	{
		key: KeyQoSBoost, env: "MODAVD_QOS_BOOST", def: "true",
		zh: "不让 Windows 给 qemu 降速（EcoQoS：放到能效核、降频），无头和在后台的实例也全速跑（只在 Windows 上）。" +
			"默认 true。想让后台实例省电、少占性能核时改成 false。",
		en: "Keeps Windows from slowing qemu down (EcoQoS: efficiency cores, lower clocks), so headless and background " +
			"instances run at full speed (Windows only). Default true. Set false to let background instances save power.",
		field: func(s *Settings) any { return &s.QoSBoost },
	},
	{
		key: KeyDownloadDisk, env: "MODAVD_DL_DISK", def: "true",
		zh: "明日方舟、终末地的下载目录放在单独的下载盘上，下载快得多（只在 Windows 上）。默认 true。" +
			"怀疑下载出问题和它有关时改成 false：下次开机把没下完的搬回原来的目录、删掉下载盘。",
		en: "Puts the download folders of Arknights and Arknights: Endfield on a download disk of their own, which makes " +
			"downloads much faster (Windows only). Default true. Set false if a download problem may come from it: the " +
			"next start moves unfinished downloads back and deletes the disk.",
		field: func(s *Settings) any { return &s.DownloadDisk },
	},
	{
		key: KeyResourceWatch, env: "MODAVD_RES_WATCH", def: "true",
		zh: "客体里监视明日方舟的资源文件，游戏报资源加载失败时把当时的情况写进日志，问题包会带上；只读，不改游戏文件（只在 Windows 上）。" +
			"默认 true。不想要它时改成 false。",
		en: "Watches Arknights' resource files in the guest and logs what they held when the game fails to load them; " +
			"the problem report carries that log. Read-only, the game's files are not changed (Windows only). " +
			"Default true. Set false if you do not want it.",
		field: func(s *Settings) any { return &s.ResourceWatch },
	},
	{
		key: KeyNDKFastSigsegv, env: NDKFastSigsegvEnv, list: true, def: ndkFastSigsegvDefault,
		zh: "这些游戏（写包名）关掉 ARM 转译层的 accurate-sigsegv：NEON、浮点多的代码快不少，CPU 吃紧的机器上加载更快。" +
			"默认是明日方舟官服和 B 服。想关掉就写成 []，只留一个就只写那一个；写了就整个替换默认名单。" +
			"有的游戏靠 SIGSEGV 恢复执行，关掉后会卡死，只加验证过的游戏；写进去的游戏卡死、闪退就把它删掉。实例要带执行桥（默认带）。",
		en: "These games (package names) run the ARM translation layer without accurate-sigsegv: code heavy in NEON and " +
			"floating point runs much faster, and games load faster on a busy CPU. Default: Arknights, official and " +
			"Bilibili servers. Write [] to turn it off, or list only the one to keep; a list replaces the default as a " +
			"whole. Some games resume after SIGSEGV and hang without it, so add only games checked to work, and remove " +
			"a game that hangs or crashes. Needs the execution bridge (installed by default).",
		field: func(s *Settings) any { return &s.NDKFastSigsegv },
	},
	{
		key: KeyNDKDirectChain, env: NDKDirectChainEnv, list: true, def: ndkDirectChainDefault,
		zh: "这些游戏（写包名）打开 ARM 转译层的直接链接：优化过的代码块之间直接跳转，少一次查表，进游戏以后每帧少用一些 CPU。" +
			"默认是明日方舟官服和 B 服。想关掉就写成 []，只留一个就只写那一个；写了就整个替换默认名单。" +
			"只加验证过的游戏；写进去的游戏卡死、闪退就把它删掉。改了要下次开机才生效。实例要带执行桥（默认带）。",
		en: "These games (package names) get the ARM translation layer's direct chaining: optimized code blocks jump " +
			"straight to each other instead of through a table lookup, so a game uses a bit less CPU per frame. Default: " +
			"Arknights, official and Bilibili servers. Write [] to turn it off, or list only the one to keep; a list " +
			"replaces the default as a whole. Add only games checked to work, and remove a game that hangs or crashes. " +
			"A change takes effect at the next start of the instance. Needs the execution bridge (installed by default).",
		field: func(s *Settings) any { return &s.NDKDirectChain },
	},
	{
		key: KeyGfxWatchdogPatch, env: "MODAVD_GFX_WD_PATCH", def: "true",
		zh: "给客体图形库打补丁，关掉每个用 GL / Vulkan 的进程里的看门狗线程（它只打日志），游戏少占 1–5 % 单核（只对 x86_64 实例）。" +
			"默认 true。要看客体日志里「图形调用等宿主超过 5 秒」的记录、或者怀疑这个补丁出了问题时改成 false。",
		en: "Patches the guest graphics library so that GL / Vulkan processes run without its watchdog thread (it only " +
			"writes logs); games use 1–5 % of a core less (x86_64 instances only). Default true. Set false to get its " +
			"\"graphics call waited over 5 s for the host\" lines in the guest log back, or if the patch may cause a problem.",
		field: func(s *Settings) any { return &s.GfxWatchdogPatch },
	},
	{
		key: KeyNDKTablePatch, env: "MODAVD_NDK_TABLE_PATCH", def: "true",
		zh: "ARM 转译层的二级翻译表改成按 4 字节对齐的地址索引，表缩到四分之一，每个跑 ARM 代码的游戏进程少占约 90–230 MB 内存" +
			"（只对 x86_64 实例）。默认 true。游戏崩溃、卡住、算错，或者怀疑和它有关时改成 false。",
		en: "The ARM translation layer's second-level translation table is indexed by 4-byte aligned addresses and " +
			"shrinks to a quarter, about 90–230 MB less memory per game process running ARM code (x86_64 instances " +
			"only). Default true. Set false if games crash, hang or misbehave, or if it may be the cause of a problem.",
		field: func(s *Settings) any { return &s.NDKTablePatch },
	},
	{
		key: KeyLaunchPrefetch, env: "MODAVD_LAUNCH_PREFETCH", def: "true",
		zh: "开机后在后台把最近玩的游戏上次启动读过的文件先读进内存，开机后第一次开游戏快一些；只读，不改游戏文件（只在 Windows 上）。" +
			"默认 true。怀疑开机后卡、内存不够时可以改成 false。",
		en: "After a boot, reads in the background the files the game played last read at its last start, so that its " +
			"first start after the boot is faster. Read-only, the game's files are not changed (Windows only). Default " +
			"true. Set false if the instance seems slow or short of memory right after a boot.",
		field: func(s *Settings) any { return &s.LaunchPrefetch },
	},
}

// sections are the file's tables, in template order.
var sections = []string{"emulator", "host", "guest"}

func (o option) section() string { s, _, _ := strings.Cut(o.key, "."); return s }
func (o option) name() string    { _, n, _ := strings.Cut(o.key, "."); return n }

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

// Defaults is every switch at its default.
func Defaults() Settings {
	var s Settings
	for _, o := range options {
		o.set(&s, o.def)
	}
	return s
}

// Load reads dir's modavd.toml and the environment through getenv (os.Getenv outside tests): a switch's variable when
// set and understood wins, then the file, then the default. warnings say what was not used and why, one line each: a
// missing file is no warning, one that cannot be read counts as absent with a warning, and a variable whose value is
// not understood is not used, with a warning.
func Load(dir string, getenv func(string) string) (Settings, []string) {
	var file map[string]fileValue
	var warnings []string
	data, err := os.ReadFile(Path(dir))
	switch {
	case err == nil:
		file, warnings = parse(data)
	case !errors.Is(err, fs.ErrNotExist):
		warnings = append(warnings, fmt.Sprintf("%s 读不了，这次全按默认值: %v", FileName, err))
	}
	s, envWarnings := resolve(file, getenv)
	return s, append(warnings, envWarnings...)
}

// resolve applies the order: environment, file, default. The warnings are the variables whose value is not understood.
func resolve(file map[string]fileValue, getenv func(string) string) (Settings, []string) {
	s := Defaults()
	s.origins = map[string]origin{}
	var warnings []string
	for _, o := range options {
		if v := envOf(o, getenv); v != "" {
			if value, ok := o.envValue(v); ok {
				o.set(&s, value)
				s.origins[o.key] = origin{source: Env, text: o.env + "=" + v}
				continue
			}
			// never the value: it is whatever was typed, and this goes to the log and the problem report
			if o.list {
				warnings = append(warnings, fmt.Sprintf("环境变量 %s 的值不认识，这次没用它：写英文逗号隔开的包名，写 0 表示一个都不要", o.env))
			} else {
				warnings = append(warnings, fmt.Sprintf("环境变量 %s 的值不认识，这次没用它：写 1 打开、0 关闭", o.env))
			}
		}
		if fv, ok := file[o.key]; ok {
			o.set(&s, fv.value)
			s.origins[o.key] = origin{source: File, text: fv.value, line: fv.line}
		}
	}
	return s, warnings
}

// envValue is the value o's variable set to v (non-empty) means; ok=false when it is not understood.
func (o option) envValue(v string) (string, bool) {
	switch {
	case o.passThrough:
		return o.def, true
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

// Source is where key's value came from.
func (s Settings) Source(key string) Source { return s.origins[key].source }

// Origin names where key's value came from, for a log line: "MODAVD_DL_DISK=0", "modavd.toml 第 12 行
// download_disk = false", or "默认值".
func (s Settings) Origin(key string) string {
	o := s.origins[key]
	switch o.source {
	case Env:
		return o.text
	case File:
		opt, _ := optionOf(key)
		return fmt.Sprintf("%s 第 %d 行 %s = %s", FileName, o.line, opt.name(), quoted(opt, o.text))
	}
	return "默认值"
}

// NonDefault lists the switches that are not at their default this start, each as "key = value（where）"; an
// environment variable that is set always counts (whpx_kernel_irqchip's means whatever the emulator makes of it).
// The line goes to the manager's log and so into problem reports: a variable is named, never quoted (its value is
// whatever was typed), the same as in Summary.
func (s Settings) NonDefault() []string {
	var out []string
	for _, o := range options {
		org := s.origins[o.key]
		switch {
		case org.source == Env && o.passThrough:
			out = append(out, fmt.Sprintf("%s = 由模拟器按环境变量 %s 决定", o.key, o.env))
		case org.source != Default && o.current(s) != o.def:
			where := fmt.Sprintf("%s 第 %d 行", FileName, org.line)
			if org.source == Env {
				where = "环境变量 " + o.env
			}
			out = append(out, fmt.Sprintf("%s = %s（%s）", o.key, quoted(o, o.current(s)), where))
		}
	}
	return out
}

// Summary is what the problem report carries in place of the file itself (ModAVD/ModAVD#491): a hand-edited file can
// hold anything (notes, names, paths), so it is never copied. One line per known switch with its effective value and
// where that came from (the default, the file's line, or the environment variable's name, not its value), then this
// read's warnings. Only our own words and the person's choice of a known switch's value appear in it.
func Summary(dir string, getenv func(string) string) []string {
	s, warnings := Load(dir, getenv)
	out := []string{
		"modavd.toml 整理后的内容：每个已识别的开关的有效值和来源，再加上这次读文件的警告。",
		"文件里用户自己写的注释和其它文字不收集；环境变量以生成问题包这一刻的为准。",
		"",
	}
	for _, o := range options {
		org := s.origins[o.key]
		var value, where string
		switch {
		case org.source == Env && o.passThrough:
			// the variable is the emulator's own: what it makes of it is the emulator's business
			out = append(out, fmt.Sprintf("%s = 由模拟器按环境变量 %s 决定", o.key, o.env))
			continue
		case org.source == Env:
			value, where = quoted(o, o.current(s)), "环境变量 "+o.env
		case org.source == File:
			value, where = quoted(o, o.current(s)), fmt.Sprintf("%s 第 %d 行", FileName, org.line)
		default:
			value, where = quoted(o, o.current(s)), "默认值"
		}
		out = append(out, fmt.Sprintf("%s = %s（%s）", o.key, value, where))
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

// quoted is v as the file writes it: a string switch's value in quotes, a list as a TOML array of quoted names.
func quoted(o option, v string) string {
	switch {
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

// fileValue is one switch as the file sets it: its value (valid for the switch) and line.
type fileValue struct {
	value string
	line  int
}

var utf8BOM = []byte{0xef, 0xbb, 0xbf}

// parse reads the file's switches. A document that is not valid TOML gives nothing and one warning (the whole file
// at its defaults); otherwise each unknown table, switch or value is left out with a warning naming its line.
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
			return nil, []string{fmt.Sprintf("%s 第 %d 行写得不对（值要写成 true / false，或者用英文双引号括起来的文字），这次整份按默认值",
				FileName, row)}
		}
		return nil, []string{"modavd.toml 读不懂，这次整份按默认值"}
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
			}
		}
	}
	if p.Error() != nil {
		// not expected after Unmarshal accepted the document
		return nil, []string{"modavd.toml 读不懂，这次整份按默认值"}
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
		warn("%s 第 %d 行有一个不认识的开关，不用它%s", FileName, line, suggestion(path))
		return
	}
	value, ok := valueOf(o, v)
	if !ok {
		warn("%s 第 %d 行 %s 的值不认识（只能是 %s），按默认值 %s", FileName, line, o.key, allowed(o), quoted(o, o.def))
		return
	}
	vals[o.key] = fileValue{value: value, line: line}
}

// valueOf is v as a value of o: a TOML boolean for a boolean switch, one of the listed strings (any case) for a
// string switch, an array of package names (strings, each a valid name; the empty array is none) for a list.
func valueOf(o option, v *unstable.Node) (string, bool) {
	if o.list {
		if v.Kind != unstable.Array {
			return "", false
		}
		var names []string
		it := v.Children()
		for it.Next() {
			c := it.Node()
			if c.Kind == unstable.Comment {
				continue
			}
			if c.Kind != unstable.String {
				return "", false
			}
			names = append(names, string(c.Data))
		}
		return packageList(names)
	}
	if o.values == nil {
		if v.Kind == unstable.Bool {
			return string(v.Data), true
		}
		return "", false
	}
	if v.Kind != unstable.String {
		return "", false
	}
	s := strings.ToLower(strings.TrimSpace(string(v.Data)))
	return s, slices.Contains(o.values, s)
}

func allowed(o option) string {
	if o.list {
		return `英文双引号括起来的包名列表，比如 ["com.hypergryph.arknights"]`
	}
	if o.values == nil {
		return "true / false"
	}
	q := make([]string, len(o.values))
	for k, v := range o.values {
		q[k] = strconv.Quote(v)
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
// out, i.e. at its default.
func Template() []byte {
	var b strings.Builder
	b.WriteString("# ModAVD 实例设置。改完下次开机生效；删掉这个文件等于全部用默认值（下次开机会再写一份这样的模板）。\n")
	b.WriteString("# ModAVD instance settings. Changes take effect at the next start; deleting this file means all " +
		"defaults (the next start writes this template again).\n")
	b.WriteString("# 要改哪个开关，就去掉它那一行开头的 # 再改值。写错了的行不会挡开机，按默认值处理，管理器日志里有警告。\n")
	b.WriteString("# To change a switch, remove the # at the start of its line and edit the value. A line written " +
		"wrong does not stop a start: it is taken as the default, with a warning in the manager's log.\n")
	for _, sec := range sections {
		fmt.Fprintf(&b, "\n[%s]\n", sec)
		for _, o := range options {
			if o.section() != sec {
				continue
			}
			fmt.Fprintf(&b, "\n# %s\n# %s\n", o.zh, o.en)
			line := "# " + o.name() + " = " + quoted(o, o.def)
			if o.values != nil {
				line += "   # " + strings.Join(o.values, " | ")
			}
			b.WriteString(line + "\n")
		}
	}
	return []byte(b.String())
}

// EnsureTemplate writes Template into dir when it has no modavd.toml; one that is there, whatever it holds, is never
// replaced. created says whether this call wrote it.
func EnsureTemplate(dir string) (created bool, err error) {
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
	_, err = f.Write(Template())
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
