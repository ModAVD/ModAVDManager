package window

import (
	"fmt"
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
	const asIs = "（不指定 --window / --headless 就照原样接管）"
	switch {
	case opt.Window && !windowed:
		return errs.WithDetails(errs.Newf(errs.Busy, "ModAVD 实例 %d 正以无头方式运行，运行中不能换成带窗口", i).
			WithAdvice(fmt.Sprintf("先关机再换：modavd stop %d，再 modavd start %d --window%s", i, i, asIs)), map[string]string{errs.Reason: "window_mismatch"})
	case opt.Headless && windowed:
		return errs.WithDetails(errs.Newf(errs.Busy, "ModAVD 实例 %d 正带窗口运行，运行中不能换成无头", i).
			WithAdvice(fmt.Sprintf("先关机再换：modavd stop %d，再 modavd start %d --headless%s", i, i, asIs)), map[string]string{errs.Reason: "window_mismatch"})
	}
	return nil
}
