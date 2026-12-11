package emu

import (
	"reflect"
	"strings"
	"testing"
)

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
	for _, c := range []struct {
		name             string
		want, before, on []string
		bridge           string
		warn             bool
		msg              string
	}{
		{"nothing", nil, nil, nil, bridgeProp, false, ""},
		{"nothing, no bridge", nil, nil, nil, "", false, ""},
		{"set", ark, nil, ark, bridgeProp, false, "实例 3 转译层 accurate-sigsegv: 这些游戏之后启动时关掉: com.hypergryph.arknights"},
		{"already set", ark, ark, ark, bridgeProp, false, "实例 3 转译层 accurate-sigsegv: 这些游戏之后启动时关掉: com.hypergryph.arknights"},
		{"order of the file", []string{"com.z.z", "com.a.a"}, nil, []string{"com.a.a", "com.z.z"}, bridgeProp, false,
			"实例 3 转译层 accurate-sigsegv: 这些游戏之后启动时关掉: com.z.z、com.a.a"},
		{"cleared", nil, ark, nil, bridgeProp, false, "实例 3 转译层 accurate-sigsegv: 名单已清空，之后启动的应用都照常开着"},
		{"not read back", ark, nil, nil, bridgeProp, true, "实例 3 转译层 accurate-sigsegv 名单没设上：要关的 com.hypergryph.arknights，读回 无"},
		{"one left on", nil, ark, ark, bridgeProp, true, "实例 3 转译层 accurate-sigsegv 名单没设上：要关的 无，读回 com.hypergryph.arknights"},
		{"no bridge", ark, nil, ark, "", true, "实例 3 转译层 accurate-sigsegv 名单（com.hypergryph.arknights）不起作用：实例没装执行桥（没有原生桥）"},
		{"stock translator", ark, nil, ark, "libndk_translation.so", true,
			"实例 3 转译层 accurate-sigsegv 名单（com.hypergryph.arknights）不起作用：实例没装执行桥（libndk_translation.so）"},
	} {
		warn, msg := noSigsegvReport(3, c.want, c.before, c.on, c.bridge)
		if warn != c.warn || msg != c.msg {
			t.Errorf("%s: got %v %q, want %v %q", c.name, warn, msg, c.warn, c.msg)
		}
	}
}
