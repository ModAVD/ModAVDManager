package cli

func macComponentsHelp(flags []flagSpec) string {
	for i := range flags {
		switch flags[i].name {
		case "engine":
			flags[i].help = "只支持 Android 17 新引擎（默认）"
		case "keep-downloads":
			flags[i].help = "安装后保留 downloads 中的压缩包（约 2.2 GB）"
		}
	}
	return "[status [--engine next]] | source [auto|googledownloads_cn|tencent|google] | fetch [--engine next] [--accept-license] [--mirror ID] [--mirror-url URL] [--keep-downloads]"
}

// macHelp words the commands that go through the display session. bound: a window program is configured and verified.
func macHelp(e *HelpEntry, bound bool) {
	switch e.Name {
	case "start":
		e.Details = "macOS 仅支持无头启动。按 Ctrl+C 或 --timeout 到点只停止等待，模拟器会接着开机。再运行一次 start 会核验并接管同一实例。"
		if bound {
			e.Details = "默认无头启动。--window 在 Android 就绪后打开或激活独立窗口，窗口授权成功后才执行 --launch。关闭窗口不会关机。"
			for i := range e.Options {
				if e.Options[i].Flag == "--window" {
					e.Options[i].Help = "打开或激活 NextDisplay 独立窗口"
				}
			}
		}
	case "window":
		if !bound {
			e.Summary = "需要先绑定 NextDisplay 独立窗口"
			e.Details = "当前仅可无头启动。绑定本机窗口程序并通过签名校验后才能使用此命令。"
			return
		}
		e.Usage = "modavd window <i> show|hide|detach"
		e.Details = "show 显示或新开独立窗口，hide 暂时隐藏，detach 关闭窗口并保持实例运行。"
	case "stop":
		e.Details = "关机前核对实例和私有 adb，成功同步客体数据后发送 emu kill。启动器或运行锁未释放会保留占用并报错。"
	}
}
