package nextbridge

import (
	"fmt"
	"strings"

	"modavd/internal/avd"
	emuboot "modavd/internal/emu/boot"
	"modavd/internal/emu/contract"
	"modavd/internal/engine"
	"modavd/internal/errs"
	"modavd/internal/guestpatch"
	"modavd/internal/instsettings"
)

const (
	TrialMarked   = "MODAVD_BRIDGE_FALLBACK"
	TrialUnmarked = "MODAVD_BRIDGE_FALLBACK_UNMARKED"
	TrialCleared  = "MODAVD_BRIDGE_TRIAL_CLEARED"
)

// BridgeID is the identity of the pinned bridge pair.
func BridgeID(pair PinnedPair) string {
	return guestpatch.SHA256Hex([]byte(pair.Shim.SHA256 + pair.Gate.SHA256))
}

// Supported reports whether in is a Next Play x86_64 instance that may use the Next execution bridge.
func Supported(in *avd.Instance) bool {
	if !in.NextPlay() || !contract.BridgeGuestSupported(in.Config) {
		return false
	}
	spec, ok := engine.For(in.Engine)
	return ok && spec.Features.ModuleBridge && engine.Offered(spec)
}

// Settings validates the opt-in for the Next execution bridge.
func Settings(s *instsettings.Settings) error {
	if s.NextKernelSU == "off" {
		return errs.New(errs.NotReady, "新引擎执行桥需要启用 KernelSU")
	}
	_, err := EncodeLists(s)
	return err
}

// FallbackScript checks the active, pinned module on this completed boot, not the queued replacement.
// An empty receipt is not evidence of fallback. Only an explicit, locked install may clear a verified marker.
func FallbackScript(pair PinnedPair, moduleDir, dirCheck, bootID string, clearTrial bool) (script, receipt string) {
	f := [2]PinnedFile{pair.Shim, pair.Gate}
	script = `set -e
[ "$(getprop sys.boot_completed)" = 1 ]
[ "$(cat /proc/sys/kernel/random/boot_id)" = ` + bootID + ` ]
[ -n "$(getprop ro.boot.modavd.bridge.games)" ]
entry=$(getprop ro.dalvik.vm.native.bridge)
[ -n "$entry" ] && [ "$entry" != libmodavd_bridge.so ] || exit 1
su 0 sh -c ` + "'" + `set -e
[ "$(getenforce)" = Enforcing ]
[ "$(cat /proc/sys/kernel/random/boot_id)" = ` + bootID + ` ]
mod=` + moduleDir + `
[ "$(realpath "$mod")" = "$mod" ] && [ -d "$mod" ] && [ ! -L "$mod" ] || exit 1
[ "$(stat -c %u:%g "$mod")" = 0:0 ]
for flag in disable remove; do
  [ ! -e "$mod/$flag" ] && [ ! -L "$mod/$flag" ] || exit 1
done
` + dirCheck + `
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
  echo ` + TrialUnmarked + `
  exit 0
fi
`
	}
	script += `[ "$(realpath "$trial")" = "$trial" ] && [ -d "$trial" ] && [ ! -L "$trial" ] || exit 1
[ "$(stat -c %u:%g "$trial")" = 0:0 ]
`
	receipt = TrialMarked
	if clearTrial {
		script += `[ "$(getprop ro.dalvik.vm.native.bridge)" = libndk_translation.so ]
rmdir "$trial"
`
		receipt = TrialCleared
	}
	return script + "echo " + receipt + "'", receipt
}

// UnverifiedQemuError keeps the underlying start error and its code. An incomplete identity is never
// permission to stop by PID; the user can request a normal stop by instance.
func UnverifiedQemuError(i int, pid uint32, cause error) error {
	diagnostic := fmt.Sprintf("QEMU PID %d: creation time unverified", pid)
	switch cause {
	case nil:
		cause = emuboot.ErrStopped
	case emuboot.ErrStopped:
		// The automatic stop was refused; the running guest did not shut down.
	default:
		e := errs.WrapCause(errs.CodeOf(cause), cause, "无法确认仍在运行的是本次启动的实例 %d，未自动关机：%s", i)
		e.Output = strings.TrimSpace(diagnostic + "\n" + e.Output)
		// always this one: the guest may still be running, which the cause's own advice does not know
		return e.WithAdvice(fmt.Sprintf("请确认实例 %d 仍在运行后，通过管理器正常关机，或在同一根目录运行 modavd stop %d", i, i))
	}
	return errs.Wrap(errs.CodeOf(cause), cause, fmt.Sprintf("无法确认仍在运行的是本次启动的实例 %d，未自动关机", i)).WithOutput(diagnostic).
		WithAdvice(fmt.Sprintf("请确认实例 %d 仍在运行后，通过管理器正常关机，或在同一根目录运行 modavd stop %d", i, i))
}
