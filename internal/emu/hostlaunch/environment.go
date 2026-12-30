package hostlaunch

import (
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"modavd/internal/emu/regional"
	"modavd/internal/engine"
	"modavd/internal/enginetmp"
	"modavd/internal/errs"
	"modavd/internal/guestctl"
	"modavd/internal/host"
	"modavd/internal/i18n"
	"modavd/internal/root"
	"modavd/internal/theme"
)

const (
	denyHostPorts  = "ANDROID_EMU_SLIRP_DENY_HOST_PORTS"
	managerPortDir = "ANDROID_EMU_SLIRP_MANAGER_PORT_DIR"
)

// Include every slot, even ones started later, and the standard install
// alongside a development root. Keep the gaps free for local services.
func controlPorts(r *root.Root) string {
	ports := r.Ports().InstancePorts()
	maps.Copy(ports, root.PortPlan{Base: root.DefaultPortBase}.InstancePorts())
	for _, port := range []int{5037, root.DefaultAdbServerPort, root.DefaultScriptAdbServerPort,
		r.AdbServerPort(), r.ScriptAdbServerPort()} {
		ports[port] = true
	}
	var values []string
	for _, port := range slices.Sorted(maps.Keys(ports)) {
		values = append(values, strconv.Itoa(port))
	}
	return strings.Join(values, ",")
}

// Environment is the private adb environment plus the emulator-only variables (AUTO-MAS launch_emulator):
//   - the host GPU driver's shader cache in <root>\shader-cache, apart from the user's other programs, so it can be
//     wiped by us (launcher -ShaderCache);
//   - ANDROID_EMU_VK_HIDE_REBAR=1: the host's "device local + host visible" memory type (NVIDIA ReBAR) is reported to
//     the guest as device local only. Endfield waited for write-combine drains on every vertex write there (title
//     screen 14.6 -> 60 fps); games that never touch that memory are unaffected, emulators before mas-27 ignore it.
//
// Darwin keeps unified memory host-visible and does not inject the NVIDIA cache
// settings. The backend keeps the last environment entry for each name, using
// the platform's case rules, so these override inherited values.
//
// extra is the launch's own (launchPlan.env, regionalLaunch). KeepGuestTimeZoneEnv is never inherited: only
// regionalLaunch decides it, so a boot that has to set the time zone does not get it from modavd's own environment.
//
// The new engine also gets its per-root LOCALAPPDATA and ANDROID_TMP (see the branch below); the classic engine gets
// neither, so its environment is exactly what it was.
func Environment(r *root.Root, base []string, k engine.Kind, i int, shaderCache string, extra ...string) ([]string, error) {
	env := slices.DeleteFunc(slices.Clone(base), func(kv string) bool {
		key, _, _ := strings.Cut(kv, "=")
		return strings.EqualFold(key, regional.KeepGuestTimeZoneEnv) || strings.HasPrefix(strings.ToUpper(key), "MODAVD_KEYMAP_")
	})
	env = append(env, GPUEnv(shaderCache)...)
	// Both the GUI and CLI handle the callback, even when --root points at
	// another installation which has an older CLI or no CLI of its own.
	exe, _ := os.Executable()
	// The title bar's theme is the manager's saved one, the same whoever starts the instance (the manager, the CLI,
	// AUTO-MAS through the CLI); it is read when the emulator starts (ModAVD/ModAVD#386).
	env = append(env, "MODAVD_CLI="+exe,
		root.EnvRoot+"="+r.Dir, "MODAVD_INSTANCE_INDEX="+strconv.Itoa(i), theme.Env())
	env = append(env, extra...)
	if k == engine.Next {
		env = slices.DeleteFunc(env, func(kv string) bool {
			key, _, _ := strings.Cut(kv, "=")
			return strings.EqualFold(key, denyHostPorts) || strings.EqualFold(key, managerPortDir)
		})
		env = append(env, denyHostPorts+"="+controlPorts(r), managerPortDir+"="+host.ManagerPortDir(r.Dir))
	}
	if k.Runtime().Process == engine.DarwinNextProcess {
		if err := r.PrepareNextHome(); err != nil {
			return nil, err
		}
		return r.NextEnvironment(env, r.AdbServerPort()), nil
	}
	if k.Runtime().Process != engine.WindowsNextProcess {
		// Only the Windows package needs private LOCALAPPDATA and ANDROID_TMP.
		return env, nil
	}
	// The new engine wipes the shared discovery directory of other instances when
	// it exits, so each root gets its own LOCALAPPDATA; its launcher also checks
	// that ANDROID_TMP belongs to the current user. TEMP and TMP stay as they are.
	local, tmp := NextRuntimeDirs(r)
	if err := os.MkdirAll(local, 0o755); err != nil {
		return nil, errs.Wrap(errs.Internal, err, "无法创建模拟器运行所需的文件夹").WithOutput(err.Error())
	}
	// A root made by another Windows account, or reached through a link, is refused by the launcher: use the user's
	// own folder then (ModAVD/ModAVD#1071).
	tmp, err := enginetmp.Prepare(r.Dir, tmp)
	if err != nil {
		return nil, errs.Wrap(errs.Internal, err, "无法创建模拟器运行所需的文件夹").WithOutput(err.Error())
	}
	// A start knows which socket it picked (extra). The window program can be there before QEMU has made the socket.
	if !slices.ContainsFunc(extra, func(kv string) bool { return strings.HasPrefix(kv, guestctl.EnvSocket+"=") }) {
		env = append(env, guestctl.EnvSocket+"="+guestctl.Expect(r.Dir, i))
	}
	// Its window speaks the manager's language, not Windows'.
	env = append(env, i18n.EnvVar+"="+i18n.Current())
	// Enable local minidumps only. The packaged launcher enforces Consent::NEVER.
	// Clear any inherited database override so Crashpad uses this root's ANDROID_TMP.
	// LOGNAME and HOSTNAME: the engine appends " <user>@<host>" to the adb public key it writes into the guest's
	// bootconfig, taking the first set of LOGNAME/USER/USERNAME and HOSTNAME/COMPUTERNAME. A user or computer name
	// that is not ASCII is a non-printable byte to the kernel's bootconfig parser: the whole bootconfig is dropped,
	// first-stage init finds no fstab and the kernel panics a second into boot (WHPX "Unexpected VP exit code 4",
	// seen on a user's machine 12-15). The two Windows does not set themselves come first in the engine's lookup;
	// the comment is only a label, adb authorizes by the key.
	return append(env, "LOCALAPPDATA="+local, "ANDROID_TMP="+tmp, "ANDROID_EMU_ENABLE_CRASH_REPORTING=1",
		"ANDROID_EMU_CRASH_REPORTING_DATABASE=", "AEMU_UPLOAD_CONSENT=never",
		"LOGNAME="+nextKeyLabel, "HOSTNAME="+nextKeyLabel), nil
}

// nextKeyLabel is the ASCII user and host name the new engine puts after the adb public key (see emulatorEnv).
const nextKeyLabel = "modavd"

// NextRuntimeDirs are the per-root process directories of the new engine
// (ENGINE-DESIGN §2.6, names for the maintainer to confirm): LOCALAPPDATA is
// private to the root, ANDROID_TMP is a directory the current user owns. All
// new-engine instances of one root share them. Environment moves ANDROID_TMP
// when the engine would refuse the one in the root (enginetmp).
func NextRuntimeDirs(r *root.Root) (localAppData, androidTmp string) {
	spec, _ := engine.For(engine.Next)
	if spec.LocalAppDataRel == "" || spec.AndroidTmpRel == "" {
		return "", ""
	}
	return filepath.Join(r.Dir, spec.LocalAppDataRel), filepath.Join(r.Dir, spec.AndroidTmpRel)
}
