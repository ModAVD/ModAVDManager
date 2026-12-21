//go:build !windows && (!darwin || !arm64 || !cgo)

package disk

import (
	"os"

	"modavd/internal/errs"
)

// CheckCompactOverlayLinks is unsupported on platforms without durable compact support.
func CheckCompactOverlayLinks(string, os.FileInfo) error {
	return errs.New(errs.Unsupported, "当前平台暂不支持此操作")
}
