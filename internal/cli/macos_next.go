package cli

import (
	"slices"

	"modavd/internal/engine"
)

func macComponentsHelp(flags []flagSpec) (string, []flagSpec) {
	args := "[status [--engine next]] | source [auto|googledownloads_cn|tencent|google] | fetch [--engine next] [--accept-license] [--mirror ID] [--mirror-url URL] [--keep-downloads]"
	for i := range flags {
		switch flags[i].name {
		case "engine":
			flags[i].arg, flags[i].help = "next", "只支持 Android 17 新引擎（默认）"
		case "keep-downloads":
			flags[i].help = "安装后保留 downloads 中的压缩包（约 2.2 GB）"
		}
	}
	flags = slices.DeleteFunc(flags, func(f flagSpec) bool {
		switch f.name {
		case "kernelsu", "lkm-sha256", "yes":
			return true
		}
		return false
	})
	return args, flags
}

// Keep parsing unsupported switches so every caller gets a specific
// explanation, but advertise only the capabilities of this installation.
func macHeadlessHelp(entry *HelpEntry) {
	macDisplayHelp(entry, engine.Next.Runtime().Window == engine.WindowManager)
}

func macDisplayHelp(entry *HelpEntry, bound bool) {
	if !bound && (entry.Name == "play" || entry.Name == "window") {
		entry.Summary = "需要先绑定 NextDisplay 独立窗口"
		entry.Details = "当前仅可无头启动。绑定本机窗口程序并通过签名校验后才能使用此命令。"
		return
	}
	switch entry.Name {
	case "window":
		entry.Usage = "modavd window <i> show|hide|detach"
		entry.Details = "show 显示或新开独立窗口，hide 暂时隐藏，detach 关闭窗口并保持实例运行。"
	case "play":
		entry.Summary = "带独立窗口启动游戏，按需等游戏退出"
		entry.Details = "先确认独立窗口已就绪，再启动应用。加 --wait 持续观察本次开机，按 Ctrl+C 停止观察。"
	case "start":
		if bound {
			entry.Usage = "modavd start <i> [--window | --headless] [--timeout 300] [--launch 包名[/Activity]]"
			entry.Details = "默认无头启动。--window 在 Android 就绪后打开或激活独立窗口，窗口授权成功后才执行 --launch。关闭窗口不会关机。"
			entry.Options = slices.DeleteFunc(entry.Options, func(o HelpOption) bool { return o.Flag == "--no-bridge" })
			for i := range entry.Options {
				if entry.Options[i].Flag == "--window" {
					entry.Options[i].Help = "打开或激活 NextDisplay 独立窗口"
				}
			}
			return
		}
		entry.Usage = "modavd start <i> [--headless] [--timeout 300] [--launch 包名[/Activity]]"
		entry.Details = "macOS 仅支持无头启动。按 Ctrl+C 或 --timeout 到点只停止等待，模拟器会接着开机。再运行一次 start 会核验并接管同一实例。"
		entry.Options = slices.DeleteFunc(entry.Options, func(o HelpOption) bool { return o.Flag == "--window" || o.Flag == "--no-bridge" })
	case "stop":
		entry.Usage = "modavd stop <i> [--cancel-create] | stop --all"
		entry.Details = "关机前核对实例和私有 adb，成功同步客体数据后发送 emu kill。启动器或运行锁未释放会保留占用并报错。"
		entry.Options = slices.DeleteFunc(entry.Options, func(o HelpOption) bool { return o.Flag == "--force" })
	case "components":
		entry.Options = slices.DeleteFunc(entry.Options, func(o HelpOption) bool { return o.Flag == "--play-store" })
	case "create":
		entry.Options = slices.DeleteFunc(entry.Options, func(o HelpOption) bool { return o.Flag == "--data-encryption encrypted|none" })
	}
}
