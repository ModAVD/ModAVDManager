//go:build !windows

// Copyright 2026 jinghero. All rights reserved.

package regional

import "fmt"

func HostLanguage() (string, error) {
	return "", fmt.Errorf("跟随电脑的界面语言仅支持 Windows")
}
func HostTimeZone() (string, error) { return "", fmt.Errorf("跟随电脑的时区仅支持 Windows") }
