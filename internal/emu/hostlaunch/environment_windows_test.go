//go:build windows

package hostlaunch

import (
	"modavd/internal/adb"
	"modavd/internal/engine"
	"modavd/internal/logx"
	"modavd/internal/root"
	"modavd/internal/testutil"
	"modavd/internal/theme"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func mustEnv(t *testing.T, r *root.Root, base []string, k engine.Kind, i int, cache string) []string {
	t.Helper()
	env, err := Environment(r, base, k, i, cache)
	if err != nil {
		t.Fatal(err)
	}
	return env
}

func lastEnv(env []string, key string) (string, bool) {
	for i := len(env) - 1; i >= 0; i-- {
		if k, v, ok := strings.Cut(env[i], "="); ok && strings.EqualFold(k, key) {
			return v, true
		}
	}
	return "", false
}

func TestEmulatorEnv(t *testing.T) {
	dir := testutil.TempDir(t)
	r, err := root.New(dir)
	if err != nil {
		t.Fatal(err)
	}
	// a user's own values must not win
	t.Setenv("android_emu_vk_hide_rebar", "0")
	t.Setenv("__GL_SHADER_DISK_CACHE_PATH", `C:\elsewhere`)
	t.Setenv("MODAVD_THEME", "dark") // what the emulator gets is the saved choice, not whatever this process inherited
	local := testutil.TempDir(t)
	t.Setenv("LOCALAPPDATA", local) // where the theme is saved (theme.json): nothing there yet
	t.Setenv("XDG_CONFIG_HOME", local)
	base := adb.New(r, logx.Nop()).Env()
	cache := r.ShaderCacheDir()
	t.Setenv("MODAVD_CLI", filepath.Join(dir, "tools", root.CurrentPlatform().CLI()))
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	env, err := Environment(r, base, engine.Classic, 3, cache)
	if err != nil {
		t.Fatal(err)
	}
	for key, want := range map[string]string{
		"__GL_SHADER_DISK_CACHE":              "1",
		"__GL_SHADER_DISK_CACHE_PATH":         filepath.Join(dir, "shader-cache"),
		"__GL_SHADER_DISK_CACHE_SKIP_CLEANUP": "1",
		"ANDROID_EMU_VK_HIDE_REBAR":           "1",
		"MODAVD_CLI":                          exe,
		"MODAVD_ROOT":                         dir,
		"MODAVD_INSTANCE_INDEX":               "3",
		"MODAVD_THEME":                        "system", // nothing saved
		// the private adb environment underneath
		"ANDROID_AVD_HOME":        filepath.Join(dir, "avd"),
		"ANDROID_ADB_SERVER_PORT": strconv.Itoa(r.AdbServerPort()),
	} {
		if got, ok := lastEnv(env, key); !ok || got != want {
			t.Errorf("%s = %q (%v), want %q", key, got, ok, want)
		}
	}
	// the manager's saved theme, read at every start
	for _, p := range []string{theme.Light, theme.Dark, theme.System} {
		if err := theme.SavePreference(p); err != nil {
			t.Fatal(err)
		}
		if got, ok := lastEnv(mustEnv(t, r, base, engine.Classic, 3, cache), "MODAVD_THEME"); !ok || got != p {
			t.Errorf("saved %s: MODAVD_THEME = %q (%v)", p, got, ok)
		}
	}
}

// TestEmulatorEnvNextKeyLabel: the new engine labels the adb key it puts into the bootconfig with LOGNAME@HOSTNAME
// (falling back to USERNAME@COMPUTERNAME). A non-ASCII name there makes the guest kernel drop the whole bootconfig
// and panic, so the new engine always gets ASCII ones, whatever the user's names are; the classic engine's
// environment is not touched.
func TestEmulatorEnvNextKeyLabel(t *testing.T) {
	dir := testutil.TempDir(t)
	r, err := root.New(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("USERNAME", "联想")
	t.Setenv("COMPUTERNAME", "拯救者")
	t.Setenv("LOGNAME", "")
	t.Setenv("HOSTNAME", "")
	base := adb.New(r, logx.Nop()).Env()
	env := mustEnv(t, r, base, engine.Next, 2, r.ShaderCacheDir())
	for _, key := range []string{"LOGNAME", "HOSTNAME"} {
		if got, ok := lastEnv(env, key); !ok || got != nextKeyLabel {
			t.Errorf("next %s = %q (%v), want %q", key, got, ok, nextKeyLabel)
		}
	}
	classic := mustEnv(t, r, base, engine.Classic, 2, r.ShaderCacheDir())
	for _, key := range []string{"LOGNAME", "HOSTNAME"} {
		if got, _ := lastEnv(classic, key); got == nextKeyLabel {
			t.Errorf("classic %s = %q: the classic environment must stay as it was", key, got)
		}
	}
}
