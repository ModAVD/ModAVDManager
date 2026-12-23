//go:build linux && amd64

package ui

import (
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"time"

	"modavd/internal/emu"
	"modavd/internal/errs"
)

func shellOpen(target string) error {
	if HeadlessHost() {
		return errs.New(errs.Unsupported, "在 Linux 上打开目录或主页需要桌面环境和 xdg-open")
	}
	if target != homepageURL && target != emu.PlayStoreUncertifiedURL {
		// Absolute paths cannot be mistaken for options or URI schemes.
		if !filepath.IsAbs(target) {
			return os.ErrInvalid
		}
		st, err := os.Stat(target)
		if err != nil {
			return err
		}
		if !st.IsDir() {
			return syscall.ENOTDIR
		}
	}
	cmd := exec.Command("xdg-open", target)
	if err := cmd.Start(); err != nil {
		return err
	}
	// Report immediate failures. Some desktop handlers stay alive until the
	// file manager closes, so reap them without blocking the HTTP request.
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		return err
	case <-time.After(time.Second):
		return nil
	}
}
