// Package bridgegames applies and verifies the execution bridge's per-package game gate list.
package bridge

import (
	"fmt"
	"slices"
	"strings"

	"modavd/internal/emu/contract"
	"modavd/internal/instsettings"
)

// Which games the execution bridge is for (ModAVD/ModAVD#506). The bridge's companion library decides per app process,
// when it starts, whether it is one of its games; every other app runs as without the bridge. It has three sources, the
// first one set decides (ModAVD bridge/companion gate_list.h):
//   - modavd.gate.target set (non-empty): that list replaces everything. For troubleshooting by hand; never touched here.
//   - modavd.gate.managed = 1: only gateOnPrefix + <package> = 1 is on the list, one property per package (a property
//     name has no 91-byte limit, a value has).
//   - neither: the list built into the library.
//
// The manager decides with the second from bridge_games of the instance's modavd.toml (instsettings): auto is the
// version's recommended list, a list written there replaces it, [] is none. Properties are gone at the next boot, so
// every boot sets them, on an instance with the bridge only; one left at 1 by an earlier start of this boot whose list
// had it is set to 0. An app started before this step keeps what it got. An older bridge does not read these
// properties (it goes by its built-in list), and the manager cannot tell, so the log says the list was written, not
// that it took effect: the bridge's own logcat line (gate: … source=managed) says that.

const (
	GateManagedProp = "modavd.gate.managed"
	GateOnPrefix    = "modavd.gate.on."
	GateTargetProp  = "modavd.gate.target"
)

// GamesState is what `getprop` says about the bridge's list.
type GamesState struct {
	Managed string   // modavd.gate.managed as set
	GamesOn []string // the packages whose gateOnPrefix property is 1, sorted
	Target  string   // modavd.gate.target as set
	Bridge  string   // ro.dalvik.vm.native.bridge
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

func ReadGamesState(out string) GamesState {
	var s GamesState
	for _, line := range contract.OutputLines(out) {
		name, value, ok := getpropLine(line)
		if !ok {
			continue
		}
		switch {
		case name == "ro.dalvik.vm.native.bridge":
			s.Bridge = value
		case name == GateManagedProp:
			s.Managed = value
		case name == GateTargetProp:
			s.Target = value
		case strings.HasPrefix(name, GateOnPrefix) && value == "1":
			if pkg := strings.TrimPrefix(name, GateOnPrefix); instsettings.ValidPackage(pkg) {
				s.GamesOn = append(s.GamesOn, pkg)
			}
		}
	}
	slices.Sort(s.GamesOn)
	return s
}

// GamesScript sets the properties from s to want: 1 for those wanted and not on, 0 for those on and not wanted, and
// modavd.gate.managed = 1 last, so that the bridge goes by the per-package properties only once they are in place.
// "" when nothing changes. want holds valid package names only (instsettings), so they go into the script as they are.
// The commands are chained with &&: when one fails the rest do not run, so the switch is not turned on over a list
// that is only half there (the bridge then keeps to its built-in list) and su's exit code says so. For a guest where
// the switch is not 1 yet (a cold start); where it is, GamesService.Switch.
func GamesScript(s GamesState, want []string) string {
	var cmds []string
	for _, pkg := range want {
		if !slices.Contains(s.GamesOn, pkg) {
			cmds = append(cmds, "setprop "+GateOnPrefix+pkg+" 1")
		}
	}
	for _, pkg := range s.GamesOn {
		if !slices.Contains(want, pkg) {
			cmds = append(cmds, "setprop "+GateOnPrefix+pkg+" 0")
		}
	}
	if s.Managed != "1" {
		cmds = append(cmds, "setprop "+GateManagedProp+" 1")
	}
	return strings.Join(cmds, " && ")
}

// GamesOff is the commands that set to 0 the packages on in s and not in want; GamesOn those that set to 1 the packages in
// want and not on in s. Used, in this order, on a guest where modavd.gate.managed is 1 already.
func GamesOff(s GamesState, want []string) []string {
	var cmds []string
	for _, pkg := range s.GamesOn {
		if !slices.Contains(want, pkg) {
			cmds = append(cmds, "setprop "+GateOnPrefix+pkg+" 0")
		}
	}
	return cmds
}

func GamesOn(s GamesState, want []string) []string {
	var cmds []string
	for _, pkg := range want {
		if !slices.Contains(s.GamesOn, pkg) {
			cmds = append(cmds, "setprop "+GateOnPrefix+pkg+" 1")
		}
	}
	return cmds
}

func GamesPkgsText(pkgs []string) string {
	if len(pkgs) == 0 {
		return "无"
	}
	var b strings.Builder
	for k, pkg := range pkgs {
		if k > 0 {
			b.WriteString("、")
		}
		b.WriteString(pkg)
	}
	return b.String()
}

// GamesReport judges the properties read back (now, on an instance with the bridge) against want; desc is the switch as
// the settings summary words it ("auto（…）", "固定为 …（…）"). The message says the list was written, never that the
// bridge goes by it: an older bridge does not read the properties, and the bridge's logcat line is the proof.
func GamesReport(i int, want []string, desc string, now GamesState) (warn bool, msg string) {
	if now.Managed != "1" || !slices.Equal(slices.Sorted(slices.Values(want)), now.GamesOn) {
		return true, fmt.Sprintf("实例 %d 执行桥游戏名单没设上：要的 %s，读回 %s=%s、名单里的 %s", i, GamesPkgsText(want),
			GateManagedProp, contract.OrText(now.Managed, "无"), GamesPkgsText(now.GamesOn))
	}
	if now.Target != "" {
		// set by hand for troubleshooting: it wins over the list, so nothing on how the list would show in logcat. One
		// format string of its own, not a tail glued to the lines below: a message is translated by the key it was made
		// from (i18n), and one made of two is matched by neither
		return true, fmt.Sprintf("实例 %d 执行桥游戏名单已写进客体属性: %s；但设了 %s（排障用），执行桥这时按它、不按这个名单", i, desc, GateTargetProp)
	}
	if len(want) == 0 {
		// no listed process, so no gate: line either; still "if the bridge reads them", as for a list with games
		return false, fmt.Sprintf("实例 %d 执行桥游戏名单已写进客体属性: %s（名单是空的：执行桥认这些属性的话，之后启动的应用都不走执行桥）", i, desc)
	}
	return false, fmt.Sprintf("实例 %d 执行桥游戏名单已写进客体属性: %s（执行桥在游戏进程启动时读它，生效时 logcat 有 source=managed 的 gate: 行）", i, desc)
}
