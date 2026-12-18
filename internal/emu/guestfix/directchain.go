// Package directchain applies per-game direct chaining settings and verifies the guest properties.
package guestfix

import (
	"context"
	"fmt"
	"strings"
	"time"

	"modavd/internal/adb"
	"modavd/internal/avd"
	"modavd/internal/emu/contract"
	"modavd/internal/instsettings"
	"modavd/internal/logx"
)

// Direct chaining per game (ModAVD/ModAVD#489). The execution bridge's chainer (ModAVD bridge/chain) lets the ARM
// translation layer's optimized code jump straight from block to block instead of through its table; for the games
// listed in ndk_direct_chain of the instance's modavd.toml (instsettings), Arknights by default (stage 3 ran to its home
// screen and on with clean counters, the cold start unchanged within the noise; the frame CPU of its home screen
// 11-12 % lower with the same change made by hand).
//
// The chainer reads properties at two times:
//   - modavd.chain (the master switch) when zygote starts: zygote installs it only when it is 1, and setting it later
//     does nothing until the next zygote start. So it is set before the zygote restart of the guest library fixes:
//     in earlyGuestFixes for a launched boot of an instance set up before, and in afterBoot's step before 0a for the
//     rest (the first boot of a new instance, an owed boot). A boot whose zygote does not restart after it (an adopted
//     instance, a fix that was not mounted) runs without it; the log says so.
//   - modavd.chain.stage and modavd.chain.target when an app's process starts (the shim's initialize). Every other
//     property (verify, window_mb, fastinv, fastpub, stats_sec, disable) stays unset, at the chainer's defaults.
//
// Properties are gone at the next boot, so every boot sets them. ZygoteProp, our own, holds the pid of the
// zygote that ran when modavd.chain was first set to 1 in this boot: while that zygote still runs, the chainer is not
// in it. An older bridge does not read any of these, and the manager cannot tell, so the log says the list was
// written: the chainer's own logcat lines (tag modavd_chain, install: and enable:) say what took effect.

const (
	Prop       = "modavd.chain"
	StageProp  = "modavd.chain.stage"
	TargetProp = "modavd.chain.target"
	ZygoteProp = "modavd.mgr.chain.zygote"
	// Stage: stage 3, linking (the chainer's own default is 0, counting only)
	Stage = "3"
	// TargetMax: a non-ro property value holds at most 91 bytes
	TargetMax = 91
)

// DirectChainProbe prints getprop and zygote64's pid (no root needed).
const DirectChainProbe = `getprop && echo "zygote64_pid=$(pidof zygote64)"`

// DirectChainState is what DirectChainProbe read.
type DirectChainState struct {
	On     bool   // modavd.chain is 1
	Stage  string // modavd.chain.stage as set
	Target string // modavd.chain.target as set
	Marker string // ZygoteProp
	Zygote string // zygote64's pid, "" when not running
	Bridge string // ro.dalvik.vm.native.bridge
}

// ReadDirectChainState parses DirectChainProbe's output.
func ReadDirectChainState(out string) DirectChainState {
	var s DirectChainState
	for _, line := range contract.OutputLines(out) {
		if pid, ok := strings.CutPrefix(strings.TrimSpace(line), "zygote64_pid="); ok {
			if IsDigits(pid) {
				s.Zygote = pid
			}
			continue
		}
		name, value, ok := getpropLine(line)
		if !ok {
			continue
		}
		switch name {
		case Prop:
			s.On = value == "1"
		case StageProp:
			s.Stage = value
		case TargetProp:
			s.Target = value
		case ZygoteProp:
			s.Marker = value
		case "ro.dalvik.vm.native.bridge":
			s.Bridge = value
		}
	}
	return s
}

// IsDigits reports whether s is a non-empty decimal string.
func IsDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, c := range s {
		if c < '0' || c > '9' {
			return false
		}
	}
	return true
}

// DirectChainTargets is want as modavd.chain.target takes it: the names joined by commas, as many as fit into a
// property value in the order written; dropped are the rest.
func DirectChainTargets(want []string) (target string, kept, dropped []string) {
	for _, pkg := range want {
		next := pkg
		if target != "" {
			next = target + "," + pkg
		}
		if len(next) > TargetMax {
			dropped = append(dropped, pkg)
			continue
		}
		target, kept = next, append(kept, pkg)
	}
	return target, kept, dropped
}

// DirectChainScript sets the properties from s to target: stage, target, the zygote marker (only the first time in a
// boot) and then the master switch; with no target, the switch off (a zygote that has the chainer then leaves every
// new process alone). target holds valid package names only (instsettings) and s.Zygote digits only (or ""), so they
// go into the script as they are. "" when nothing changes.
func DirectChainScript(s DirectChainState, target string) string {
	if target == "" {
		if s.On {
			return "setprop " + Prop + " 0"
		}
		return ""
	}
	var cmds []string
	if s.Stage != Stage {
		cmds = append(cmds, "setprop "+StageProp+" "+Stage)
	}
	if s.Target != target {
		cmds = append(cmds, "setprop "+TargetProp+" "+target)
	}
	if !s.On {
		if s.Marker == "" && s.Zygote != "" {
			cmds = append(cmds, "setprop "+ZygoteProp+" "+s.Zygote)
		}
		cmds = append(cmds, "setprop "+Prop+" 1")
	}
	return strings.Join(cmds, "; ")
}

// DirectChainService binds direct chaining to a Manager's log, selected guest and bridge identity.
type DirectChainService struct {
	Log        *logx.Logger
	Shell      func(context.Context, int, string, time.Duration) adb.Result
	Su         func(context.Context, int, string, time.Duration) adb.Result
	BridgeProp string
}

// Set puts the properties in line with settings' ndk_direct_chain. Quiet: ReportBack reads them
// back and logs. before is what was set until this call (zero when it could not be read).
func (s DirectChainService) Set(ctx context.Context, inst *avd.Instance, settings instsettings.Settings) (before DirectChainState) {
	if !contract.BridgeGuestSupported(inst.Config) {
		return before // a native ARM64 guest has no translation layer
	}
	i := inst.Index
	res := s.Shell(ctx, i, DirectChainProbe, 0)
	if res.Code != 0 {
		s.Log.Debugf("实例 %d 直接链接: 读不了客体属性: %s", i, contract.OrText(contract.Tail(res.Out, 200), fmt.Sprintf("退出码 %d", res.Code)))
		return before
	}
	before = ReadDirectChainState(res.Out)
	target, _, _ := DirectChainTargets(settings.NDKDirectChain)
	if script := DirectChainScript(before, target); script != "" {
		if r := s.Su(ctx, i, script, 0); r.Code != 0 {
			s.Log.Debugf("实例 %d 直接链接: 设属性失败: %s", i, contract.OrText(contract.Tail(r.Out, 200), fmt.Sprintf("退出码 %d", r.Code)))
		}
	}
	return before
}

// ReportBack reads the properties back after the guest library fixes (and their zygote restart) and logs what
// came of Set; before is what that call found.
func (s DirectChainService) ReportBack(ctx context.Context, inst *avd.Instance, settings instsettings.Settings, before DirectChainState) {
	if !contract.BridgeGuestSupported(inst.Config) {
		return
	}
	i := inst.Index
	want := settings.NDKDirectChain
	res := s.Shell(ctx, i, DirectChainProbe, 0)
	if res.Code != 0 {
		detail := contract.OrText(contract.Tail(res.Out, 200), fmt.Sprintf("退出码 %d", res.Code))
		if len(want) > 0 {
			s.Log.Warnf("实例 %d 转译层直接链接名单读不回客体属性，没确认: %s", i, detail)
		} else {
			// an empty list is one somebody wrote (the default is not empty): on an instance that was already running,
			// the switch an earlier start of this boot set may still be 1 (as setupNoSigsegv warns for its list)
			s.Log.Warnf("实例 %d 转译层直接链接名单设成了空，但读不了客体属性，没确认这次开机早先打开的有没有关上: %s", i, detail)
		}
		return
	}
	now := ReadDirectChainState(res.Out)
	if target, _, _ := DirectChainTargets(want); target == "" && now.On {
		// The list is empty and the switch an earlier start of this boot set is still on: Set could not
		// read the guest (so it wrote nothing) or its write did not take. Turn it off here once and read it back; a
		// switch still on after that is the warning below.
		before.On = true
		if r := s.Su(ctx, i, DirectChainScript(now, ""), 0); r.Code != 0 {
			s.Log.Debugf("实例 %d 直接链接: 关总开关失败: %s", i, contract.OrText(contract.Tail(r.Out, 200), fmt.Sprintf("退出码 %d", r.Code)))
		} else if again := s.Shell(ctx, i, DirectChainProbe, 0); again.Code == 0 {
			now = ReadDirectChainState(again.Out)
		}
	}
	userSet := settings.Source(instsettings.KeyNDKDirectChain) != instsettings.Auto
	if warn, msg := DirectChainReport(i, want, before, now, userSet, s.BridgeProp); msg != "" {
		if warn {
			s.Log.Warnf("%s", msg)
		} else {
			s.Log.Infof("%s", msg)
		}
	}
}

// DirectChainReport judges the properties read back (now) against want; before is what was set until this start's
// Set. No message when nothing is wanted and nothing was on, nor for the auto list on an instance
// without the execution bridge (`start --no-bridge` chose that). The message says the list was written, never that
// the games run chained: only a bridge with the chainer does that, and its logcat lines are the proof.
func DirectChainReport(i int, want []string, before, now DirectChainState, userSet bool, bridgeProp string) (warn bool, msg string) {
	target, kept, dropped := DirectChainTargets(want)
	if target == "" {
		if now.On {
			return true, fmt.Sprintf("实例 %d 转译层直接链接没关上：读回 %s=1", i, Prop)
		}
		if len(dropped) > 0 {
			// names were written and not one of them fits: nothing is chained, which is not "cleared"
			return true, fmt.Sprintf("实例 %d 转译层直接链接名单一个都没写进去，属性放不下: %s", i, pkgsText(dropped))
		}
		if before.On {
			return false, fmt.Sprintf("实例 %d 转译层直接链接: 名单已清空，之后启动的游戏都不链接", i)
		}
		return false, ""
	}
	if !now.On || now.Stage != Stage || now.Target != target {
		return true, fmt.Sprintf("实例 %d 转译层直接链接名单没设上：要的 %s，读回 %s=%s、%s=%s", i, pkgsText(kept),
			Prop, contract.OrText(DirectChainBoolText(now.On), "无"), TargetProp, contract.OrText(now.Target, "无"))
	}
	if now.Bridge != bridgeProp {
		if !userSet {
			return false, ""
		}
		return true, fmt.Sprintf("实例 %d 转译层直接链接名单（%s）不起作用：实例没装执行桥（%s）", i, pkgsText(kept),
			contract.OrText(now.Bridge, "没有原生桥"))
	}
	var notes []string
	if len(dropped) > 0 {
		warn = true
		notes = append(notes, fmt.Sprintf("属性放不下，没写进去的: %s", pkgsText(dropped)))
	}
	if now.Zygote != "" && now.Marker == now.Zygote {
		// this zygote ran before the switch was set: the chainer is not in it
		warn = true
		notes = append(notes, "这次开机的 zygote 在总开关打开之前就起来了，下次开机才生效")
	}
	msg = fmt.Sprintf("实例 %d 转译层直接链接名单已写进客体属性: %s（执行桥在这些游戏启动时读它，生效时 logcat 有 modavd_chain 的 enable 行）",
		i, pkgsText(kept))
	if len(notes) > 0 {
		msg += "；" + strings.Join(notes, "；")
	}
	return warn, msg
}

// DirectChainBoolText is "1" for on and "" for off, as a getprop of an unset or other value reads to us.
func DirectChainBoolText(on bool) string {
	if on {
		return "1"
	}
	return ""
}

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

func pkgsText(pkgs []string) string {
	if len(pkgs) == 0 {
		return "无"
	}
	return strings.Join(pkgs, "、")
}
