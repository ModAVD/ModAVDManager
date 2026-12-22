package cli

import "slices"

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
// explanation, but advertise only capabilities of the headless engine.
func macHeadlessHelp(entry *HelpEntry) {
	switch entry.Name {
	case "start":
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
