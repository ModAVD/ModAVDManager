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
	if root.CurrentPlatform().SDKEngine() == root.NextEngineName {
		if l != "" || a != "" || strings.Contains(strings.Join(after, " "), "LOCALAPPDATA=") {
			t.Fatalf("Windows runtime paths in a stock environment: %v", after)
		}
		return
	}
	for key, p := range map[string]string{"LOCALAPPDATA": l, "ANDROID_TMP": a} {
		if st, e := os.Stat(p); e != nil || !st.IsDir() || !slices.Contains(after, key+"="+p) {
			t.Fatalf("%s directory %q not used: %v", key, p, e)
		}
	}
}
