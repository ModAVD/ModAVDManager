package window

import (
	"slices"
	"strings"

	"modavd/internal/errs"
)

// ModeRequest is the caller's explicit mode of an already-running instance.
type ModeRequest struct {
	Window   bool
	Headless bool
}

// ClassicWindowed tells a windowed qemu from a headless one by its executable and command line: for -no-window the
// emulator starts the -headless build of qemu (main-emulator.cpp; on Linux and macOS both builds have the same name)
// and passes -no-window on to it.
func ClassicWindowed(name string, cmdline []string, cmdlineErr error) (windowed, known bool) {
	if strings.Contains(strings.ToLower(name), "-headless") {
		return false, true
	}
	if cmdlineErr != nil {
		return false, false
	}
	return !slices.Contains(cmdline, "-no-window"), true
}

// AdoptionConflict is the error of a start that would adopt instance i running the other way than opt asks for
// (windowed: how it runs now). Switching would take a restart, which nobody asked for: the caller shuts it down first.
func AdoptionConflict(i int, opt ModeRequest, windowed bool) error {
	switch {
	case opt.Window && !windowed:
		return errs.WithDetails(errs.Newf(errs.Busy, "实例 %d 正在后台运行，不能直接切换为带窗口运行", i).
			WithAdvice("请先正常关机，再用所需方式开机"), map[string]string{errs.Reason: "window_mismatch"})
	case opt.Headless && windowed:
		return errs.WithDetails(errs.Newf(errs.Busy, "实例 %d 正在窗口中运行，不能直接切换为后台运行", i).
			WithAdvice("请先正常关机，再用所需方式开机"), map[string]string{errs.Reason: "window_mismatch"})
	}
	return nil
}
