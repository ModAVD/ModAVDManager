// Copyright 2026 jinghero. SPDX-License-Identifier: AGPL-3.0-or-later
//go:build !windows

package ui

import "modavd/internal/errs"

func pickGameFolder(string) (string, error) {
	return "", errs.New(errs.Unsupported, "从模拟器导入游戏需要 Windows")
}
