//go:build !windows && (!darwin || !arm64) && (!linux || !amd64)

package ui

import "modavd/internal/errs"

func shellOpen(string) error {
	return errs.New(errs.Unsupported, "当前平台暂不支持打开目录或浏览器")
}
