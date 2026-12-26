package hostlaunch

import (
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"modavd/internal/emu/regional"
	"modavd/internal/engine"
	"modavd/internal/host"
	"modavd/internal/root"
)

func TestGuestControlPorts(t *testing.T) {
	dir := t.TempDir()
	for _, key := range []string{"LOCALAPPDATA", "XDG_CONFIG_HOME", "HOME"} {
		t.Setenv(key, dir)
	}
	r, err := root.New(dir)
	if err != nil {
		t.Fatal(err)
	}
	const deny = "ANDROID_EMU_SLIRP_DENY_HOST_PORTS"
	const locks = "ANDROID_EMU_SLIRP_MANAGER_PORT_DIR"
	base := []string{strings.ToLower(deny) + "=7890", locks + "=stale"}
	for _, tc := range []struct {
		base, private, script int
	}{
		{20000, 20050, 20049},
		{20000, 20049, 20048},
		{49000, 65535, 1024},
	} {
		t.Run(strconv.Itoa(tc.private), func(t *testing.T) {
			rt, err := r.WithRuntime(root.RuntimeConfig{PortBase: tc.base, AdbServerPort: tc.private, ScriptAdbServerPort: tc.script})
			if err != nil {
				t.Fatal(err)
			}
			env, err := Environment(rt, base, engine.Next, 1, r.ShaderCacheDir(), deny+"=7890", locks+"=stale")
			if err != nil {
				t.Fatal(err)
			}
			want := []int{5037, 20049, 20050, tc.private, tc.script}
			for _, plan := range []int{20000, tc.base} {
				for _, i := range []int{0, 1, 2, 3, 4, 6, 7, 8, 9} {
					port := plan + 10*i
					want = append(want, port, port+1, port+2)
				}
			}
			slices.Sort(want)
			var numbers []string
			for _, p := range slices.Compact(want) {
				numbers = append(numbers, strconv.Itoa(p))
			}
			line := strings.Join(numbers, ",")
			var got []string
			for _, entry := range env {
				key, _, _ := strings.Cut(entry, "=")
				if strings.EqualFold(key, deny) || strings.EqualFold(key, locks) {
					got = append(got, entry)
				}
			}
			policy := []string{deny + "=" + line, locks + "=" + filepath.Join(host.UserSettingsDir(), "manager-ports")}
			if !slices.Equal(got, policy) {
				t.Fatalf("policy = %v, want %v", got, policy)
			}
		})
	}
	env, err := Environment(r, nil, engine.Classic, 1, r.ShaderCacheDir())
	if err != nil || strings.Contains(strings.Join(env, "\n"), "ANDROID_EMU_SLIRP_") {
		t.Fatalf("classic environment changed: %v, %v", env, err)
	}
}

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
