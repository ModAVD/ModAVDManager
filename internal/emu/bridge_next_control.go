package emu

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"modavd/internal/adb"
	"modavd/internal/avd"
	"modavd/internal/engine"
	"modavd/internal/errs"
	"modavd/internal/guestpatch"
	"modavd/internal/instsettings"
	"modavd/internal/jsonord"
)

// Next has no writable system or classic snapshot. A never-enabled instance,
// an interrupted transaction, or a different pair always boots stock. Only
// the holder of the bridge lock may try the pinned pair before committing it.
const nextBridgeRecovery = "restore-stock"

func nextBridgeID() string {
	f := nextBridgeProfile().Files
	return guestpatch.SHA256Hex([]byte(f[0].SHA256 + f[1].SHA256))
}

func nextBridgeSupported(in *avd.Instance) bool {
	if !in.NextPlay() || !bridgeGuestSupported(in.Config) {
		return false
	}
	spec, ok := engine.For(in.Engine)
	return ok && spec.Features.ModuleBridge && engine.Offered(spec)
}

func (m *Manager) nextBridgePair() (*nextBridgePair, error) {
	return readNextBridge(filepath.Join(m.Root.EngineEmulatorDir(), "bridge-next"), nextBridgeProfile())
}

// A bridge built for a different translator cannot share the table patch.
// Prefer the stock translation library for auto only. Never change TOML or
// override an explicit request for the patch or an opt-out from KernelSU.
func nextBridgeSettings(s *instsettings.Settings) error {
	if s.NextKernelSU == "off" {
		return errs.New(errs.NotReady, "新引擎执行桥需要启用 KernelSU")
	}
	if s.NDKTablePatch && s.Source(instsettings.KeyNDKTablePatch) != instsettings.Auto {
		return errs.New(errs.NotReady, "新引擎执行桥需要原厂转译库，请将 guest.ndk_table_patch 设为 false 或 auto")
	}
	if _, err := encodeNextBridgeLists(s); err != nil {
		return err
	}
	s.NDKTablePatch = false
	return nil
}

// A per-boot copy is consumed by both launch and normal module maintenance.
// A disabled boot, including --no-bridge, sends no list and cannot select
// the bridge. A watch must not withdraw a live module or republish lists.
func (m *Manager) prepareNextBridge(in *avd.Instance, opt *StartOptions, s *instsettings.Settings) (*avd.Instance, error) {
	if in.Engine != engine.Next {
		if opt.nextBridgeAction != "" {
			return nil, errs.New(errs.NotReady, "实例的执行桥设置已变，请重试")
		}
		return in, nil
	}
	if !opt.bridgeLocked && opt.watchQemu == nil && m.lockHeld(in.Index, "bridge") {
		return nil, errs.Newf(errs.Busy, "实例 %d 有操作正在进行，请等结束后重试", in.Index)
	}
	copy := *in
	copy.NextBridge = ""
	trial := opt.nextBridgeAction == "install"
	if opt.nextBridgeAction != "" && (!opt.bridgeLocked || in.NextBridge != nextBridgeRecovery || !nextBridgeSupported(in)) {
		return nil, errs.New(errs.NotReady, "实例的执行桥设置已变，请重试")
	}
	if !trial && (in.NextBridge != nextBridgeID() || !nextBridgeSupported(in)) {
		return &copy, nil
	}
	// Recheck the opt-in under the start lock. A queued start may have
	// discovered this instance before an uninstall or recovery finished.
	meta := m.Root.InstanceMeta(in.Index)
	state, _ := meta.Get(avd.NextBridgeKey).Str()
	if kind, _ := engine.Of(meta); kind != engine.Next || state != in.NextBridge {
		return nil, errs.New(errs.NotReady, "实例的执行桥设置已变，请重试")
	}
	pair, err := m.nextBridgePair()
	if err != nil || pair == nil {
		err = errs.New(errs.NotReady, "新引擎执行桥文件缺失或校验失败，请检查整包")
	} else {
		err = nextBridgeSettings(s)
	}
	if err != nil {
		if trial {
			return nil, err
		}
		m.Log.Warnf("实例 %d 本次不开启新引擎执行桥：%v", in.Index, err)
		return &copy, nil
	}
	copy.NextBridge = nextBridgeID()
	opt.nextBridgeWanted = !opt.NoBridge && opt.watchQemu == nil
	return &copy, nil
}

func (m *Manager) setNextBridge(ctx context.Context, i int, old, state string) error {
	return m.Root.EditInstanceMetaContext(ctx, i, func(meta *jsonord.Obj) error {
		current, _ := meta.Get(avd.NextBridgeKey).Str()
		if kind, _ := engine.Of(meta); kind != engine.Next || current != old {
			return errs.New(errs.NotReady, "实例的执行桥设置已变，请重试")
		}
		if state == "" {
			meta.Delete(avd.NextBridgeKey)
		} else {
			meta.Set(avd.NextBridgeKey, jsonord.NewString(state))
		}
		return nil
	})
}

// A property by itself isn't evidence of a successful install. Use the B5
// read-only reader probe (Enforcing, boot complete, entry, both pinned files,
// property label and all lists); never print its output or trust a stale boot.
func nextBridgeVerified(r adb.Result, bootID string, baseline *nextBridgeLists) bool {
	lines := strings.Split(strings.ReplaceAll(r.Out, "\r\n", "\n"), "\n")
	if r.Code != 0 || len(lines) != 6 || !isUUID(bootID) || lines[0] != bootID || lines[5] != "ok" {
		return false
	}
	lists := nextBridgeLists(lines[1:4])
	for _, list := range lists {
		if !validNextCSV(list) {
			return false
		}
	}
	if baseline != nil {
		return *baseline == lists && lines[4] == ""
	}
	return lines[4] == "" || validNextMarker(lines[4])
}

func (m *Manager) confirmNextBridge(ctx context.Context, in *avd.Instance, bootID, action string, settings *instsettings.Settings) bool {
	if action == "install" {
		expected, err := encodeNextBridgeLists(settings)
		return err == nil && nextBridgeVerified(m.shell(ctx, in.Index, nextListsProbe(), 0), bootID, &expected)
	}
	// A stock cold boot needs neither a bridge nor KernelSU. Check the real
	// entry, not just a missing host flag, including the absence of both files.
	r := m.shell(ctx, in.Index, `set -e
[ "$(getprop sys.boot_completed)" = 1 ]
[ "$(getprop ro.dalvik.vm.native.bridge)" = libndk_translation.so ]
[ ! -e /system/lib64/libmodavd_bridge.so ]
[ ! -e /system/lib64/libmodavd_gate_next.so ]
cat /proc/sys/kernel/random/boot_id`, 0)
	return isUUID(bootID) && r.Code == 0 && r.Out == bootID
}

// finishNextBridgeStart runs after module setup and any first-boot restart.
func (m *Manager) finishNextBridgeStart(ctx context.Context, in *avd.Instance, mode bootSetup, bootID string,
	opt StartOptions, settings *instsettings.Settings, res *StartResult) {
	if mode != setupLaunched {
		return
	}
	// Regular starts preserve the fail-safe. An explicit locked install can
	// recover its verified stale trial once, through the normal cold restart.
	if opt.nextBridgeAction == "install" && opt.bridgeLocked && !opt.nextRestarted &&
		m.nextBridgeFallback(ctx, in.Index, bootID, true) == nextBridgeTrialCleared {
		res.nextRestart = true
		return
	}
	res.nextBridgeChecked = m.confirmNextBridge(ctx, in, bootID, opt.nextBridgeAction, settings)
}

const (
	nextBridgeTrialMarked   = "MODAVD_BRIDGE_FALLBACK"
	nextBridgeTrialUnmarked = "MODAVD_BRIDGE_FALLBACK_UNMARKED"
	nextBridgeTrialCleared  = "MODAVD_BRIDGE_TRIAL_CLEARED"
)

// nextBridgeFallback checks the active, pinned module on this completed
// boot, not the queued replacement. An empty receipt is not evidence of
// fallback. Only an explicit, locked install may clear a verified marker.
func (m *Manager) nextBridgeFallback(ctx context.Context, i int, bootID string, clearTrial bool) string {
	if !isUUID(bootID) {
		return ""
	}
	script, receipt := nextBridgeFallbackScript(bootID, clearTrial)
	got := m.shell(ctx, i, script, 0)
	if got.Code == 0 && (got.Out == receipt || !clearTrial && got.Out == nextBridgeTrialUnmarked) {
		return got.Out
	}
	return ""
}

func nextBridgeFallbackScript(bootID string, clearTrial bool) (script, receipt string) {
	f := nextBridgeProfile().Files
	script = `set -e
[ "$(getprop sys.boot_completed)" = 1 ]
[ "$(cat /proc/sys/kernel/random/boot_id)" = ` + bootID + ` ]
[ -n "$(getprop ro.boot.modavd.bridge.games)" ]
entry=$(getprop ro.dalvik.vm.native.bridge)
[ -n "$entry" ] && [ "$entry" != libmodavd_bridge.so ] || exit 1
su 0 sh -c ` + "'" + `set -e
[ "$(getenforce)" = Enforcing ]
[ "$(cat /proc/sys/kernel/random/boot_id)" = ` + bootID + ` ]
mod=` + nextModuleDir + `
[ "$(realpath "$mod")" = "$mod" ] && [ -d "$mod" ] && [ ! -L "$mod" ] || exit 1
[ "$(stat -c %u:%g "$mod")" = 0:0 ]
for flag in disable remove; do
  [ ! -e "$mod/$flag" ] && [ ! -L "$mod/$flag" ] || exit 1
done
` + nextBridgeDirCheck + `
bridge_pair_dir "$mod/bridge"
check() {
  digest=$(sha256sum "$mod/bridge/$1")
  [ "${digest%% *}" = "$2" ]
}
check ` + f[0].Name + " " + f[0].SHA256 + `
check ` + f[1].Name + " " + f[1].SHA256 + `
trial="$mod/.bridge-starting"
`
	if !clearTrial {
		script += `if [ ! -e "$trial" ] && [ ! -L "$trial" ]; then
  echo ` + nextBridgeTrialUnmarked + `
  exit 0
fi
`
	}
	script += `[ "$(realpath "$trial")" = "$trial" ] && [ -d "$trial" ] && [ ! -L "$trial" ] || exit 1
[ "$(stat -c %u:%g "$trial")" = 0:0 ]
`
	receipt = nextBridgeTrialMarked
	if clearTrial {
		script += `[ "$(getprop ro.dalvik.vm.native.bridge)" = libndk_translation.so ]
rmdir "$trial"
`
		receipt = nextBridgeTrialCleared
	}
	return script + "echo " + receipt + "'", receipt
}

// Only an explicit command, on a stopped instance. Never take down a game
// or run the classic PowerShell installer. The existing KernelSU lifecycle
// stages a single regular module; its boot hook alone selects the entry.
func (m *Manager) nextBridgeCommand(ctx context.Context, i int, action string) (*BridgeResult, *StartResult, error) {
	lock, err := m.lockBridgeOperation(i)
	if err != nil {
		return nil, nil, err
	}
	defer lock.Unlock()
	in, err := m.instance(i)
	if err != nil {
		return nil, nil, err
	}
	if !nextBridgeSupported(in) {
		return nil, nil, errs.New(errs.Unsupported, "执行桥只支持新引擎的 Android 17 Google Play 实例")
	}
	if err := requireBootableEngine(in); err != nil {
		return nil, nil, err
	}
	if in.NextBridge == "" || action == "install" {
		pair, err := m.nextBridgePair()
		if err != nil {
			return nil, nil, errs.New(errs.NotReady, "新引擎执行桥文件缺失或校验失败，请检查整包")
		}
		if pair == nil {
			return nil, nil, errs.New(errs.Unsupported, "当前整包没有新引擎执行桥")
		}
	}
	if err := m.notCreated(i, "不能装卸执行桥"); err != nil {
		return nil, nil, err
	}
	if err := m.overlayPendingError(i); err != nil {
		return nil, nil, err
	}
	if m.lockHeld(i, "start") || m.stopping(i) {
		return nil, nil, errs.Newf(errs.Busy, "实例 %d 有操作正在进行，请等结束后重试", i)
	}
	_, running, err := bridgeFindQemu(m, i)
	if err != nil {
		return nil, nil, err
	}
	result := &BridgeResult{Index: i, Action: action, ExitCode: -1, Warnings: []string{}}
	switch action {
	case "verify":
		if !running {
			return nil, nil, errs.Newf(errs.Unsupported, "实例 %d 没开机", i)
		}
		id := m.guestBootIDOf(ctx, i)()
		result.Installed = nextBridgeVerified(m.shell(ctx, i, nextListsProbe(), 0), id, nil)
		if !result.Installed {
			return result, nil, errs.New(errs.NotReady, "未能确认新引擎执行桥已加载")
		}
		result.ExitCode, result.Message = 0, fmt.Sprintf("实例 %d 已开机并核对执行桥", i)
		return result, nil, nil
	case "install", "uninstall", "restore":
	default:
		return nil, nil, errs.New(errs.Unsupported, "新引擎执行桥只支持 install、uninstall、verify 和 restore")
	}
	if running {
		return nil, nil, errs.Newf(errs.Busy, "请先正常关闭实例 %d，再装卸或恢复新引擎执行桥", i)
	}
	install, restore := action == "install", action == "restore"
	if install {
		s, _ := instsettings.Load(in.Dir, os.Getenv)
		if err := nextBridgeSettings(&s); err != nil {
			return nil, nil, err
		}
	} else if in.NextBridge == "" {
		return nil, nil, errs.Newf(errs.NotReady, "实例 %d 没有待恢复的执行桥更新", i)
	}
	// Persist the safe choice BEFORE attempting a trial. An interrupted
	// install (or recovery) must never make a later start try that pair.
	if err := m.setNextBridge(ctx, i, in.NextBridge, nextBridgeRecovery); err != nil {
		return nil, nil, err
	}
	sr, startErr := bridgeStart(m, ctx, i, StartOptions{Window: restore, Headless: !restore, NoBridge: !install,
		bridgeLocked: true, nextBridgeAction: action})
	if sr == nil || !sr.Launched {
		if startErr != nil {
			return result, sr, startErr
		}
		return result, sr, errs.New(errs.NotReady, "未能核对新引擎的转译入口，请正常关机后恢复执行桥")
	}
	result.Warnings = append(result.Warnings, sr.Warnings...)
	if !restore {
		// A failed startup can still return a headless boot we own. Attempt
		// normal shutdown only with a complete process identity: a zero
		// expected PID is not a guard against stopping another session.
		if sr.qemu.PID == 0 || sr.qemu.Created == 0 || ctx.Err() != nil {
			if sr.qemu.PID != 0 && sr.qemu.Created == 0 {
				return result, sr, nextBridgeUnverifiedQemuError(i, sr.qemu.PID, startErr)
			}
			if startErr != nil {
				return result, sr, startErr
			}
			return result, sr, errBootStopped
		}
		stopped, err := m.Stop(ctx, i, StopOptions{expect: &sr.qemu, exactExpect: true})
		if err == nil && stopped.Method == "kept" {
			if stopped.unverifiedQemuPID != 0 {
				return result, sr, nextBridgeUnverifiedQemuError(i, stopped.unverifiedQemuPID, startErr)
			}
			err = errBootStopped
		}
		if err == nil {
			result.Warnings = append(result.Warnings, stopped.Warnings...)
			err = m.waitQemuGone(ctx, i)
		}
		if err != nil {
			if startErr != nil {
				return result, sr, startErr
			}
			return result, sr, err
		}
		result.Stopped = true
	}
	if startErr != nil {
		return result, sr, startErr
	}
	// A completed but unverified headless trial must not be left running.
	// Keep the recovery record, even when shutdown succeeded.
	if !sr.nextBridgeChecked {
		return result, sr, errs.New(errs.NotReady, "未能核对新引擎的转译入口，请正常关机后恢复执行桥")
	}
	state := ""
	if install {
		state = nextBridgeID()
	}
	if err := m.setNextBridge(ctx, i, nextBridgeRecovery, state); err != nil {
		return result, sr, err
	}
	result.Installed, result.ExitCode = install, 0
	if install {
		result.Message = fmt.Sprintf("实例 %d 已安装并核对新引擎执行桥", i)
	} else {
		result.Message = fmt.Sprintf("实例 %d 已恢复原厂转译入口", i)
	}
	sr.NextBridgeRestored = restore
	if restore {
		sr.Instance.Bridge, sr.Instance.BridgeRecovery, sr.Instance.BridgeRetry = bridgeStateOff, false, false
		if sr.Instance.EngineCaps != nil {
			sr.Instance.EngineCaps.Bridge = false
		}
	}
	return result, sr, nil
}

// Keep the underlying start error and its code. An incomplete identity is never
// permission to stop by PID; the user can request a normal stop by instance.
func nextBridgeUnverifiedQemuError(i int, pid uint32, cause error) error {
	message := fmt.Sprintf("无法核对实例 %d 的 QEMU（PID %d）创建时间，未自动关机", i, pid)
	switch cause {
	case nil:
		cause = errBootStopped
	case errBootStopped:
		// The automatic stop was refused; the running guest did not shut down.
	default:
		message = fmt.Sprintf("无法核对实例 %d 的 QEMU（PID %d）创建时间，未自动关机：%s", i, pid, errs.As(cause).Message)
	}
	return errs.Wrap(errs.CodeOf(cause), cause, message).
		WithAdvice(fmt.Sprintf("请确认实例 %d 仍在运行后，通过管理器正常关机，或在同一根目录运行 modavd stop %d", i, i))
}
