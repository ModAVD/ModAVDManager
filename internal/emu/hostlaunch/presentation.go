package hostlaunch

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"modavd/internal/avd"
	"modavd/internal/engine"
	"modavd/internal/errs"
	"modavd/internal/instsettings"
	"modavd/internal/jsonord"
	"modavd/internal/keymap"
	"modavd/internal/logx"
	"modavd/internal/root"
)

// Presentation is one boot's display and audio settings. ArgsOptions keeps the
// same values available to the command-line builder and the diagnostic log.
type Presentation struct {
	ArgsOptions
	soundMode avd.SoundMode
}

// ApplyPresentation is called after launch admission while the existing setup
// locks are held. Display errors are fatal; FPS/audio writes are best effort as before.
func ApplyPresentation(r *root.Root, inst *avd.Instance, settings instsettings.Settings, k engine.Kind, window bool, log *logx.Logger, pictures func() (string, string)) (Presentation, error) {
	i := inst.Index
	// Before config.ini has the new canvas: an interrupted start must not lose it.
	if avd.NeedsRotationReset(r, i) && !avd.RotationResetPending(r, i) {
		if err := r.UpdateInstanceMeta(i, map[string]*jsonord.Value{avd.RotationResetKey: jsonord.NewBool(true)}); err != nil {
			return Presentation{}, err
		}
	}
	wrote, err := avd.ApplyDisplay(r, i)
	if err != nil {
		var e *errs.Error
		if errors.As(err, &e) {
			return Presentation{}, e
		}
		return Presentation{}, errs.Wrap(errs.Internal, err, fmt.Sprintf("实例 %d 无法保存显示设置", i)).WithOutput(err.Error())
	}
	if wrote {
		// Display normalizes the config read before the write the same way ApplyDisplay did
		w, h, dpi := inst.Display(avd.DPIMeta(r.InstanceMeta(i)))
		log.Infof("实例 %d 显示设为 %d×%d、DPI %d、不显示导航栏（已写入 config.ini）", i, w, h, dpi)
	}
	if avd.UprightCanvas(k) {
		// A failure leaves key mappings that do not match the screen; the next boot tries again.
		if in, err := avd.Get(r, i); err != nil {
			log.Warnf("实例 %d 的按键方案没能按画面方向调整，下次开机再试: %v", i, err)
		} else if turned, err := keymap.TurnCanvas(context.Background(), r, i, in.Orientation() == avd.OrientationPortrait); err != nil {
			log.Warnf("实例 %d 的按键方案没能按画面方向调整，下次开机再试: %v", i, err)
		} else if turned {
			log.Infof("实例 %d 的按键方案和录制已按新的画面方向调整", i)
		}
	}
	if k == engine.Classic {
		// ModAVD/ModAVD#286: a frame rate from before the three steps (36, 45 ...) is taken to its step now. A failure
		// only means this boot runs at the old rate: said, not stopping the start.
		if from, to, wrote, err := avd.ApplyFPS(r, i); err != nil {
			log.Warnf("实例 %d 的帧率没能调整到 15 / 30 / 60 中的一档（config.ini 里是 %d），这次照原样开机: %v", i, from, err)
		} else if wrote {
			log.Infof("实例 %d 的%s，已写入 config.ini", i, avd.FPSAdjusted(from, to))
		}
	}
	if k == engine.Next {
		// The emulator reads config.ini's hw.lcd.vsync as it is: an unusable saved rate (the settings page already asks for a
		// repair) is written as 60 for this boot, nothing else is touched. A failure only leaves the old value behind.
		if from, wrote, err := avd.ApplyNextFPS(r, i); err != nil {
			log.Warnf("实例 %d 的帧率（config.ini 里是 %q）没能改成 60，这次照原样开机: %v", i, from, err)
		} else if wrote {
			log.Warnf("实例 %d config.ini 里的帧率 %q 不可用，这次按 60 开机，已写入 config.ini", i, from)
		}
	}

	headless := !window
	// ModAVD/ModAVD#373: the sound mode and the way this boot runs decide whether it gets a sound card; config.ini's
	// hw.audio* say the same. A failed write only leaves those keys behind (the arguments are the real switch).
	soundMode := avd.SoundModeMeta(r.InstanceMeta(i))
	sound := soundMode.Card(headless)
	if _, err := avd.ApplySound(r, i, sound); err != nil {
		log.Warnf("实例 %d 的声音设置没能写进 config.ini，这次照样按开机参数开机: %v", i, err)
	}
	var savePath string
	if k.Runtime().Window != engine.WindowNone {
		savePath = ScreenshotSavePath(log, pictures)
	}
	o := ArgsOptions{Headless: headless, Sound: sound, SavePath: savePath,
		GPUMode: inst.GPUMode(settings)}
	return Presentation{ArgsOptions: o, soundMode: soundMode}, nil
}

// LogAndEnvironment preserves the engine's environment ordering and logs
// exactly the presentation chosen before adding engine-specific options.
func (presentation Presentation) LogAndEnvironment(inst *avd.Instance, k engine.Kind, memoryMB int, settings instsettings.Settings, regionalEnv, args []string, log *logx.Logger) []string {
	i := inst.Index
	mode := "带窗口"
	if presentation.Headless {
		mode = "无头"
	}
	cpu := "?"
	if n, ok := inst.CPU(); ok {
		cpu = strconv.Itoa(n)
	}
	balloon := "气球开，"
	if !root.CurrentPlatform().Windows() {
		balloon = ""
	}
	card := "不带声卡"
	if presentation.Sound {
		card = "带声卡"
	} else if presentation.soundMode == avd.SoundWindow {
		card = "不带声卡（声音只在带窗口时开启）"
	}
	// whpx_kernel_irqchip of modavd.toml (ModAVD/ModAVD#487, #491); ANDROID_EMU_WHPX_KERNEL_IRQCHIP set in modavd's own
	// environment is inherited as it is and adds nothing here. It is a classic qemu setting.
	var settingsEnv []string
	packaged := k.Runtime().Launch == engine.LaunchPackage
	if packaged {
		settingsEnv = settings.NextEngineEnv()
	} else {
		settingsEnv = settings.EmulatorEnv(root.CurrentPlatform().Windows())
	}
	extra := ""
	if added := append(slices.Clone(regionalEnv), settingsEnv...); len(added) > 0 {
		extra = "，" + strings.Join(added, "，")
	}
	if packaged {
		// The new engine gets none of the classic sound/display switches
		// (it always runs without a window; the manager opens its own).
		audio := "带声卡"
		if !presentation.Sound {
			audio = "不带声卡（-no-audio）"
		}
		switched := ""
		if len(settingsEnv) > 0 {
			switched = "，" + strings.Join(settingsEnv, "，")
		}
		log.Infof("启动 ModAVD 实例 %d（新引擎，无头（-no-window），%d MB / %s 核，%s，ANDROID_EMU_VK_HIDE_REBAR=%s%s）: emulator %s",
			i, memoryMB, cpu, audio, HideRebar, switched, strings.Join(args, " "))
	} else {
		width, height, _ := inst.Display(0)
		log.Infof("启动 ModAVD 实例 %d（%s，%d×%d %d Hz，%d MB / %s 核，%s%s，ANDROID_EMU_VK_HIDE_REBAR=%s%s）: emulator %s",
			i, mode, width, height, inst.FPS(), memoryMB, cpu, balloon, card, HideRebar, extra, strings.Join(args, " "))
	}
	env := append(regionalEnv, settingsEnv...)
	return env
}
