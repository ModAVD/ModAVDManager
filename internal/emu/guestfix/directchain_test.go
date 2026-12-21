package guestfix

import (
	"fmt"
	"reflect"
	"strings"
	"testing"
)

// The functions that decide; setDirectChain and reportDirectChain as a whole are in directchain_windows_test.go (their
// fake adb server is Windows only).

const chainDefault = "com.hypergryph.arknights,com.hypergryph.arknights.bilibili"

const bridgeProp = "libmodavd_bridge.so"

func TestReadDirectChainState(t *testing.T) {
	out := strings.Join([]string{
		"[modavd.chain]: [1]",
		"[modavd.chain.stage]: [3]",
		"[modavd.chain.target]: [com.a.b,com.c.d]",
		"[modavd.chain.verify]: [1]", // not ours to read
		"[modavd.mgr.chain.zygote]: [77]",
		"[ro.dalvik.vm.native.bridge]: [libmodavd_bridge.so]",
		"garbage",
		"zygote64_pid=812",
	}, "\r\n")
	want := DirectChainState{On: true, Stage: "3", Target: "com.a.b,com.c.d", Marker: "77", Zygote: "812", Bridge: "libmodavd_bridge.so"}
	if got := ReadDirectChainState(out); got != want {
		t.Fatalf("got %+v", got)
	}
	// only 1 counts, as in the chainer; a pid that is not one (two zygotes, nothing) is not taken
	for _, o := range []string{"[modavd.chain]: [11]\nzygote64_pid=1 2\n", "[modavd.chain]: [true]\nzygote64_pid=\n"} {
		if got := ReadDirectChainState(o); got.On || got.Zygote != "" {
			t.Errorf("%q: got %+v", o, got)
		}
	}
}

func TestDirectChainTargets(t *testing.T) {
	long := "com." + strings.Repeat("a", 70) // 74 bytes
	for _, c := range []struct {
		want          []string
		target        string
		kept, dropped []string
	}{
		{nil, "", nil, nil},
		{[]string{"com.a.b"}, "com.a.b", []string{"com.a.b"}, nil},
		{[]string{"com.hypergryph.arknights", "com.hypergryph.arknights.bilibili"}, chainDefault,
			[]string{"com.hypergryph.arknights", "com.hypergryph.arknights.bilibili"}, nil},
		// 91 bytes fit, the next name not; a shorter one after it still does
		{[]string{long, "com.hypergryph.arknights", "com.abc.de"}, long + ",com.abc.de", []string{long, "com.abc.de"},
			[]string{"com.hypergryph.arknights"}},
		{[]string{"com." + strings.Repeat("b", 88)}, "", nil, []string{"com." + strings.Repeat("b", 88)}},
	} {
		target, kept, dropped := DirectChainTargets(c.want)
		if target != c.target || !reflect.DeepEqual(kept, c.kept) || !reflect.DeepEqual(dropped, c.dropped) {
			t.Errorf("%q: got %q %q %q", c.want, target, kept, dropped)
		}
		if len(target) > TargetMax {
			t.Errorf("%q: %d bytes", c.want, len(target))
		}
	}
}

func TestDirectChainScript(t *testing.T) {
	for _, c := range []struct {
		name   string
		s      DirectChainState
		target string
		script string
	}{
		{"nothing", DirectChainState{}, "", ""},
		{"off already", DirectChainState{Stage: "3", Target: "com.a.b"}, "", ""},
		{"turn off", DirectChainState{On: true, Stage: "3", Target: "com.a.b"}, "", "setprop modavd.chain 0"},
		{"fresh", DirectChainState{Zygote: "5"}, "com.a.b",
			"setprop modavd.chain.stage 3; setprop modavd.chain.target com.a.b; setprop modavd.mgr.chain.zygote 5; setprop modavd.chain 1"},
		{"no zygote", DirectChainState{}, "com.a.b",
			"setprop modavd.chain.stage 3; setprop modavd.chain.target com.a.b; setprop modavd.chain 1"},
		{"in line", DirectChainState{On: true, Stage: "3", Target: "com.a.b", Zygote: "5", Marker: "4"}, "com.a.b", ""},
		{"new list", DirectChainState{On: true, Stage: "3", Target: "com.a.b", Zygote: "5", Marker: "4"}, "com.c.d",
			"setprop modavd.chain.target com.c.d"},
		{"stage changed by hand", DirectChainState{On: true, Stage: "1", Target: "com.a.b"}, "com.a.b", "setprop modavd.chain.stage 3"},
		// on again in the same boot: the marker of the first time stays
		{"on again", DirectChainState{Stage: "3", Target: "com.a.b", Zygote: "9", Marker: "4"}, "com.a.b", "setprop modavd.chain 1"},
	} {
		if got := DirectChainScript(c.s, c.target); got != c.script {
			t.Errorf("%s: got %q, want %q", c.name, got, c.script)
		}
	}
}

func TestDirectChainReport(t *testing.T) {
	ark := []string{"com.hypergryph.arknights"}
	both := []string{"com.hypergryph.arknights", "com.hypergryph.arknights.bilibili"}
	const written = "实例 3 转译层直接链接名单已写进客体属性: %s（执行桥在这些游戏启动时读它，生效时 logcat 有 modavd_chain 的 enable 行）"
	set := func(target, zygote, marker, bridge string) DirectChainState {
		return DirectChainState{On: true, Stage: "3", Target: target, Zygote: zygote, Marker: marker, Bridge: bridge}
	}
	long := "com." + strings.Repeat("a", 70)
	for _, c := range []struct {
		name        string
		want        []string
		before, now DirectChainState
		userSet     bool
		warn        bool
		msg         string
	}{
		{"nothing", nil, DirectChainState{}, DirectChainState{Bridge: bridgeProp}, true, false, ""},
		{"default", both, DirectChainState{}, set(chainDefault, "20", "10", bridgeProp), false, false,
			fmt.Sprintf(written, "com.hypergryph.arknights、com.hypergryph.arknights.bilibili")},
		{"already set", ark, set("com.hypergryph.arknights", "20", "10", bridgeProp), set("com.hypergryph.arknights", "20", "10", bridgeProp),
			true, false, fmt.Sprintf(written, "com.hypergryph.arknights")},
		{"no marker (no zygote when set)", ark, DirectChainState{}, set("com.hypergryph.arknights", "20", "", bridgeProp), true, false,
			fmt.Sprintf(written, "com.hypergryph.arknights")},
		{"no zygote now", ark, DirectChainState{}, set("com.hypergryph.arknights", "", "10", bridgeProp), true, false,
			fmt.Sprintf(written, "com.hypergryph.arknights")},
		{"same zygote", ark, DirectChainState{}, set("com.hypergryph.arknights", "10", "10", bridgeProp), true, true,
			fmt.Sprintf(written, "com.hypergryph.arknights") + "；这次开机的 zygote 在总开关打开之前就起来了，下次开机才生效"},
		{"dropped", []string{long, "com.hypergryph.arknights"}, DirectChainState{}, set(long, "20", "10", bridgeProp), true, true,
			fmt.Sprintf(written, long) + "；属性放不下，没写进去的: com.hypergryph.arknights"},
		// a list whose names all are too long: a warning, not "cleared" and not silence
		{"all dropped", []string{"com." + strings.Repeat("b", 88)}, set("com.a.b", "", "", ""), DirectChainState{Bridge: bridgeProp}, true, true,
			"实例 3 转译层直接链接名单一个都没写进去，属性放不下: com." + strings.Repeat("b", 88)},
		{"cleared", nil, set("com.a.b", "", "", ""), DirectChainState{Target: "com.a.b", Bridge: bridgeProp}, true, false,
			"实例 3 转译层直接链接: 名单已清空，之后启动的游戏都不链接"},
		{"not off", nil, set("com.a.b", "", "", ""), set("com.a.b", "", "", bridgeProp), true, true,
			"实例 3 转译层直接链接没关上：读回 modavd.chain=1"},
		{"not set", ark, DirectChainState{}, DirectChainState{Bridge: bridgeProp}, false, true,
			"实例 3 转译层直接链接名单没设上：要的 com.hypergryph.arknights，读回 modavd.chain=无、modavd.chain.target=无"},
		{"other target", ark, DirectChainState{}, set("com.x.y", "2", "1", bridgeProp), false, true,
			"实例 3 转译层直接链接名单没设上：要的 com.hypergryph.arknights，读回 modavd.chain=1、modavd.chain.target=com.x.y"},
		{"stage not 3", ark, DirectChainState{}, DirectChainState{On: true, Stage: "0", Target: "com.hypergryph.arknights", Bridge: bridgeProp},
			false, true, "实例 3 转译层直接链接名单没设上：要的 com.hypergryph.arknights，读回 modavd.chain=1、modavd.chain.target=com.hypergryph.arknights"},
		{"no bridge", ark, DirectChainState{}, set("com.hypergryph.arknights", "2", "1", ""), true, true,
			"实例 3 转译层直接链接名单（com.hypergryph.arknights）不起作用：实例没装执行桥（没有原生桥）"},
		// the default list on an instance started without the bridge: that was chosen, nothing to warn about
		{"default, no bridge", both, DirectChainState{}, set(chainDefault, "2", "1", "libndk_translation.so"), false, false, ""},
	} {
		warn, msg := DirectChainReport(3, c.want, c.before, c.now, c.userSet, bridgeProp)
		if warn != c.warn || msg != c.msg {
			t.Errorf("%s: got %v %q, want %v %q", c.name, warn, msg, c.warn, c.msg)
		}
	}
}
