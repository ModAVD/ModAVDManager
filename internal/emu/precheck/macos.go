package precheck

import "modavd/internal/root"

func macPreviewItem(f EmulatorFacts) CheckItem {
	ok := f.Present && f.Version == root.StockPreviewVersion
	item := CheckItem{ID: "emulator", Title: "模拟器版本", OK: checkOK(ok), Blocking: true,
		Reason: "Android Emulator Preview " + f.Version}
	if !ok {
		item.Reason = "缺少通过校验的 macOS ARM64 Next 引擎"
		item.Advice = root.MacOSNextProgramAdvice
	}
	return item
}
