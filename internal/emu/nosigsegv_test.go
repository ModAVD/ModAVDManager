package emu

import (
	"context"
	"fmt"
	"io"
	"reflect"
	"strings"
	"testing"

	"modavd/internal/avd"
	"modavd/internal/instsettings"
	"modavd/internal/logx"
)

// setupNoSigsegv against a guest answered in this process: the getprops in turn (out, exit code), every su script
// recorded. It returns the scripts and its lines of the log, any level.
func runSetupNoSigsegv(t *testing.T, settings instsettings.Settings, getprops [][2]string) (scripts, msgs []string) {
	t.Helper()
	r, _ := portPlanRoot(t)
	logs := &allLines{}
	m := New(r, logx.New(logs.sink))
	n := 0
	m.ADB.Exec = func(_ context.Context, args []string, stdout, _ io.Writer) int {
		cmd := args[len(args)-1]
		switch {
		case cmd == "getprop":
			if n >= len(getprops) {
				t.Errorf("getprop #%d: not expected", n+1)
				return 1
			}
			g := getprops[n]
			n++
			fmt.Fprint(stdout, g[0])
			if g[1] != "" {
				return 1
			}
		case strings.HasPrefix(cmd, "su 0 "):
			scripts = append(scripts, cmd)
		}
		return 0
	}
	inst := &avd.Instance{Index: 2, Name: "mas_2", Config: avd.NewIni()}
	m.setupNoSigsegv(context.Background(), inst, settings)
	if n != len(getprops) {
		t.Errorf("%d getprops, want %d", n, len(getprops))
	}
	for _, l := range logs.lines {
		if strings.Contains(l, "accurate-sigsegv") {
			msgs = append(msgs, l)
		}
	}
	return scripts, msgs
}

// The default list (Arknights, both servers) is written, and the log says written, not taken effect.
func TestSetupNoSigsegvDefault(t *testing.T) {
	const bridge = "[ro.dalvik.vm.native.bridge]: [libmodavd_bridge.so]\n"
	scripts, msgs := runSetupNoSigsegv(t, instsettings.Defaults(), [][2]string{
		{bridge, ""},
		{bridge + "[modavd.ndk.nosigsegv.com.hypergryph.arknights]: [1]\n" +
			"[modavd.ndk.nosigsegv.com.hypergryph.arknights.bilibili]: [1]\n", ""},
	})
	want := "su 0 sh -c 'setprop modavd.ndk.nosigsegv.com.hypergryph.arknights 1; " +
		"setprop modavd.ndk.nosigsegv.com.hypergryph.arknights.bilibili 1'"
	if !reflect.DeepEqual(scripts, []string{want}) {
		t.Errorf("scripts %q", scripts)
	}
	if len(msgs) != 1 || !strings.Contains(msgs[0], "名单已写进客体属性: com.hypergryph.arknights、com.hypergryph.arknights.bilibili") {
		t.Errorf("log %q", msgs)
	}
}

// A read-back that fails is not confirmed, least of all as "cleared": its empty output holds no property.
func TestSetupNoSigsegvReadBackFails(t *testing.T) {
	settings, warns := instsettings.Load(t.TempDir(), func(k string) string {
		if k == instsettings.NDKFastSigsegvEnv {
			return "0"
		}
		return ""
	})
	if len(warns) != 0 || settings.NDKFastSigsegv != nil {
		t.Fatalf("settings %q %q", settings.NDKFastSigsegv, warns)
	}
	scripts, msgs := runSetupNoSigsegv(t, settings, [][2]string{
		{"[ro.dalvik.vm.native.bridge]: [libmodavd_bridge.so]\n[modavd.ndk.nosigsegv.com.hypergryph.arknights]: [1]\n", ""},
		{"", "fails"},
	})
	if !reflect.DeepEqual(scripts, []string{"su 0 sh -c 'setprop modavd.ndk.nosigsegv.com.hypergryph.arknights 0'"}) {
		t.Errorf("scripts %q", scripts)
	}
	if len(msgs) != 1 || !strings.Contains(msgs[0], "读不回客体属性，没确认") || strings.Contains(msgs[0], "清空") {
		t.Errorf("log %q", msgs)
	}
}

func TestNoSigsegvState(t *testing.T) {
	out := strings.Join([]string{
		"[dalvik.vm.isa.arm64.variant]: [generic]",
		"[modavd.ndk.nosigsegv.com.hypergryph.arknights]: [1]",
		"[modavd.ndk.nosigsegv.com.b.c]: [0]",  // set off by an earlier start
		"[modavd.ndk.nosigsegv.com.a.b]: [1]",  // sorted
		"[modavd.ndk.nosigsegv.bad;x]: [1]",    // not a package name: not ours
		"[modavd.ndk.nosigsegv.com.d.e]: [11]", // only 1 counts, as in the shim
		"[ro.dalvik.vm.native.bridge]: [libmodavd_bridge.so]",
		"[ro.ndk_translation.flags]: [accurate-sigsegv]",
		"garbage",
		"[unterminated]: [x",
	}, "\r\n")
	on, bridge := noSigsegvState(out)
	if !reflect.DeepEqual(on, []string{"com.a.b", "com.hypergryph.arknights"}) || bridge != "libmodavd_bridge.so" {
		t.Fatalf("got %q %q", on, bridge)
	}
	if on, bridge := noSigsegvState(""); on != nil || bridge != "" {
		t.Fatalf("empty: %q %q", on, bridge)
	}
}

func TestNoSigsegvScript(t *testing.T) {
	for _, c := range []struct {
		on, want []string
		script   string
	}{
		{nil, nil, ""},
		{[]string{"com.a.b"}, []string{"com.a.b"}, ""},
		{nil, []string{"com.hypergryph.arknights"}, "setprop modavd.ndk.nosigsegv.com.hypergryph.arknights 1"},
		{[]string{"com.a.b", "com.c.d"}, nil, "setprop modavd.ndk.nosigsegv.com.a.b 0; setprop modavd.ndk.nosigsegv.com.c.d 0"},
		{[]string{"com.a.b", "com.c.d"}, []string{"com.e.f", "com.c.d"},
			"setprop modavd.ndk.nosigsegv.com.a.b 0; setprop modavd.ndk.nosigsegv.com.e.f 1"},
	} {
		if got := noSigsegvScript(c.on, c.want); got != c.script {
			t.Errorf("noSigsegvScript(%q, %q) = %q, want %q", c.on, c.want, got, c.script)
		}
	}
}

func TestNoSigsegvReport(t *testing.T) {
	ark := []string{"com.hypergryph.arknights"}
	both := []string{"com.hypergryph.arknights", "com.hypergryph.arknights.bilibili"}
	const written = "实例 3 转译层 accurate-sigsegv 名单已写进客体属性: %s（执行桥在这些游戏启动时读它，生效时 logcat 有 ModAvdNB 的 nosigsegv 行）"
	for _, c := range []struct {
		name             string
		want, before, on []string
		bridge           string
		userSet          bool
		warn             bool
		msg              string
	}{
		{"nothing", nil, nil, nil, bridgeProp, true, false, ""},
		{"nothing, no bridge", nil, nil, nil, "", true, false, ""},
		// written, never "taken effect": an older shim of the same name does not read the properties
		{"set", ark, nil, ark, bridgeProp, true, false, fmt.Sprintf(written, "com.hypergryph.arknights")},
		{"default list", both, nil, both, bridgeProp, false, false,
			fmt.Sprintf(written, "com.hypergryph.arknights、com.hypergryph.arknights.bilibili")},
		{"already set", ark, ark, ark, bridgeProp, true, false, fmt.Sprintf(written, "com.hypergryph.arknights")},
		{"order of the file", []string{"com.z.z", "com.a.a"}, nil, []string{"com.a.a", "com.z.z"}, bridgeProp, true, false,
			fmt.Sprintf(written, "com.z.z、com.a.a")},
		{"cleared", nil, ark, nil, bridgeProp, true, false, "实例 3 转译层 accurate-sigsegv: 名单已清空，之后启动的应用都照常开着"},
		{"not read back", ark, nil, nil, bridgeProp, true, true, "实例 3 转译层 accurate-sigsegv 名单没设上：要关的 com.hypergryph.arknights，读回 无"},
		{"default not read back", both, nil, nil, bridgeProp, false, true,
			"实例 3 转译层 accurate-sigsegv 名单没设上：要关的 com.hypergryph.arknights、com.hypergryph.arknights.bilibili，读回 无"},
		{"one left on", nil, ark, ark, bridgeProp, true, true, "实例 3 转译层 accurate-sigsegv 名单没设上：要关的 无，读回 com.hypergryph.arknights"},
		{"no bridge", ark, nil, ark, "", true, true, "实例 3 转译层 accurate-sigsegv 名单（com.hypergryph.arknights）不起作用：实例没装执行桥（没有原生桥）"},
		{"stock translator", ark, nil, ark, "libndk_translation.so", true, true,
			"实例 3 转译层 accurate-sigsegv 名单（com.hypergryph.arknights）不起作用：实例没装执行桥（libndk_translation.so）"},
		// the default list on an instance started without the bridge: that was chosen, nothing to warn about
		{"default, no bridge", both, nil, both, "", false, false, ""},
		{"default, stock translator", both, nil, both, "libndk_translation.so", false, false, ""},
	} {
		warn, msg := noSigsegvReport(3, c.want, c.before, c.on, c.bridge, c.userSet)
		if warn != c.warn || msg != c.msg {
			t.Errorf("%s: got %v %q, want %v %q", c.name, warn, msg, c.warn, c.msg)
		}
	}
}
