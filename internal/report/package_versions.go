package report

import (
	"fmt"
	"runtime"

	"modavd/internal/buildinfo"
	"modavd/internal/root"
)

func packageVersionLines(r *root.Root) []string {
	pkg := "整包：读不到版本"
	if major, minor, patch, ok := r.InstalledVersion(); ok {
		pkg = fmt.Sprintf("整包：%d.%d.%d", major, minor, patch)
	}
	return []string{"管理器：" + buildinfo.Version + "（" + runtime.Version() + "）", pkg}
}
