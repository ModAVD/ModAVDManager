package emu

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"modavd/internal/avd"
	"modavd/internal/instsettings"
)

// accurate-sigsegv off per game (ModAVD/ModAVD#488). The image turns the ARM translation layer's accurate-sigsegv flag
// on for every app; without it the optimizing tier stops splitting a block at every memory access that may fault (NEON
// loops 0.59-0.66 of the time, scalar float 0.85; Arknights at its home screen 8 % sooner with 15 % less game CPU on a
// loaded 6-core host), but code whose SIGSEGV handler edits the context and resumes hangs there. So it is an advanced
// switch, off by default: the games listed in ndk_fast_sigsegv of the instance's modavd.toml (instsettings).
//
// The execution bridge's shim reads one property per package, noSigsegvPrefix + <package> = 1, when that package's
// process starts, before the translation layer reads its flags (ModAVD bridge/nbshim, same PR series). One property
// per package because a non-ro property value holds at most 91 bytes, a handful of package names. Properties are gone
// at the next boot, so every boot sets them; one left at 1 by an earlier start of this boot whose list had it is set to
// 0. A game started before this step keeps the flags it started with.

// noSigsegvPrefix is the properties' prefix; the shim reads the same.
const noSigsegvPrefix = "modavd.ndk.nosigsegv."

// noSigsegvState reads `getprop`: the packages whose property is 1, sorted, and the native bridge library.
func noSigsegvState(out string) (on []string, bridge string) {
	for _, line := range outputLines(out) {
		name, value, ok := getpropLine(line)
		if !ok {
			continue
		}
		switch {
		case name == "ro.dalvik.vm.native.bridge":
			bridge = value
		case strings.HasPrefix(name, noSigsegvPrefix) && value == "1":
			if pkg := strings.TrimPrefix(name, noSigsegvPrefix); instsettings.ValidPackage(pkg) {
				on = append(on, pkg)
			}
		}
	}
	slices.Sort(on)
	return on, bridge
}

// getpropLine splits one line of `getprop`, "[name]: [value]".
func getpropLine(line string) (name, value string, ok bool) {
	line = strings.TrimSpace(line)
	rest, found := strings.CutPrefix(line, "[")
	if !found {
		return "", "", false
	}
	name, rest, found = strings.Cut(rest, "]: [")
	if !found || !strings.HasSuffix(rest, "]") {
		return "", "", false
	}
	return name, strings.TrimSuffix(rest, "]"), true
}

// noSigsegvScript sets the properties from what is on (noSigsegvState) to want: 0 for those on and not wanted, 1 for
// those wanted and not on. "" when nothing changes. want holds valid package names only (instsettings), so they go into
// the script as they are.
func noSigsegvScript(on, want []string) string {
	var cmds []string
	for _, pkg := range on {
		if !slices.Contains(want, pkg) {
			cmds = append(cmds, "setprop "+noSigsegvPrefix+pkg+" 0")
		}
	}
	for _, pkg := range want {
		if !slices.Contains(on, pkg) {
			cmds = append(cmds, "setprop "+noSigsegvPrefix+pkg+" 1")
		}
	}
	return strings.Join(cmds, "; ")
}

// setupNoSigsegv puts the properties in line with settings' ndk_fast_sigsegv and logs what came of it. Nothing to log
// when the list is empty and no property was on.
func (m *Manager) setupNoSigsegv(ctx context.Context, inst *avd.Instance, settings instsettings.Settings) {
	if !bridgeGuestSupported(inst.Config) {
		return // a native ARM64 guest has no translation layer
	}
	i := inst.Index
	want := settings.NDKFastSigsegv
	res := m.shell(ctx, i, "getprop", 0)
	if res.Code != 0 {
		if len(want) > 0 {
			m.Log.Warnf("实例 %d 转译层 accurate-sigsegv 名单没设上（读不了客体属性）: %s", i,
				orText(tail(res.Out, 200), fmt.Sprintf("退出码 %d", res.Code)))
		}
		return
	}
	before, bridge := noSigsegvState(res.Out)
	on := before
	if script := noSigsegvScript(before, want); script != "" {
		if r := m.su(ctx, i, script, 0); r.Code != 0 {
			m.Log.Warnf("实例 %d 转译层 accurate-sigsegv 名单没设上: %s", i, orText(tail(r.Out, 200), fmt.Sprintf("退出码 %d", r.Code)))
			return
		}
		on, bridge = noSigsegvState(m.shell(ctx, i, "getprop", 0).Out)
	}
	if warn, msg := noSigsegvReport(i, want, before, on, bridge); msg != "" {
		if warn {
			m.Log.Warnf("%s", msg)
		} else {
			m.Log.Infof("%s", msg)
		}
	}
}

// noSigsegvReport judges the properties read back (on, sorted) against want; before is what was on until this step.
// Where the list came from is in the start's line of settings not at their default (bootSettings). No message when
// nothing is wanted and nothing was on.
func noSigsegvReport(i int, want, before, on []string, bridge string) (warn bool, msg string) {
	if !slices.Equal(slices.Sorted(slices.Values(want)), on) {
		return true, fmt.Sprintf("实例 %d 转译层 accurate-sigsegv 名单没设上：要关的 %s，读回 %s", i, pkgsText(want), pkgsText(on))
	}
	if len(want) == 0 {
		if len(before) == 0 {
			return false, ""
		}
		return false, fmt.Sprintf("实例 %d 转译层 accurate-sigsegv: 名单已清空，之后启动的应用都照常开着", i)
	}
	if bridge != bridgeProp {
		return true, fmt.Sprintf("实例 %d 转译层 accurate-sigsegv 名单（%s）不起作用：实例没装执行桥（%s）", i, pkgsText(want),
			orText(bridge, "没有原生桥"))
	}
	return false, fmt.Sprintf("实例 %d 转译层 accurate-sigsegv: 这些游戏之后启动时关掉: %s", i, pkgsText(want))
}

func pkgsText(pkgs []string) string {
	if len(pkgs) == 0 {
		return "无"
	}
	return strings.Join(pkgs, "、")
}
