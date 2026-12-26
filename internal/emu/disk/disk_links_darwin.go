//go:build darwin && arm64 && cgo

package disk

import (
	"os"

	"modavd/internal/errs"
	"modavd/internal/host"
)

// CheckCompactOverlayLinks refuses symlinks/hardlinks on macOS APFS before compact.
func CheckCompactOverlayLinks(path string, info os.FileInfo) error {
	if err := host.CheckCompactFile(path, info); err != nil {
		return errs.Wrap(errs.Unsupported, err, "无法确认数据盘文件是否独立，不能安全整理").WithOutput(err.Error()).WithAdvice("请先备份实例，再把这个文件换成它的完整副本")
	}
	return nil
}
