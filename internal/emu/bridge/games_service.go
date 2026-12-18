package bridge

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

// GamesService binds the game gate list to a Manager's log, selected guest and bridge identity.
type GamesService struct {
	Log        *logx.Logger
	Shell      func(context.Context, int, string, time.Duration) adb.Result
	Su         func(context.Context, int, string, time.Duration) adb.Result
	BridgeProp string
}

// Switch changes the list on a guest where modavd.gate.managed is 1 already (an instance taken over while it runs,
// or started again in the same boot): the bridge goes by the per-package properties from the first write, so writing
// all of them in one script could stop half way with the old list and the new one both on (A+B). It sets the packages
// that go to 0 first and reads them back, and only once none is left on sets the new ones to 1 and reads back again:
// a step that fails leaves a part of the old list or a part of the new, never both. A write that fails or a read-back
// that is not what was written is tried again once (once in all, not once per step); after that the warning says what
// the guest has now, as read back. A read-back that fails is not confirmed, and the log says so.
// It returns the state read back last and whether to go on to the report.
func (s GamesService) Switch(ctx context.Context, i int, state GamesState, want []string) (GamesState, bool) {
	retried := false
	for _, step := range []func(GamesState, []string) []string{GamesOff, GamesOn} {
		for {
			cmds := step(state, want)
			if len(cmds) == 0 {
				break
			}
			w := s.Su(ctx, i, strings.Join(cmds, " && "), 0)
			r := s.Shell(ctx, i, "getprop", 0)
			if r.Code != 0 {
				s.Log.Warnf("实例 %d 执行桥游戏名单改到一半读不回客体属性，没确认客体里现在生效的是哪些: %s", i, contract.OrText(contract.Tail(r.Out, 200), fmt.Sprintf("退出码 %d", r.Code)))
				return state, false
			}
			state = ReadGamesState(r.Out)
			if len(step(state, want)) == 0 && state.Managed == "1" {
				break
			}
			if !retried {
				retried = true
				continue
			}
			if w.Code != 0 {
				s.Log.Warnf("实例 %d 执行桥游戏名单没改完（实例在运行，试了两次）: %s；要的 %s，读回 %s=%s、客体里现在名单里的 %s", i,
					contract.OrText(contract.Tail(w.Out, 200), fmt.Sprintf("退出码 %d", w.Code)), GamesPkgsText(want), GateManagedProp, contract.OrText(state.Managed, "无"), GamesPkgsText(state.GamesOn))
			} else {
				s.Log.Warnf("实例 %d 执行桥游戏名单没改完（实例在运行，试了两次，写了但读回不对）：要的 %s，读回 %s=%s、客体里现在名单里的 %s", i,
					GamesPkgsText(want), GateManagedProp, contract.OrText(state.Managed, "无"), GamesPkgsText(state.GamesOn))
			}
			return state, false
		}
	}
	return state, true
}

// Setup puts the properties in line with settings' bridge_games and logs what came of it.
func (s GamesService) Setup(ctx context.Context, inst *avd.Instance, settings instsettings.Settings) {
	if !contract.BridgeGuestSupported(inst.Config) {
		return // a native ARM64 guest has no translation layer and no bridge
	}
	i := inst.Index
	want := settings.BridgeGames
	userSet := settings.Source(instsettings.KeyBridgeGames) != instsettings.Auto
	res := s.Shell(ctx, i, "getprop", 0)
	if res.Code != 0 {
		s.Log.Warnf("实例 %d 执行桥游戏名单没设上（读不了客体属性）: %s", i, contract.OrText(contract.Tail(res.Out, 200), fmt.Sprintf("退出码 %d", res.Code)))
		return
	}
	state := ReadGamesState(res.Out)
	if state.Bridge != s.BridgeProp {
		// nothing to set: no bridge reads it. The auto list on such an instance was chosen (`start --no-bridge`); a list
		// somebody wrote is worth a word
		if userSet && len(want) > 0 {
			s.Log.Warnf("实例 %d 执行桥游戏名单（%s）不起作用：实例没装执行桥（%s）", i, GamesPkgsText(want), contract.OrText(state.Bridge, "没有原生桥"))
		}
		return
	}
	if state.Managed == "1" {
		// the switch is on already: the list is changed in two steps, see Switch
		var ok bool
		if state, ok = s.Switch(ctx, i, state, want); !ok {
			return
		}
	} else if script := GamesScript(state, want); script != "" {
		if r := s.Su(ctx, i, script, 0); r.Code != 0 {
			s.Log.Warnf("实例 %d 执行桥游戏名单没设上: %s", i, contract.OrText(contract.Tail(r.Out, 200), fmt.Sprintf("退出码 %d", r.Code)))
			return
		}
		// read back: an output that cannot be read is no proof of anything
		r := s.Shell(ctx, i, "getprop", 0)
		if r.Code != 0 {
			s.Log.Warnf("实例 %d 执行桥游戏名单写了但读不回客体属性，没确认: %s", i, contract.OrText(contract.Tail(r.Out, 200), fmt.Sprintf("退出码 %d", r.Code)))
			return
		}
		state = ReadGamesState(r.Out)
	}
	if warn, msg := GamesReport(i, want, settings.Describe(instsettings.KeyBridgeGames), state); warn {
		s.Log.Warnf("%s", msg)
	} else {
		s.Log.Infof("%s", msg)
	}
}
