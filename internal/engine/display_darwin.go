//go:build darwin && arm64 && cgo

package engine

import "modavd/internal/macos"

func displayAvailable() bool {
	return macos.DisplayAvailable()
}
