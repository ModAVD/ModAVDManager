// Copyright 2026 Ji Mao Cai
// SPDX-License-Identifier: AGPL-3.0-or-later

//go:build !windows

package watch

import "context"

// WatchHost is a no-op off Windows.
func (w *BootWatch) WatchHost(context.Context) {}

// recordMemory: the counters are read on Windows only.
func (w *BootWatch) recordMemory(context.Context) {}
