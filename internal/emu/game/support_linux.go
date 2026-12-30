//go:build linux && amd64

package game

import (
	"modavd/internal/engine"
	"modavd/internal/root"
)

func Supported(bool) bool {
	return engine.Next.Runtime().Window == engine.WindowManager && root.CurrentPlatform().X11Display()
}
