// Copyright 2026 jinghero. SPDX-License-Identifier: AGPL-3.0-or-later
//go:build !windows

package ui

import "modavd/internal/errs"

func pickGameFolder(string) (string, error) {
	return "", errs.New(errs.Unsupported, "从模拟器导入游戏需要 Windows")
}

// apkDialog: elsewhere the page picks the APK and sends it.
const apkDialog = false

func pickAPKFile(string) (string, error) {
	return "", errs.New(errs.Unsupported, "选择本机安装包需要 Windows")
}
