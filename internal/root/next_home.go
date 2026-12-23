package root

import (
	"maps"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

// The two private ADB servers, the launcher and its child share only this
// root's Android home. Computing the paths has no side effects during status.
func (r *Root) NextHome() string { return filepath.Join(r.Dir, "runtime", "next", "home") }
func (r *Root) NextTemp() string { return filepath.Join(r.Dir, "runtime", "next", "tmp") }

const nextDiscoveryRel = "Library/Caches/TemporaryItems/avd/running"

// NextDiscovery is the Mac emulator's private registration directory.
func (r *Root) NextDiscovery() string {
	return filepath.Join(r.NextHome(), filepath.FromSlash(nextDiscoveryRel))
}

// NextEnvironment applies the isolated Mac process settings last, including
// after user-provided emulator overrides. Never inherit external ADB routing,
// keys or the Android Studio discovery directory.
func (r *Root) NextEnvironment(base []string, port int) []string {
	home, tmp := r.NextHome(), r.NextTemp()
	android := filepath.Join(home, ".android")
	sdk := r.RuntimeSDK()
	values := map[string]string{
		"HOME": home, "CFFIXED_USER_HOME": home, "ANDROID_SDK_HOME": home,
		"ANDROID_USER_HOME": android, "ANDROID_EMULATOR_HOME": android, "ANDROID_AVD_HOME": r.AvdHome(),
		"ANDROID_HOME": sdk, "ANDROID_SDK_ROOT": sdk, "ANDROID_ADB_SERVER_PORT": strconv.Itoa(port),
		"TMPDIR": tmp + "/", "TMP": tmp, "TEMP": tmp, "ANDROID_TMP": tmp,
		"XDG_CONFIG_HOME": filepath.Join(home, "config"), "XDG_CACHE_HOME": filepath.Join(home, "cache"),
		"XDG_DATA_HOME": filepath.Join(home, "data"), "XDG_RUNTIME_DIR": tmp,
		"ADB_MDNS": "0", "ADB_MDNS_AUTO_CONNECT": "0", "ADB_USB": "0",
		"ANDROID_EMU_ENABLE_CRASH_REPORTING": "0", "LOGNAME": "modavd", "USER": "modavd", "HOSTNAME": "modavd",
		"PATH": filepath.Join(sdk, "platform-tools") + ":/usr/bin:/bin:/usr/sbin:/sbin",
	}
	maps.Copy(values, NoLocalScanEnv)
	env := make([]string, 0, len(values)+len(base))
	for _, entry := range base {
		key, _, ok := strings.Cut(entry, "=")
		if !ok || key == "" {
			continue
		}
		if _, replace := values[key]; replace {
			continue
		}
		switch key {
		case LaunchIDEnv, "ANDROID_ADB_SERVER_ADDRESS", "ADB_SERVER_SOCKET", "ADB_VENDOR_KEYS", "ANDROID_SERIAL",
			"ANDROID_PREFS_ROOT", "ANDROID_EMU_CRASH_REPORTING_DATABASE", "AEMU_UPLOAD_CONSENT", "ANDROID_EMULATOR_USE_SYSTEM_LIBS",
			"ANDROID_EMULATOR_LAUNCHER_DIR", "ANDROID_EMULATOR_HOME_DIR", "ANDROID_PRODUCT_OUT", "ANDROID_BUILD_TOP":
			continue
		}
		if strings.HasPrefix(key, "DYLD_") || strings.HasPrefix(key, "ADB_TRACE") {
			continue
		}
		env = append(env, entry)
	}
	for _, k := range slices.Sorted(maps.Keys(values)) {
		env = append(env, k+"="+values[k])
	}
	return env
}
