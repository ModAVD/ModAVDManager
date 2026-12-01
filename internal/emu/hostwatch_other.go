//go:build !windows

package emu

import (
	"context"
	"modavd/internal/host"
)

func (w *bootWatch) watchHost(context.Context) {}

func (m *Manager) recordStoppedQemu(i int, p host.Process) {}
