package hostlaunch

import (
	"modavd/internal/emu/regional"
	"modavd/internal/engine"
	"modavd/internal/root"
	"os"
	"slices"
	"strings"
	"testing"
)

func TestEnvironmentOwnsInheritedFieldsAndRuntimePaths(t *testing.T) {
	r, err := root.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	base := []string{"custom=present", "modavd_keymap_cli=unrelated", strings.ToLower(regional.KeepGuestTimeZoneEnv) + "=wrong"}
	after, err := Environment(r, base, engine.Next, 8, r.ShaderCacheDir(), regional.KeepGuestTimeZoneEnv+"=1")
	if err != nil {
		t.Fatal(err)
	}
	if slices.Contains(after, base[1]) || slices.Contains(after, base[2]) || !slices.Contains(after, base[0]) || !slices.Contains(after, regional.KeepGuestTimeZoneEnv+"=1") {
		t.Fatalf("sets or leaks the wrong environment: %v", after)
	}
	if !slices.Equal(base, []string{"custom=present", "modavd_keymap_cli=unrelated", strings.ToLower(regional.KeepGuestTimeZoneEnv) + "=wrong"}) {
		t.Fatalf("borrowed base changed: %v", base)
	}
	l, a := NextRuntimeDirs(r)
	if root.CurrentPlatform().Linux() {
		if l != "" || a != "" || strings.Contains(strings.Join(after, " "), "LOCALAPPDATA=") {
			t.Fatalf("Windows runtime paths in Linux environment: %v", after)
		}
		return
	}
	for key, p := range map[string]string{"LOCALAPPDATA": l, "ANDROID_TMP": a} {
		if st, e := os.Stat(p); e != nil || !st.IsDir() || !slices.Contains(after, key+"="+p) {
			t.Fatalf("%s directory %q not used: %v", key, p, e)
		}
	}
}

func TestGameWindowGateBelongsToOneLaunch(t *testing.T) {
	r, err := root.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	const gate = "MODAVD_GAME_WINDOW_GATE="
	base := []string{gate + "old", strings.ToLower(gate) + "other"}
	for _, kind := range []engine.Kind{engine.Classic, engine.Next} {
		env, err := Environment(r, base, kind, 2, r.ShaderCacheDir())
		if err != nil || slices.Contains(env, base[0]) || slices.Contains(env, base[1]) {
			t.Fatalf("inherited a gate in %s launch: %v", kind, err)
		}
	}
	env, err := Environment(r, base, engine.Classic, 2, r.ShaderCacheDir(), gate+"current")
	if err != nil || !slices.Contains(env, gate+"current") || slices.Contains(env, base[0]) {
		t.Fatal("lost the current gate", err)
	}
}
