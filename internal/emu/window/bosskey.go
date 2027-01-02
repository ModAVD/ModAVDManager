// Package windowctl implements instance boss keys and multi-window tiling arrangement.
package window

import (
	"context"
	"modavd/internal/emu/contract"
	"slices"
	"strconv"

	"modavd/internal/avd"
	"modavd/internal/bosskey"
	"modavd/internal/engine"
	"modavd/internal/errs"
	"modavd/internal/host"
	"modavd/internal/jsonord"
	"modavd/internal/logx"
	"modavd/internal/root"
)

// Boss keys (ModAVD/ModAVD#101): every instance has a global hot key (bosskey) that hides or shows the windows of
// the instances using it. The manager registers the keys (internal/ui) and calls ToggleBossKey when one is pressed;
// the windows are shown and hidden by SetWindowVisible, like `modavd window`, so it does not matter who hid a window
// last. Windows only, like the window operations.

// ControlService manages boss keys and window arrangement on one ModAVD root.
type ControlService struct {
	Root             *root.Root
	Log              *logx.Logger
	Qemus            func(indexes []int) (map[int]host.Process, error)
	WindowTargetOf   func(i int, p host.Process) (pid uint32, windowed, known bool)
	WindowsShownOf   func(i int, pid uint32) (bool, int, error)
	SetWindowVisible func(ctx context.Context, i int, visible bool) error
}

func (s *ControlService) log() *logx.Logger {
	if s != nil && s.Log != nil {
		return s.Log
	}
	return logx.Nop()
}

// BossKeyOf resolves an instance's key from its listing record.
func (s *ControlService) BossKeyOf(i int, meta *jsonord.Obj) string {
	if !root.CurrentPlatform().Windows() {
		return ""
	}
	key, err := bosskey.Of(meta, i)
	if err != nil {
		s.log().Debugf("%v", err)
	}
	return key
}

// SetBossKey stores key (already Normalize'd; "" = none) as instances.<i>.bossKey, under the instance's config lock so
// a delete cannot write the instance back. AUTO-MAS keeps keys it does not know when it writes mas-avd.json, and a
// delete takes the key with the rest of instances.<i>.
func (s *ControlService) SetBossKey(i int, key string) error {
	l, err := s.Root.LockInstanceConfig(i)
	if err != nil {
		return err
	}
	defer l.Unlock()
	return s.Root.EditInstanceMeta(i, func(meta *jsonord.Obj) error {
		meta.Set(bosskey.MetaKey, jsonord.NewString(key))
		return nil
	})
}

// BossKeyTarget is one instance as the boss keys see it.
type BossKeyTarget struct {
	Index   int
	Title   string
	BossKey string // "" = none
	Running bool
	// Windowed: it runs with the emulator window (a headless one has no window: its key does nothing for it).
	Windowed bool
	PID      uint32 // the process that owns its window, when one is running
	// CanOpenWindow is true for an existing window or a managed engine that can attach one while running.
	CanOpenWindow bool
	// WindowVisibleKnown is true when the native window query found a window. WindowVisible distinguishes a hidden one.
	WindowVisible, WindowVisibleKnown bool
}

// BossKeyTargets lists the instances with their boss keys and whether they run with a window: no adb, only the
// instance files and a process scan, so the manager can ask every few seconds.
func (s *ControlService) BossKeyTargets(ctx context.Context) ([]BossKeyTarget, error) {
	if err := requireWindows(); err != nil {
		return nil, err
	}
	if err := contract.CtxErr(ctx); err != nil {
		return nil, err
	}
	insts, err := avd.List(s.Root)
	if err != nil {
		return nil, err
	}
	indexes := make([]int, len(insts))
	for k, in := range insts {
		indexes[k] = in.Index
	}
	procs, err := s.Qemus(indexes)
	if err != nil {
		return nil, err
	}
	out := make([]BossKeyTarget, 0, len(insts))
	instances := s.Root.MetadataLoose().Obj().Get("instances").Obj()
	for _, in := range insts {
		t := BossKeyTarget{Index: in.Index, Title: in.Title, BossKey: s.BossKeyOf(in.Index, instances.Get(strconv.Itoa(in.Index)).Obj()),
			CanOpenWindow: in.Engine.Runtime().Window == engine.WindowManager}
		if p, ok := procs[in.Index]; ok {
			t.Running = true
			t.PID, t.Windowed, _ = s.WindowTargetOf(in.Index, p)
			t.CanOpenWindow = t.CanOpenWindow || t.Windowed
			if t.Windowed && t.PID != 0 && s.WindowsShownOf != nil {
				shown, n, stateErr := s.WindowsShownOf(in.Index, t.PID)
				if stateErr == nil && n > 0 {
					t.WindowVisible, t.WindowVisibleKnown = shown, true
				}
			}
		}
		out = append(out, t)
	}
	return out, nil
}

// BossKeyToggle is what one press of a boss key did.
type BossKeyToggle struct {
	Key string
	// Visible: the windows were shown (false: hidden).
	Visible bool
	// Instances are those it showed or hid: the windowed running instances with this key, ascending.
	Instances []int
}

// ToggleBossKey is a press of boss key key: among the windowed running instances using it, all windows are hidden
// when one of them shows a window, else all are shown. Whether a window shows is asked of the window itself
// (IsWindowVisible), so a window hidden by AUTO-MAS or `modavd window` comes back too. Nothing to do (no such
// instance) is not an error.
func (s *ControlService) ToggleBossKey(ctx context.Context, key string) (*BossKeyToggle, error) {
	targets, err := s.BossKeyTargets(ctx)
	if err != nil {
		return nil, err
	}
	res := &BossKeyToggle{Key: key}
	var pids []uint32
	for _, t := range targets {
		if t.Windowed && key != "" && t.BossKey == key {
			res.Instances = append(res.Instances, t.Index)
			pids = append(pids, t.PID)
		}
	}
	if len(res.Instances) == 0 {
		return res, nil
	}
	anyShown := false
	for k, pid := range pids {
		shown, _, err := s.WindowsShownOf(res.Instances[k], pid)
		if err != nil {
			if errs.CodeOf(err) == errs.Unsupported {
				return nil, err
			}
			s.log().Warnf("看不了窗口是否显示: %v", err)
			continue
		}
		anyShown = anyShown || shown
	}
	res.Visible = !anyShown
	if err := s.setWindowsVisible(ctx, res.Instances, res.Visible); err != nil {
		return nil, err
	}
	return res, nil
}

// ShowHiddenWindows shows the windows of every windowed running instance that has one hidden (the tray icon, and
// the manager's exit: hidden windows would otherwise have nothing left to bring them back). Returns the instances
// it showed.
func (s *ControlService) ShowHiddenWindows(ctx context.Context) ([]int, error) {
	targets, err := s.BossKeyTargets(ctx)
	if err != nil {
		return nil, err
	}
	var hidden []int
	for _, t := range targets {
		if !t.Windowed {
			continue
		}
		if shown, n, err := s.WindowsShownOf(t.Index, t.PID); err == nil && n > 0 && !shown {
			hidden = append(hidden, t.Index)
		} else if err != nil && errs.CodeOf(err) == errs.Unsupported {
			return nil, err
		}
	}
	if err := s.setWindowsVisible(ctx, hidden, true); err != nil {
		return nil, err
	}
	return hidden, nil
}

func (s *ControlService) setWindowsVisible(ctx context.Context, indexes []int, visible bool) error {
	for _, i := range slices.Sorted(slices.Values(indexes)) {
		if err := s.SetWindowVisible(ctx, i, visible); err != nil {
			if errs.CodeOf(err) == errs.Unsupported {
				return err
			}
			s.log().Warnf("ModAVD 实例 %d 的窗口没切换成: %v", i, err)
		}
	}
	return nil
}

func requireWindows() error {
	if root.CurrentPlatform().Windows() {
		return nil
	}
	return errs.New(errs.Unsupported, "此窗口操作仅支持 Windows")
}
