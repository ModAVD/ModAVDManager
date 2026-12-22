package precheck

import "modavd/internal/root"

const macProgramAdvice = "请在两个同级目录分别准备 macOS ARM64 SDK 工具 37.3.10 和 Next 37.1.11（engine-next），再补齐 Android 17 Google Play arm64-v8a 镜像"

func macPreviewItem(f EmulatorFacts) CheckItem {
	ok := f.Present && f.Version == root.StockPreviewVersion
	item := CheckItem{ID: "emulator", Title: "模拟器版本", OK: checkOK(ok), Blocking: true,
		Reason: "Android Emulator Preview " + f.Version}
	if !ok {
		item.Reason = "缺少通过校验的 macOS ARM64 Next 引擎"
		item.Advice = macProgramAdvice
	}
	return item
}
