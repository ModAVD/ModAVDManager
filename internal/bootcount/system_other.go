//go:build !windows

package bootcount

import "runtime"

func hostSystem() (system, arch string) {
	if runtime.GOOS == "darwin" {
		return "macos", runtime.GOARCH
	}
	return runtime.GOOS, runtime.GOARCH
}
