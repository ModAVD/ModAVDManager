package guesttune

import (
	"context"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"modavd/internal/avd"
	"modavd/internal/emu/contract"
	"modavd/internal/errs"
)

// A portrait instance lets apps request landscape; a landscape instance keeps
// its fixed display for automation. Reapply the policy because Android saves
// fixed-to-user-rotation across boots, including on older portrait instances.
//
// A failure is only a warning, as before: a slow or dropped adb shell right after boot must not fail the start.
// Each attempt holds the config lock for at most bootRotationTimeout, so a title-bar callback waiting for it
// (root's 10-second lock wait) still gets through.
// The error is the first failure for a caller that records it (the new engine's first-boot setup); the classic
// path ignores it, since a slow or dropped adb shell right after boot must not fail the start there either.
func (m Service) SetupOrientation(ctx context.Context, inst *avd.Instance, orientation string, clicked func(int) (string, int, bool)) error {
	i := inst.Index
	var firstErr error
	if res := m.Shell(ctx, i, "wm set-letterbox-style --isEducationEnabled false", 0); res.Code != 0 {
		firstErr = errs.Newf(errs.Internal, "实例 %d 未能关闭屏幕比例提示", i).WithOutput(fmt.Sprintf("exit %d: %s", res.Code, contract.Tail(res.Out, 200)))
		m.Log.Warnf("%s", firstErr)
		m.Log.Infof("%s", errs.LogText(firstErr))
	}
	if orientation == "" {
		return firstErr // Only the letterbox setting is lost on a guest-only reboot.
	}
	var (
		rot   int
		fixed string
		err   error
	)
	for attempt := 1; attempt <= bootRotationAttempts; attempt++ {
		if ctx.Err() != nil {
			return firstErr
		}
		rot, fixed, err = m.applyBootRotation(ctx, inst, orientation, clicked)
		if err == nil {
			break
		}
	}
	if err != nil {
		m.Log.Warnf("%s", err)
		if errs.OutputOf(err) != "" {
			m.Log.Infof("%s", errs.LogText(err))
		}
		return err
	}
	rotation := m.Shell(ctx, i, "dumpsys window displays | grep -m1 -oE mDisplayRotation=ROTATION_[0-9]+", 0)
	text := "横屏"
	if fixed == "disabled" {
		text = "竖屏"
	}
	m.Log.Infof("实例 %d 方向: %s，user_rotation=%d，fixed-to-user-rotation=%s，当前 %s", i, text, rot, fixed, parseRotation(rotation.Out))
	return firstErr
}

const (
	bootRotationAttempts = 2
	bootRotationTimeout  = 5 * time.Second
)

// applyBootRotation is one attempt of setupOrientation under the config lock. A title-bar turn recorded in the
// setup marker of this qemu wins over the launch setting.
func (m Service) applyBootRotation(ctx context.Context, inst *avd.Instance, orientation string, clicked func(int) (string, int, bool)) (int, string, error) {
	i := inst.Index
	lock, err := m.Root.LockInstanceConfig(i)
	if err != nil {
		return 0, "", err
	}
	defer lock.Unlock()
	rot := BootUserRotation(inst, orientation)
	if clicked != nil {
		if o, n, ok := clicked(i); ok && n >= 0 && n <= 3 {
			orientation, rot = o, n
		}
	}
	fixed, err := m.ApplyUserRotation(ctx, i, orientation, rot, bootRotationTimeout)
	return rot, fixed, err
}

func (m Service) ApplyUserRotation(ctx context.Context, i int, orientation string, rot int, timeout time.Duration) (string, error) {
	fixed := "enabled"
	if orientation == avd.OrientationPortrait {
		fixed = "disabled"
	}
	cmd := fmt.Sprintf("wm user-rotation lock %d && wm fixed-to-user-rotation %s", rot, fixed)
	if res := m.Shell(ctx, i, cmd, timeout); res.Code != 0 {
		return "", errs.Newf(errs.NotReady, "实例 %d 未能切换屏幕方向", i).
			WithOutput(fmt.Sprintf("%s (exit %d): %s", cmd, res.Code, contract.Tail(res.Out, 200))).WithAdvice("重新启动实例后再试")
	}
	return fixed, nil
}

// hardware-qemu.ini describes the running canvas. Its initial orientation is the
// boot animation's orientation, so the target comes from the launch setting.
func BootUserRotation(inst *avd.Instance, orientation string) int {
	width, height, _ := inst.Display(0)
	if hw, err := avd.ReadIni(filepath.Join(inst.Dir, "hardware-qemu.ini")); err == nil {
		w, _ := strconv.Atoi(hw.Value("hw.lcd.width"))
		h, _ := strconv.Atoi(hw.Value("hw.lcd.height"))
		if w > 0 && h > 0 {
			width, height = w, h
		}
	}
	return userRotationFor(orientation, width, height)
}

// Match the emulator window: its skin turns in the opposite direction to Android.
func userRotationFor(orientation string, width, height int) int {
	if orientation == avd.OrientationPortrait && width > height {
		return 3
	}
	if orientation == avd.OrientationLandscape && height > width {
		return 1
	}
	return 0
}

// parseRotation takes the mDisplayRotation= line only: when grep -m1 exits early dumpsys adds a "Broken pipe" line.
func parseRotation(out string) string {
	for _, line := range contract.OutputLines(out) {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "mDisplayRotation=") {
			_, v, _ := strings.Cut(line, "=")
			return v
		}
	}
	return "读不到"
}
