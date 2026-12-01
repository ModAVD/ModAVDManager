// Copyright 2026 Ji Mao Cai
// SPDX-License-Identifier: AGPL-3.0-or-later

//go:build !windows

package emu

import (
	"context"
	"modavd/internal/host"
)

func (w *bootWatch) watchHost(context.Context) {}

func (m *Manager) recordStoppedQemu(i int, p host.Process) {}
