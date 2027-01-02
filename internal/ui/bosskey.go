package ui

import (
	"context"
	"maps"
	"net/http"
	"slices"
	"sync"
	"time"

	"modavd/internal/bosskey"
	"modavd/internal/errs"
	"modavd/internal/logx"
)

// Boss keys and the tray icon (ModAVD/ModAVD#101). On Windows the manager keeps an icon in the notification area and
// registers the instances' boss keys as global hot keys (RegisterHotKey): a combination can be registered by one
// process only, and the manager is the one process that stays (closing its window leaves it in the tray; 退出 in the
// icon's menu ends it). A key is registered only while some instance using it runs with a window, so it is not held
// from other programs for nothing; one key used by several instances is registered once, and a press hides or shows
// all of them (emu.ToggleBossKey). A key another program holds is shown on the instance's settings page.

// trayHost is the tray icon with the hot keys (tray_windows.go: win.Tray); tests inject a fake.
type trayHost interface {
	RegisterHotKey(id int, k bosskey.Key) error
	UnregisterHotKey(id int)
	// TryHotKey registers k and lets go of it at once: nil when it could be registered now.
	TryHotKey(k bosskey.Key) error
	Confirm(string) (bool, error)
	Inform(string) error
	Close()
}

// trayEvents are delivered in order off the native window thread.
type trayEvents struct {
	hotKey                         func(id int)
	click, doubleClick, open, exit func()
	instances                      func() []trayInstance
	instance                       func(index int)
}

// trayInstance is the safe, nonblocking snapshot consumed while the native menu is being built.
type trayInstance struct {
	Index   int
	Title   string
	Status  string
	Enabled bool
}

type newTrayFunc func(tip string, ev trayEvents) (trayHost, error)

// bossKeys is the registration of the keys in use: one hot key id per key.
type bossKeys struct {
	mu    sync.Mutex
	host  trayHost
	log   *logx.Logger
	ids   map[string]int  // key -> id, registered now
	taken map[string]bool // another program has it: its last register or try failed
}

func newBossKeys(host trayHost, log *logx.Logger) *bossKeys {
	return &bossKeys{host: host, log: log, ids: map[string]int{}, taken: map[string]bool{}}
}

// freeID is the smallest hot key id not in use (1 on; 0 is left alone).
func (b *bossKeys) freeID() int {
	used := map[int]bool{}
	for _, id := range b.ids {
		used[id] = true
	}
	id := 1
	for used[id] {
		id++
	}
	return id
}

// sync makes the registered keys the wanted ones: releases the others, registers the new ones, and tries again the
// wanted keys another program had (it may have let go). Changes are logged once, not on every round.
func (b *bossKeys) sync(want map[string]bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for key, id := range b.ids {
		if !want[key] {
			b.host.UnregisterHotKey(id)
			delete(b.ids, key)
			b.log.Infof("老板键 %s 没有带窗口运行的实例在用，已注销", key)
		}
	}
	for _, key := range slices.Sorted(maps.Keys(want)) {
		if _, ok := b.ids[key]; ok || key == "" {
			continue
		}
		k, err := bosskey.Parse(key)
		if err != nil {
			continue // emu reads only valid keys
		}
		id := b.freeID()
		if err := b.host.RegisterHotKey(id, k); err != nil {
			if !b.taken[key] {
				b.log.Warnf("无法启用老板键 %s，请换一组按键再试", key)
				b.log.Infof("%s", errs.LogText(err))
			}
			b.taken[key] = true
			continue
		}
		if b.taken[key] {
			b.log.Infof("老板键 %s 现在注册上了", key)
		}
		delete(b.taken, key)
		b.ids[key] = id
		b.log.Infof("已注册老板键 %s", key)
	}
}

// keyOf is the key registered as id ("" when none).
func (b *bossKeys) keyOf(id int) string {
	b.mu.Lock()
	defer b.mu.Unlock()
	for key, kid := range b.ids {
		if kid == id {
			return key
		}
	}
	return ""
}

// check tries key now (a canonical key; "" = none): taken when another program has it. A key this manager holds
// is not taken: several instances may share one.
func (b *bossKeys) check(key string) bool {
	if key == "" {
		return false
	}
	k, err := bosskey.Parse(key)
	if err != nil {
		return false
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if _, ok := b.ids[key]; ok {
		return false
	}
	if err := b.host.TryHotKey(k); err != nil {
		b.taken[key] = true
		return true
	}
	delete(b.taken, key)
	return false
}

// takenKeys are the keys another program holds, as far as the manager found out.
func (b *bossKeys) takenKeys() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := []string{}
	for key := range b.taken {
		out = append(out, key)
	}
	slices.Sort(out)
	return out
}

// close lets go of every key and removes the icon.
func (b *bossKeys) close() {
	b.mu.Lock()
	defer b.mu.Unlock()
	for key, id := range b.ids {
		b.host.UnregisterHotKey(id)
		delete(b.ids, key)
	}
	b.host.Close()
}

// ---- the server's side ------------------------------------------------------------------------------------------

// startTray puts up the icon and starts registering the boss keys. A tray that cannot start is only logged: the
// manager then runs as before (it exits with its window) and has no boss keys.
func (s *server) startTray(newTray newTrayFunc) {
	tip := "ModAVD 管理器 · " + s.root.Dir
	host, err := newTray(tip, trayEvents{hotKey: s.onHotKey, click: s.onTrayOpen, doubleClick: s.onTrayDoubleClick,
		open: s.onTrayOpen, exit: s.onTrayExit, instances: s.runningTrayInstances, instance: s.onTrayInstance})
	if err != nil {
		s.log.Warnf("无法显示托盘图标，老板键未启用；关闭窗口将退出管理器")
		s.log.Infof("%s", errs.LogText(err))
		return
	}
	s.tray = host
	s.boss = newBossKeys(host, s.log)
	s.trayExit = make(chan struct{})
	s.log.Infof("管理器图标已放进托盘；关掉窗口后管理器留在托盘，老板键照常能用")
	// Seed the menu snapshot before the first right click can race the first timer tick.
	s.syncBossKeys()
	go s.bossLoop()
}

// bossLoop keeps the registered keys in step with the instances: every pollEvery, and at once after a setting
// changed. It asks for processes and instance files only, no adb, so it runs whether or not a page is open.
func (s *server) bossLoop() {
	t := time.NewTicker(s.pollEvery)
	defer t.Stop()
	for {
		s.syncBossKeys()
		select {
		case <-s.ctx.Done():
			return
		case <-t.C:
		case <-s.bossKick:
		}
	}
}

func (s *server) kickBossKeys() {
	select {
	case s.bossKick <- struct{}{}:
	default:
	}
}

func (s *server) syncBossKeys() {
	ctx, cancel := context.WithTimeout(s.ctx, 30*time.Second)
	defer cancel()
	targets, err := s.poll.BossKeyTargets(ctx)
	if err != nil {
		if s.ctx.Err() == nil {
			s.log.Debugf("托盘：读不了运行实例列表: %v", err)
		}
		return
	}
	// Keep a compact snapshot for the Win32 popup. The native window thread only reads this cache;
	// it never scans processes or waits for the emulator while opening the menu.
	s.trayTargetsMu.Lock()
	s.trayTargets = slices.Clone(targets)
	s.trayTargetsMu.Unlock()
	want := map[string]bool{}
	for _, t := range targets {
		if t.Windowed && t.BossKey != "" {
			want[t.BossKey] = true
		}
	}
	s.boss.sync(want)
}

func (s *server) runningTrayInstances() []trayInstance {
	s.trayTargetsMu.RLock()
	targets := slices.Clone(s.trayTargets)
	s.trayTargetsMu.RUnlock()
	out := make([]trayInstance, 0, len(targets))
	for _, target := range targets {
		if !target.Running {
			continue
		}
		row := trayInstance{Index: target.Index, Title: target.Title, Enabled: target.CanOpenWindow}
		switch {
		case target.Windowed && target.WindowVisibleKnown && !target.WindowVisible:
			row.Status = "hidden"
		case target.Windowed:
			row.Status = "shown"
		case target.CanOpenWindow:
			row.Status = "background"
		default:
			row.Status = "no-window"
		}
		out = append(out, row)
	}
	return out
}

// onTrayInstance only admits a short job. Window attachment and foreground restoration run in the
// job worker, so this tray callback can return and the event worker remains available to Open/Exit.
func (s *server) onTrayInstance(index int) {
	if index < 0 || s.ctx.Err() != nil {
		return
	}
	select {
	case <-s.trayExit:
		return
	default:
	}
	_, err := s.startJob(kindWindow, index, func(ctx context.Context, _ *job, b backend) (any, error) {
		info, err := b.Info(ctx, index)
		if err != nil {
			return nil, err
		}
		if !info.Running {
			return nil, errs.Newf(errs.NotReady, "实例 %d 已不在运行", index)
		}
		if !info.Booted {
			return nil, notBooted(index)
		}
		res, err := b.RaiseWindow(ctx, index)
		if err != nil {
			return nil, err
		}
		if res == nil || res.Windows == 0 {
			return nil, errs.Newf(errs.NotReady, "实例 %d 的窗口未能打开", index).
				WithAdvice("请稍后重试；如果仍然无法打开，请关机后重新开机")
		}
		return res, nil
	})
	if err != nil {
		if errs.CodeOf(err) == errs.Busy {
			s.log.Debugf("托盘实例 %d 的窗口操作未启动：%s", index, errs.As(err).Message)
		} else {
			s.log.Warnf("托盘实例 %d 的窗口操作未启动：%s", index, errs.As(err).Message)
		}
		s.kickBossKeys()
	}
}

// onHotKey is a press of a registered key: the instances using it are hidden or shown, one press at a time.
func (s *server) onHotKey(id int) {
	key := s.boss.keyOf(id)
	if key == "" {
		return
	}
	s.toggleMu.Lock()
	defer s.toggleMu.Unlock()
	if s.trayStopped {
		return
	}
	ctx, cancel := context.WithTimeout(s.ctx, 30*time.Second)
	defer cancel()
	if _, err := s.mgr.ToggleBossKey(ctx, key); err != nil && s.ctx.Err() == nil {
		s.log.Warnf("老板键 %s 没切换成: %s", key, errs.As(err).Message)
	}
	s.kickBossKeys()
}

// onTrayDoubleClick toggles this root's manager Edge windows, or opens one when none exists.
func (s *server) onTrayDoubleClick() { s.trayManagerWindow(true) }

// onTrayOpen handles a single click or the Open Manager menu item, without changing instance windows.
func (s *server) onTrayOpen() { s.trayManagerWindow(false) }

func (s *server) trayManagerWindow(toggle bool) {
	s.toggleMu.Lock()
	defer s.toggleMu.Unlock()
	if s.trayStopped || s.windowClosing || s.base == "" {
		return
	}
	if found, err := s.managerWindows(toggle); err != nil {
		s.log.Warnf("未能切换管理器窗口")
		s.log.Infof("%s", errs.LogText(err))
		return
	} else if found {
		return
	}
	if w, err := s.launch(s.base + "?t=" + s.token); err != nil {
		s.log.Errorf("无法打开管理器窗口")
		s.log.Infof("%s", errs.LogText(err))
	} else {
		s.rememberWindow(w)
	}
}

// Include the version check. Committing to a normal exit here would leave no
// way to cancel the download that follows. Called with jobs.mu held.
func (s *server) downloadingUpdateLocked() *job {
	j := s.jobs.busyWith(kindUpdate, rootJobIndex)
	if j == nil || j.view.Kind != kindUpdate || j.updatePhase != updatePreparing || s.handingOff.Load() {
		return nil
	}
	if p := j.view.Progress; p != nil && p.Step != "checking" && p.Step != "downloading" && p.Step != "canceling" {
		return nil
	}
	return j
}

func (s *server) onTrayExit() {
	if !s.trayExitPending.CompareAndSwap(false, true) {
		return
	}
	s.log.Infof("在托盘菜单里点了退出")
	s.jobs.mu.Lock()
	j := s.downloadingUpdateLocked()
	if j == nil {
		close(s.trayExit)
		s.jobs.mu.Unlock()
		return
	}
	s.jobs.mu.Unlock()
	// Keep hot keys and Open manager working while the question is on screen.
	go func() {
		if s.cancelDownloadForExit(j, jobDrainOnCancel) {
			s.jobs.mu.Lock()
			close(s.trayExit)
			s.jobs.mu.Unlock()
		} else {
			s.trayExitPending.Store(false)
		}
	}()
}

func (s *server) cancelDownloadForExit(j *job, wait time.Duration) bool {
	// A cancellation already requested from the page needs only the bounded wait.
	if v := s.jobView(j); v.State == stateRunning && v.Progress != nil && v.Progress.Step == "canceling" {
		return s.waitUpdateForExit(j, wait)
	}
	yes, err := s.tray.Confirm("要取消本次整包更新并退出管理器吗？")
	if err != nil {
		s.log.Warnf("无法显示退出确认窗口（%v）", err)
	}
	if !yes || err != nil {
		return false
	}
	// The download may have finished or been replaced while the dialog was open.
	s.jobs.mu.Lock()
	if s.downloadingUpdateLocked() != j {
		msg := "本次更新的下载阶段已结束，无法再从托盘取消。"
		if s.handingOff.Load() || (j.view.State == stateRunning && j.updatePhase == updateExclusive) {
			msg = "整包更新已进入安装阶段，无法取消。"
		} else if j.view.State != stateRunning {
			msg = "本次整包更新已结束。如需退出管理器，请再点一次「退出」。"
		}
		s.jobs.mu.Unlock()
		s.trayExitNotice(msg)
		return false
	}
	id := j.view.ID
	s.cancelUpdateLocked(j)
	s.jobs.mu.Unlock()
	s.log.Infof("[%s] 请求取消", id)
	return s.waitUpdateForExit(j, wait)
}

func (s *server) trayExitNotice(msg string) {
	if err := s.tray.Inform(msg); err != nil {
		s.onTrayOpen()
	}
}

func (s *server) waitUpdateForExit(j *job, wait time.Duration) bool {
	select {
	case <-j.done:
		return true
	case <-s.ctx.Done():
		return false
	case <-time.After(wait):
		msg := "整包更新还没停止，管理器将保持运行。请在「问题反馈」的操作记录中查看进度，稍后再从托盘退出。"
		s.log.Warnf("%s", msg)
		s.trayExitNotice(msg)
		return false
	}
}

// stopTray restores hidden instances, releases the keys and removes the icon.
// An explicit tray exit also closes this root's manager windows.
func (s *server) stopTray() {
	if s.tray == nil {
		return
	}
	s.toggleMu.Lock()
	if s.trayStopped {
		s.toggleMu.Unlock()
		return
	}
	// Already-dispatched callbacks may arrive after Close. None may hide windows again after cleanup.
	s.trayStopped = true
	select {
	case <-s.trayExit:
		if err := s.closeWindow(); err != nil {
			s.log.Warnf("退出前未能关闭管理器窗口")
			s.log.Infof("%s", errs.LogText(err))
		}
	default:
		if _, err := s.managerWindows(false); err != nil {
			s.log.Warnf("退出前未能显示管理器窗口")
			s.log.Infof("%s", errs.LogText(err))
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	if shown, err := s.mgr.ShowHiddenWindows(ctx); err != nil {
		s.log.Warnf("退出前没能显示藏起来的窗口: %s", errs.As(err).Message)
	} else if len(shown) > 0 {
		s.log.Infof("退出前显示了 %d 台实例藏起来的窗口", len(shown))
	}
	cancel()
	s.toggleMu.Unlock()
	s.boss.close()
}

// handleBossKeys is GET /api/boss-keys: whether this manager has boss keys, and the keys another program holds.
func (s *server) handleBossKeys(w http.ResponseWriter, r *http.Request) {
	out := struct {
		Supported bool     `json:"supported"`
		Taken     []string `json:"taken"`
	}{Taken: []string{}}
	if s.boss != nil {
		out.Supported, out.Taken = true, s.boss.takenKeys()
	}
	writeJSON(w, http.StatusOK, out)
}

// handleBossKeyCheck is POST /api/boss-keys/check {"key": "..."}: the key as it would be stored, and whether another
// program holds it right now (registered and let go at once).
func (s *server) handleBossKeyCheck(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Key *string `json:"key"`
	}
	if !decode(w, r, &body) {
		return
	}
	if body.Key == nil {
		writeError(w, errs.New(errs.Usage, "缺少 key"))
		return
	}
	if s.boss == nil {
		writeError(w, errs.New(errs.Unsupported, "这个管理器没有老板键（只有 Windows 有，或者托盘图标没放成）"))
		return
	}
	key, err := bosskey.Normalize(*body.Key)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, struct {
		Key   string `json:"key"`
		Taken bool   `json:"taken"`
	}{key, s.boss.check(key)})
}
