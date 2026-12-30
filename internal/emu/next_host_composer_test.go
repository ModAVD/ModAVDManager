package emu

import (
	"testing"

	"modavd/internal/engine"
	"modavd/internal/instsettings"
	"modavd/internal/logx"
)

// A modavd.toml copied from another computer must not keep a macOS instance from starting.
func TestNextHostComposerOff(t *testing.T) {
	for _, c := range []struct {
		value     string
		process   engine.ProcessModel
		off, warn bool
	}{
		{"on", engine.WindowsNextProcess, false, false},
		{"off", engine.WindowsNextProcess, true, false},
		{"off", engine.LinuxNextProcess, true, false},
		{"on", engine.DarwinNextProcess, false, false},
		{"off", engine.DarwinNextProcess, false, true},
	} {
		warned := false
		m := &Manager{Log: logx.New(func(level logx.Level, _ string) { warned = warned || level == logx.Warn })}
		s := instsettings.Defaults()
		s.NextHostComposer = c.value
		if off := m.nextHostComposerOff(1, c.process, s); off != c.off || warned != c.warn {
			t.Errorf("%s on %v: off %t warned %t", c.value, c.process, off, warned)
		}
	}
}
