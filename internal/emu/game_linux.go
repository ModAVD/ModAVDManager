//go:build linux && amd64

package emu

import (
	"os"
	"strings"

	"modavd/internal/engine"
)

func GameSessionsSupported() bool {
	return engine.Next.Runtime().Window == engine.WindowManager && strings.TrimSpace(os.Getenv("DISPLAY")) != ""
}
