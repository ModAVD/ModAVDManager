//go:build !windows

package remotemodule

import "modavd/internal/errs"

// Start is there on Windows only, like the phone port itself.
func Start(string, string, bool) (*Process, error) {
	return nil, errs.New(errs.Unsupported, "当前平台暂不支持远程访问模块")
}
