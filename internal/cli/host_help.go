package cli

import (
	"strings"
	"sync"

	"modavd/internal/avd"
	"modavd/internal/emu"
	"modavd/internal/engine"
	"modavd/internal/root"
	"modavd/internal/update"
)

// hostCaps is what help offers on one host. It holds the same declarations the API gives and the operations check, so
// what is listed here is not refused later. The host's name plays no part in it.
type hostCaps struct {
	info           emu.RootInfo // emu.PlatformInfo
	next, classic  emu.EngineCaps
	plainData      bool // a new instance can have an unencrypted /data
	hideWindow     bool
	packageByGUI   bool        // only the manager replaces the full package; `modavd update` looks
	displaySession bool        // the window is attached after the boot and has to be bound first
	games          func() bool // a game can be started in a window; on macOS this verifies the window program's signature
}

func hostCapsOf(p root.Platform, games func() bool) hostCaps {
	next, _ := engine.ForPlatform(p, engine.Next)
	return hostCaps{info: emu.PlatformInfo(p), next: emu.EngineCapsOn(p, engine.Next), classic: emu.EngineCapsOn(p, engine.Classic),
		plainData: avd.DataEncryptionConfigurable(p, engine.Next), hideWindow: emu.WindowHideSupported(p),
		packageByGUI:   update.ManagerInstallsPackage(p),
		displaySession: next.UsesDisplaySession(), games: games}
}

func thisHost() hostCaps {
	return hostCapsOf(root.CurrentPlatform(), sync.OnceValue(gameSessionsSupported))
}

// window: a start can open the instance's window.
func (h hostCaps) window() bool { return h.next.WindowShow && (!h.displaySession || h.games()) }

// The conditions that more than one command or option has.
func hasRegional(h hostCaps) bool        { return h.info.RegionalSupported }
func hasGameImport(h hostCaps) bool      { return h.info.GameImportSupported }
func hasArchive(h hostCaps) bool         { return h.info.InstanceArchiveSupported }
func hasReports(h hostCaps) bool         { return h.info.Capabilities.Reports }
func hasFetch(h hostCaps) bool           { return h.info.Capabilities.ComponentsFetch }
func hasFrameGeneration(h hostCaps) bool { return h.info.Capabilities.FrameGeneration }
func hasDeviceProfiles(h hostCaps) bool  { return h.next.DeviceProfile }
func hasClassicBridge(h hostCaps) bool   { return h.classic.Bridge }
func hasClassicKernelSU(h hostCaps) bool { return h.classic.KernelSU }
func installsPackage(h hostCaps) bool    { return !h.packageByGUI }

var componentOptions = map[string]func(hostCaps) bool{
	"accept-license": hasFetch, "keep-downloads": hasFetch, "mirror": hasFetch, "mirror-url": hasFetch,
	"connect-timeout": hasFetch, "stall-timeout": hasFetch, "manifest-timeout": hasFetch, "test-free-space-mb": hasFetch,
	"play-store": func(h hostCaps) bool { return h.classic.PlayStore },
	"kernelsu":   hasClassicKernelSU, "lkm-sha256": hasClassicKernelSU,
	"frame-generation": hasFrameGeneration,
}

func (c *command) offered(h hostCaps) bool { return c.available == nil || c.available(h) }

func (c *command) listed(h hostCaps) bool { return !c.alias && c.offered(h) }

// commandHelp describes c with only the options that host h has.
func commandHelp(c *command, h hostCaps) HelpEntry {
	e := HelpEntry{Name: c.name, Usage: c.usage(), Summary: c.summary, Details: c.details, Options: []HelpOption{}}
	if !c.offered(h) {
		e.Details = "当前平台不支持此命令。"
		return e
	}
	for _, f := range c.flags {
		if ok := c.options[f.name]; ok != nil && !ok(h) {
			e.Usage = dropOption(e.Usage, f.name)
			continue
		}
		flag := "--" + f.name
		if f.arg != "" {
			flag += " " + f.arg
		}
		e.Options = append(e.Options, HelpOption{Flag: flag, Help: f.help})
	}
	hostHelp(&e, h)
	return e
}

// dropOption takes "[--name value]" out of a usage line with all that is inside the brackets, and only its own half out
// of "[--name | --other]".
func dropOption(usage, name string) string {
	usage = strings.Replace(usage, "[--"+name+" | ", "[", 1)
	open := " [--" + name
	for from := 0; ; {
		at := strings.Index(usage[from:], open)
		if at < 0 {
			return usage
		}
		start := from + at
		end := start + len(open)
		if usage[end] != ' ' && usage[end] != ']' { // a longer name
			from = end
			continue
		}
		for depth := 1; depth > 0; end++ {
			switch usage[end] {
			case '[':
				depth++
			case ']':
				depth--
			}
		}
		usage, from = usage[:start]+usage[end:], start
	}
}

// hostHelp words the commands of which host h has only a part. Where everything works, the texts stay as they are in
// the command table.
func hostHelp(e *HelpEntry, h hostCaps) {
	if h.displaySession {
		macHelp(e, (e.Name == "start" || e.Name == "window") && h.games())
	}
	switch e.Name {
	case "start":
		if !h.displaySession && !h.classic.Known {
			lines := []string{
				"无头启动。打开窗口需要 X11 或 XWayland 桌面。",
				"按 Ctrl+C 或 --timeout 到点只停止等待，模拟器会接着开机。再运行一次 start 会接管它，把没做完的设置补完。",
				"--launch 包名[/Activity] 在设置做完后打开应用，等它到前台，最多 30 秒。打不开不算开机失败，实例照常开着，结果在 --json 的 data.app。没装应用（app_not_installed）的退出码是 3，打不开（app_launch_failed）是 7，30 秒没到前台（timeout）是 6。",
			}
			if h.window() {
				lines[0] = "默认无头启动。--window 打开实例的窗口，也能给运行中的无头实例接上窗口。带窗口运行时再给 --headless 会报错（busy），要换先 stop 再 start。"
			}
			e.Details = strings.Join(lines, "\n")
			for i := range e.Options {
				switch e.Options[i].Flag {
				case "--window":
					e.Options[i].Help = "带窗口开机（默认无头），运行中的无头实例会接上窗口"
				case "--headless":
					e.Options[i].Help = "无头开机（默认）"
				}
			}
		}
		if h.games() {
			e.Details = strings.Join([]string{
				e.Details,
				"--window 和 --launch 一起用时，确认不了模拟器窗口就不打开应用，报 launch_failed，刚开机的实例继续运行。应用到前台后最多再等 5 秒，在 data.game.window 里报告游戏画面：drawn（已画出）、timeout 或 unavailable。",
				"再加 --wait 会等到游戏退出：连续 12 秒不在前台、主进程也不在才算退出，切到登录页不算。结束等待不会关闭游戏或模拟器。data.game.end 是 exited、stopped、rebooted、disconnected 或 canceled。启动期间模拟器退出或重启时 interrupted 为 true，退出码是 7，失去连接是 6，取消是 8。",
			}, "\n")
		}
	case "window":
		if !h.hideWindow {
			e.Summary = "打开或关闭实例的窗口"
			e.Details = "show 打开实例的窗口，已经打开时不变。detach 关闭窗口，实例继续无头运行。需要 X11 或 XWayland 桌面，以及 Fishtank。"
		}
	case "set":
		if !h.next.Diagnostics {
			e.Summary = "修改实例设置"
			e.Details = "至少给一个选项，改动下次开机生效。"
		}
	case "disk":
		if !h.next.Disk.Trim {
			e.Usage = "modavd disk <i> info|share|shared|verify-shared|detach"
			e.Summary = "查看数据盘占用，管理共享数据盘"
			e.Details = "info 只读查看数据盘大小和宿主占用。其余操作须先关机。share 按内容合并数据盘或补建索引，shared 查看共享和独占空间，verify-shared 首次建立索引，已有索引时校验底盘，detach 恢复独立盘。合并或恢复时可能需要一整份数据盘的临时空间。请一起备份整个 avd 目录（含隐藏文件）和 mas-avd.json。"
		}
	case "update":
		if !installsPackage(h) {
			e.Usage = "modavd update [status|check] [--channel stable|beta]"
			e.Summary = "查看整包版本，检查更新"
			e.Details = "status（默认）只看本地。check 从 GitHub 查最新的 Linux x64 整包，查不了是退出码 9（update_unavailable）。更新通道按这个根目录的设置，--channel 只管这一次。\n安装在管理器里做：运行根目录里的 modavd-gui，在「设置」里点「更新」。"
		}
	case "playstore":
		if !h.next.PlayStore {
			e.Usage = "modavd playstore <i> status"
			e.Summary = "查看 Google Play 商店"
			e.Details = "实例的系统镜像自带 Google Play 商店，关机时也返回 built-in。"
		}
	case "components":
		if !hasFetch(h) {
			e.Usage = "modavd components [status [--engine next]]"
			e.Summary = "查看 adb、系统镜像和模拟器组件"
			e.Details = "列出组件是否齐全，和 check 里的组件一样。"
			if h.info.ManualSDKAdvice != "" {
				e.Details += "\n" + h.info.ManualSDKAdvice
			}
		}
	case "keymap":
		if !hasGameImport(h) {
			e.Usage = strings.Replace(e.Usage, " | sources [--vendor ID]", "", 1)
			e.Details = "get 读取实例文件。recordings 读取操作录制库，save-recordings 从标准输入保存完整录制库。save 从标准输入读入完整草稿，import 从标准输入读入原生交换文件并添加独立副本。replace 替换指定方案并保留一次撤销，undo-replace 恢复方案。export 导出方案或独立宏。macro-backups 列出回退前的 v2 备份版本号，export 配合 --macros 和 --backup-revision 可取回宏库。首次写入宏库加 --upgrade-v2 备份并升级，restore-v1 恢复升级前的方案。preview-ldplayer-macro 从标准输入检查单条雷电宏文本。validate 校验标准输入，--exchange 校验原生交换文件。命令输出 UTF-8 JSON。preview-import 从标准输入预览厂商方案，import 复用预览选项，部分转换须加 --allow-partial。"
		}
	}
}
