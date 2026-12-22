package cli

import "slices"

func macComponentsHelp(flags []flagSpec) (string, string, []flagSpec) {
	args := "[status [--engine next]] | source [auto|googledownloads_cn|tencent|google] | fetch [--engine next] [--accept-license] [--mirror ID] [--mirror-url URL] [--keep-downloads]"
	details := "status（默认）检查 Next、SDK 工具、adb 和 Android 17 Google Play arm64-v8a 镜像。fetch 按 Google 许可协议补齐 adb 和镜像（约 2.2 GB），不下载引擎。使用 --json 补全时须明确同意许可并传入 --accept-license。"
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
		case "kernelsu", "play-store", "lkm-sha256", "yes":
			return true
		}
		return false
	})
	return args, details, flags
}
