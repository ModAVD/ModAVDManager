//go:build linux && amd64

package game

import (
	"os"
	"strings"

	"modavd/internal/engine"
)

func Supported(bool) bool {
	return engine.Next.Runtime().Window == engine.WindowManager && strings.TrimSpace(os.Getenv("DISPLAY")) != ""
}
