//go:build darwin && arm64 && cgo

package emu

import "modavd/internal/engine"

func GameSessionsSupported() bool { return engine.Next.Runtime().Window == engine.WindowManager }
