// Package overlay implements the Windows boot-screen cover, disabled-window keeper,
// crash recovery marks, and pure state machine that tracks boot/setup progress.
package overlay

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"modavd/internal/emu/contract"
	"modavd/internal/host"
	"modavd/internal/i18n"
	"modavd/internal/logx"
	"modavd/internal/root"
)

// BootOverlayArg is the hidden subcommand both executables route to RunBootOverlay.
const BootOverlayArg = "__bootoverlay"

var (
	// CapNote: how long the cover stays up with its note after the cap put the windows back.
	CapNote = 3 * time.Second
	// DoneShow: how long the picture goes on after the instance is ready (the eruption and the fade).
	DoneShow = 2300 * time.Millisecond
	// EnableDeadline: how long one EnableWindow call is waited for.
	EnableDeadline = 2 * time.Second
	// RecoverBudget: how long a lifecycle command waits for a recovery it started in the background.
	RecoverBudget = time.Second
	// MarkLockWait: how long taking the mark's lock is waited for.
	MarkLockWait = 300 * time.Millisecond
	// WatchRecoverEvery: how often the boot watch looks for a mark whose overlay is gone.
	WatchRecoverEvery = time.Second
	// ConfirmWait: how long a start that is done waits for its overlay to have given the windows back.
	ConfirmWait = 2 * time.Second
	// GuardianWait: how long the keeper waits for the boot watch of the qemu before giving up on disabling windows.
	GuardianWait = 3 * time.Second
	// HardCap is the cap counted from the overlay's own start; emu wires it to DefaultBootTimeout + bootSetupCap.
	HardCap = func() time.Duration { return contract.DefaultBootTimeout + 60*time.Second }
	// BridgeScriptTimeout returns the bridge script timeout; emu wires it to bridgeScriptTimeout.
	BridgeScriptTimeout = func() time.Duration { return 5 * time.Minute }
	// OS is the platform's window operations; nil on non-Windows.
	OS Windows
)

const (
	StartLimit   = 30 * time.Second
	NoStartGrace = 1500 * time.Millisecond
	QemuGrace    = 2 * time.Second
	DoneCap      = 5 * time.Second
	GuardRetry   = 500 * time.Millisecond
	TrackGrace   = 2 * time.Second
	LogName      = "modavd-bootoverlay.log"
	LogMaxBytes  = 4 << 20
)

// Windows is what the overlay needs of the emulator's windows; Windows has WinWindows, tests fake it.
type Windows interface {
	Windows(pid uint32) ([]uintptr, error)
	IsToolbar(h uintptr) bool
	SetEnabled(h uintptr, on bool) bool
	Enabled(h uintptr) bool
	Identity(h uintptr) (pid uint32, class string)
}

// Win is a window an overlay disabled, with its owning process and class so reused handles are never touched.
type Win struct {
	H           uint64 `json:"h"`
	QemuPID     uint32 `json:"qemu_pid"`
	QemuCreated uint64 `json:"qemu_created"`
	Class       string `json:"class"`
}

// Mark is the content of .mas_<i>.overlay on disk.
type Mark struct {
	Round          string `json:"round"`
	OverlayPID     uint32 `json:"overlay_pid"`
	OverlayCreated uint64 `json:"overlay_created"`
	QemuPID        uint32 `json:"qemu_pid"`
	QemuCreated    uint64 `json:"qemu_created"`
	Windows        []Win  `json:"windows"`
}

func (k Mark) OverlayAlive() bool {
	return k.OverlayPID != 0 && (host.Process{PID: k.OverlayPID, Created: k.OverlayCreated}).Alive()
}

func (k Mark) SameOwner(o Mark) bool {
	return k.Round == o.Round && k.OverlayPID == o.OverlayPID && k.OverlayCreated == o.OverlayCreated
}

// QemuID is a process identity (PID + creation time).
type QemuID struct {
	PID     uint32
	Created uint64
}

// SetupMarkerView holds the fields of a setup marker relevant to the overlay.
type SetupMarkerView struct {
	Round       string
	Orientation string
}

// Service bridges overlay mark I/O, spawning, and runtime queries to the core manager.
type Service struct {
	Root             *root.Root
	Log              *logx.Logger
	LockPath         func(i int, kind string) string
	LockHeld         func(i int, kind string) bool
	WriteFileReplace func(path string, data []byte, tag string) error
	RotateLog        func(path string, maxBytes int64)
	MarkWrite        func(i int, k Mark) error
	Spawn            func(i int, round string) (host.Process, error)

	// Used by the Windows overlay process (overlay_windows.go).
	ReadSetupMarker  func(i int) (SetupMarkerView, bool)
	ReadReadyRound   func(i int) (string, bool)
	ReadBridgeBoot   func(i int) (contract.BridgeBootState, bool)
	ReadBootProgress func(i int) (contract.BootProgressSnapshot, bool)
	BootSetupOf      func(i int, q host.Process, startHeld bool, now time.Time, guestBootID func() string, round string) contract.BootSetupState
	WatchRunningFor  func(i int, q host.Process) bool
	FindQemu         func(i int) (host.Process, bool, error)
	BootProbe        func(ctx context.Context, i int, timeout time.Duration, reregister bool) (bool, bool)
	GuestBootID      func(ctx context.Context, i int) string
	WindowProgramOf  func(i int, q *host.Process) (host.Process, bool)
	ManagedWindow    func(i int) bool
	WindowTitle      func(i int) string
}

func (s *Service) log() *logx.Logger {
	if s != nil && s.Log != nil {
		return s.Log
	}
	return logx.Nop()
}

// MarkPath is <root>/avd/.mas_<i>.overlay.
func (s *Service) MarkPath(i int) string {
	return filepath.Join(s.Root.AvdHome(), "."+root.AvdName(i)+".overlay")
}

// ReadMark reads the overlay mark for instance i.
func (s *Service) ReadMark(i int) (Mark, bool) {
	var k Mark
	b, err := os.ReadFile(s.MarkPath(i))
	if err != nil || json.Unmarshal(b, &k) != nil {
		return Mark{}, false
	}
	return k, k.OverlayPID != 0
}

// ReadMarkStrict distinguishes absent from unreadable/corrupt marks.
func (s *Service) ReadMarkStrict(i int) (k Mark, found bool, err error) {
	b, err := os.ReadFile(s.MarkPath(i))
	if errors.Is(err, fs.ErrNotExist) {
		return Mark{}, false, nil
	}
	if err != nil {
		return Mark{}, false, err
	}
	if err := json.Unmarshal(b, &k); err != nil {
		return Mark{}, false, fmt.Errorf("遮罩标记读不懂: %w", err)
	}
	return k, true, nil
}

// WriteMark stores the mark; caller holds the mark lock.
func (s *Service) WriteMark(i int, k Mark) error {
	if s.MarkWrite != nil {
		return s.MarkWrite(i, k)
	}
	return s.DefaultWriteMark(i, k)
}

// DefaultWriteMark atomically replaces the mark file on disk.
func (s *Service) DefaultWriteMark(i int, k Mark) error {
	b, err := json.Marshal(k)
	if err == nil {
		err = s.WriteFileReplace(s.MarkPath(i), b, strconv.Itoa(os.Getpid()))
	}
	return err
}

// RemoveMark retries deleting the mark up to ~200 ms on Windows sharing errors.
func (s *Service) RemoveMark(i int) error {
	var err error
	for n := 0; n < 40; n++ {
		if err = os.Remove(s.MarkPath(i)); err == nil || errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		time.Sleep(5 * time.Millisecond)
	}
	s.log().Debugf("实例 %d 删不掉遮罩标记: %v", i, err)
	return err
}

// MarkLock takes the per-instance overlaymark file lock, waiting up to MarkLockWait.
func (s *Service) MarkLock(i int) (l *host.FileLock, ok bool) {
	path := s.LockPath(i, "overlaymark")
	deadline := time.Now().Add(MarkLockWait)
	for {
		l, free, err := host.TryLock(path)
		if err == nil && free {
			return l, true
		}
		if err != nil || !time.Now().Before(deadline) {
			return nil, false
		}
		time.Sleep(5 * time.Millisecond)
	}
}

var spawnOverlayOrphan = host.StartOrphan

// DefaultSpawn starts `<exe> __bootoverlay <root> <i> <start pid> <start created> <round>`, detached.
func (s *Service) DefaultSpawn(i int, round string) (host.Process, error) {
	exe, err := os.Executable()
	if err != nil {
		return host.Process{}, err
	}
	me, ok := host.FindProcess(uint32(os.Getpid()))
	if !ok {
		return host.Process{}, errors.New("读不出本进程的创建时间")
	}
	logPath := filepath.Join(s.Root.LogsDir(), LogName)
	if s.RotateLog != nil {
		s.RotateLog(logPath, LogMaxBytes)
	}
	return spawnOverlayOrphan(exe, []string{BootOverlayArg, s.Root.Dir, strconv.Itoa(i), strconv.FormatUint(uint64(me.PID), 10),
		strconv.FormatUint(me.Created, 10), round}, host.StartOptions{OutputPath: logPath})
}

// ---- calls to the other process's windows ------------------------------------------------------------------------------

var inflight sync.Map

// SetEnabledChecked runs ops.SetEnabled on w in a bounded goroutine after re-verifying window identity.
func SetEnabledChecked(ops Windows, w Win, on bool, d time.Duration) (ok, timedOut, skipped bool) {
	h := uintptr(w.H)
	if _, busy := inflight.LoadOrStore(h, struct{}{}); busy {
		return false, true, false
	}
	type result struct{ ok, skipped bool }
	res := make(chan result, 1)
	go func() {
		r := result{skipped: true}
		if w.stateOf(ops) == windowOurs {
			r = result{ok: ops.SetEnabled(h, on)}
		}
		// Before the answer goes out: a caller that has it may call again for the same window at once.
		inflight.Delete(h)
		res <- r
	}()
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case r := <-res:
		return r.ok, false, r.skipped
	case <-t.C:
		return false, true, false
	}
}

type windowState int

const (
	windowGone windowState = iota
	windowForeign
	windowOurs
)

func (w Win) stateOf(ops Windows) windowState {
	if w.QemuPID != 0 && !(host.Process{PID: w.QemuPID, Created: w.QemuCreated}).Alive() {
		return windowGone
	}
	pid, class := ops.Identity(uintptr(w.H))
	switch {
	case pid == 0:
		return windowGone
	case pid != w.QemuPID || class != w.Class:
		return windowForeign
	}
	return windowOurs
}

// RestoreWindows enables every window in ws that still belongs to its original process/class.
func RestoreWindows(ops Windows, ws []Win, d time.Duration) (left []Win, restored int) {
	var mu sync.Mutex
	var wg sync.WaitGroup
	for _, w := range ws {
		wg.Add(1)
		w := w
		go func() {
			defer wg.Done()
			ok, _, skipped := SetEnabledChecked(ops, w, true, d)
			mu.Lock()
			defer mu.Unlock()
			if ok {
				restored++
			} else if !skipped && w.stateOf(ops) == windowOurs {
				left = append(left, w)
			}
		}()
	}
	wg.Wait()
	return left, restored
}

var recoverWarned sync.Map

// RecoverMark restores disabled windows recorded in instance i's mark if the overlay process is gone.
func (s *Service) RecoverMark(i int, round string, ops Windows) (restored int, done bool) {
	if _, ok := s.ReadMark(i); !ok {
		return 0, true
	}
	l, ok := s.MarkLock(i)
	if !ok {
		return 0, false
	}
	defer l.Unlock()
	k, ok := s.ReadMark(i)
	if !ok || k.OverlayAlive() || (round != "" && k.Round != round) {
		return 0, true
	}
	var left []Win
	if ops != nil {
		left, restored = RestoreWindows(ops, k.Windows, EnableDeadline)
	}
	removeFailed := false
	switch {
	case len(left) == 0:
		removeFailed = s.RemoveMark(i) != nil
		recoverWarned.Delete(i)
	case len(left) != len(k.Windows):
		k.Windows = left
		if err := s.WriteMark(i, k); err != nil {
			s.log().Debugf("实例 %d 遮罩标记改不了: %v", i, err)
		}
		fallthrough
	default:
		if prev, _ := recoverWarned.Load(i); prev != len(left) {
			recoverWarned.Store(i, len(left))
			s.log().Warnf("实例 %d 有 %d 个模拟器窗口没应答，还没恢复成能操作，稍后再试", i, len(left))
		}
	}
	if restored > 0 {
		s.log().Infof("实例 %d 的遮罩没了（进程 %d），已把模拟器的 %d 个窗口恢复成能操作", i, k.OverlayPID, restored)
	}
	return restored, len(left) == 0 && !removeFailed
}

// Recover restores disabled emulator windows in the background within RecoverBudget.
func (s *Service) Recover(i int) bool {
	k, ok := s.ReadMark(i)
	if !ok || k.OverlayAlive() {
		return false
	}
	res := make(chan int, 1)
	go func() {
		n, _ := s.RecoverMark(i, "", OS)
		res <- n
	}()
	t := time.NewTimer(RecoverBudget)
	defer t.Stop()
	select {
	case n := <-res:
		return n > 0
	case <-t.C:
		s.log().Debugf("实例 %d 恢复遮罩禁用的窗口超过 %v 还没做完，放到后台继续", i, RecoverBudget)
		return false
	}
}

// ---- the keeper of the windows -----------------------------------------------------------------------------------------

// Keeper disables emulator windows while covered and restores them on release or close.
type Keeper struct {
	s        *Service
	i        int
	ops      Windows
	log      *logx.Logger
	round    string
	self     host.Process
	Guardian func(q host.Process) bool

	stopped atomic.Bool
	wake    chan struct{}
	closed  chan struct{}
	stepMu  sync.Mutex

	mu          sync.Mutex
	engine      host.Process
	owner       host.Process
	covered     []uintptr
	decided     bool
	released    bool
	held        map[uintptr]Win
	carried     []Win
	markPending bool
	warned      map[string]bool
	guardSeen   QemuID
	guardFor    QemuID
	firstWant   time.Time
	gaveUp      bool
	lastLeft    string
}

// NewKeeper creates and starts a background window keeper goroutine.
func NewKeeper(s *Service, i int, ops Windows, log *logx.Logger, round string, self host.Process,
	guardian func(q host.Process) bool) *Keeper {
	if log == nil {
		log = logx.Nop()
	}
	k := &Keeper{s: s, i: i, ops: ops, log: log, round: round, self: self, Guardian: guardian, wake: make(chan struct{}, 1),
		closed: make(chan struct{}), held: map[uintptr]Win{}, warned: map[string]bool{}}
	go k.loop()
	return k
}

func (k *Keeper) signal() {
	select {
	case k.wake <- struct{}{}:
	default:
	}
}

func (k *Keeper) warnOnce(key, format string, args ...any) {
	k.mu.Lock()
	seen := k.warned[key]
	k.warned[key] = true
	k.mu.Unlock()
	if !seen {
		k.log.Warnf(format, args...)
	}
}

func (k *Keeper) Track(owner host.Process, hs []uintptr) {
	k.mu.Lock()
	k.owner, k.covered = owner, slices.Clone(hs)
	k.mu.Unlock()
	k.signal()
}

func (k *Keeper) Engine(q host.Process) {
	k.mu.Lock()
	changed := k.engine.PID != q.PID || k.engine.Created != q.Created
	k.engine = q
	k.mu.Unlock()
	if changed {
		k.signal()
	}
}

func (k *Keeper) Decide() {
	k.mu.Lock()
	k.decided = true
	k.mu.Unlock()
	k.signal()
}

func (k *Keeper) Release() {
	k.mu.Lock()
	k.released = true
	k.mu.Unlock()
	k.signal()
}

func (k *Keeper) Stop() { k.stopped.Store(true) }

func (k *Keeper) mustNotDisable() bool {
	if k.stopped.Load() {
		return true
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.released
}

func (k *Keeper) Close(why string, d time.Duration) {
	k.stopped.Store(true)
	k.mu.Lock()
	k.released = true
	k.mu.Unlock()
	deadline := time.Now().Add(d)
	got := false
	for !got && time.Now().Before(deadline) {
		if got = k.stepMu.TryLock(); !got {
			time.Sleep(5 * time.Millisecond)
		}
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		k.restoreHeld(why)
	}()
	t := time.NewTimer(max(time.Until(deadline), 50*time.Millisecond))
	select {
	case <-done:
	case <-t.C:
		k.log.Warnf("实例 %d 遮罩收尾时有窗口没在 %v 内应答，留给恢复的后几层", k.i, d)
	}
	t.Stop()
	if got {
		k.stepMu.Unlock()
	}
	select {
	case <-k.closed:
	default:
		close(k.closed)
	}
}

func (k *Keeper) loop() {
	t := time.NewTicker(500 * time.Millisecond)
	defer t.Stop()
	for {
		select {
		case <-k.closed:
			return
		case <-k.wake:
		case <-t.C:
		}
		k.step()
	}
}

func (k *Keeper) heldList() []Win {
	k.mu.Lock()
	defer k.mu.Unlock()
	out := make([]Win, 0, len(k.held))
	for _, w := range k.held {
		out = append(out, w)
	}
	return out
}

func (k *Keeper) markList() []Win {
	out := k.heldList()
	k.mu.Lock()
	defer k.mu.Unlock()
	for _, w := range k.carried {
		if !slices.ContainsFunc(out, func(o Win) bool { return o.H == w.H }) {
			out = append(out, w)
		}
	}
	return out
}

func (k *Keeper) ownMark(cur Mark) bool {
	return cur.Round == k.round && cur.OverlayPID == k.self.PID && cur.OverlayCreated == k.self.Created
}

func (k *Keeper) writeMark(ws []Win) error {
	l, ok := k.s.MarkLock(k.i)
	if !ok {
		return errors.New("遮罩标记的锁拿不到")
	}
	defer l.Unlock()
	cur, found, err := k.s.ReadMarkStrict(k.i)
	if err != nil {
		return err
	}
	if found && !k.ownMark(cur) {
		k.mu.Lock()
		for _, w := range cur.Windows {
			if !slices.ContainsFunc(k.carried, func(o Win) bool { return o.H == w.H }) {
				k.carried = append(k.carried, w)
			}
		}
		k.mu.Unlock()
	}
	list := slices.Clone(ws)
	k.mu.Lock()
	q := k.engine
	for _, w := range k.carried {
		if !slices.ContainsFunc(list, func(o Win) bool { return o.H == w.H }) {
			list = append(list, w)
		}
	}
	k.mu.Unlock()
	return k.s.WriteMark(k.i, Mark{Round: k.round, OverlayPID: k.self.PID, OverlayCreated: k.self.Created,
		QemuPID: q.PID, QemuCreated: q.Created, Windows: list})
}

func (k *Keeper) finishMark() {
	l, ok := k.s.MarkLock(k.i)
	if !ok {
		k.mu.Lock()
		k.markPending = true
		k.mu.Unlock()
		return
	}
	defer l.Unlock()
	cur, exists := k.s.ReadMark(k.i)
	if !exists || !k.ownMark(cur) {
		return
	}
	left := k.markList()
	pending := false
	if len(left) == 0 {
		pending = k.s.RemoveMark(k.i) != nil
	} else if len(left) != len(cur.Windows) {
		cur.Windows = left
		if err := k.s.WriteMark(k.i, cur); err != nil {
			k.log.Debugf("实例 %d 遮罩标记改不了: %v", k.i, err)
			pending = true
		}
	}
	k.mu.Lock()
	k.markPending = pending
	k.mu.Unlock()
}

func (k *Keeper) restoreHeld(why string) {
	ws := k.markList()
	left, n := RestoreWindows(k.ops, ws, EnableDeadline)
	k.mu.Lock()
	held := map[uintptr]Win{}
	var carried []Win
	for _, w := range left {
		if _, ok := k.held[uintptr(w.H)]; ok {
			held[uintptr(w.H)] = w
		} else {
			carried = append(carried, w)
		}
	}
	k.held, k.carried = held, carried
	sig := ""
	for _, w := range left {
		sig += fmt.Sprintf("%d,", w.H)
	}
	changed := sig != k.lastLeft
	k.lastLeft = sig
	k.mu.Unlock()
	k.finishMark()
	if n > 0 {
		k.log.Infof("实例 %d 开机遮罩把 %d 个模拟器窗口恢复成能操作（%s）", k.i, n, why)
	}
	if len(left) > 0 && changed {
		k.log.Warnf("实例 %d 开机遮罩有 %d 个模拟器窗口没应答，没能恢复成能操作（标记留着，稍后再试）", k.i, len(left))
	}
}

func (k *Keeper) restoreCarried() {
	k.mu.Lock()
	ws := slices.Clone(k.carried)
	k.mu.Unlock()
	if len(ws) == 0 {
		return
	}
	left, n := RestoreWindows(k.ops, ws, EnableDeadline)
	k.mu.Lock()
	k.carried = left
	k.mu.Unlock()
	k.finishMark()
	if n > 0 {
		k.log.Infof("实例 %d 开机遮罩把上一个遮罩留下的 %d 个模拟器窗口恢复成能操作", k.i, n)
	}
}

func (k *Keeper) ready(eng, owner host.Process) bool {
	if k.self.PID == 0 || k.self.Created == 0 {
		k.warnOnce("self", "实例 %d 读不到遮罩进程自己的创建时间，不禁用模拟器窗口（遮罩照样挡住鼠标，键盘没挡）", k.i)
		return false
	}
	if eng.PID == 0 || eng.Created == 0 {
		if eng.PID != 0 {
			k.warnOnce("qemu", "实例 %d 读不到模拟器进程的创建时间，不禁用模拟器窗口（遮罩照样挡住鼠标，键盘没挡）", k.i)
		}
		return false
	}
	if owner.PID == 0 || owner.Created == 0 {
		if owner.PID != 0 {
			k.warnOnce("owner", "实例 %d 读不到窗口程序进程的创建时间，不禁用窗口（遮罩照样挡住鼠标，键盘没挡）", k.i)
		}
		return false
	}
	id := QemuID{PID: eng.PID, Created: eng.Created}
	k.mu.Lock()
	if k.guardSeen != id {
		k.guardSeen, k.guardFor, k.firstWant, k.gaveUp = id, QemuID{}, time.Time{}, false
	}
	gaveUp, ok := k.gaveUp, k.guardFor == id
	first := k.firstWant
	if first.IsZero() {
		k.firstWant = time.Now()
		first = k.firstWant
	}
	k.mu.Unlock()
	if gaveUp {
		return false
	}
	if ok || k.Guardian == nil {
		return true
	}
	if k.Guardian(eng) {
		k.mu.Lock()
		if k.guardSeen == id {
			k.guardFor = id
		}
		k.mu.Unlock()
		return true
	}
	if time.Since(first) > GuardianWait {
		k.mu.Lock()
		k.gaveUp = true
		k.mu.Unlock()
		k.warnOnce(fmt.Sprintf("guardian-%d-%d", eng.PID, eng.Created), "实例 %d 的开机守护 %v 内没就位，不禁用模拟器窗口（遮罩照样挡住鼠标，键盘没挡）", k.i, GuardianWait)
	}
	return false
}

func (k *Keeper) step() {
	k.stepMu.Lock()
	defer k.stepMu.Unlock()
	k.mu.Lock()
	released, decided, eng, owner, pending := k.released, k.decided, k.engine, k.owner, k.markPending
	covered := slices.Clone(k.covered)
	nCarried := len(k.carried)
	k.mu.Unlock()
	if released {
		if len(k.heldList()) > 0 || nCarried > 0 {
			k.restoreHeld("release")
		} else if pending {
			k.finishMark()
		}
		return
	}
	if k.stopped.Load() || !decided || !k.ready(eng, owner) {
		return
	}
	if nCarried > 0 {
		k.restoreCarried()
	}
	dropped := false
	for _, w := range k.heldList() {
		if k.mustNotDisable() {
			return
		}
		if !slices.Contains(covered, uintptr(w.H)) {
			ok, _, gone := SetEnabledChecked(k.ops, w, true, EnableDeadline)
			if ok || gone {
				k.mu.Lock()
				delete(k.held, uintptr(w.H))
				k.mu.Unlock()
				dropped = true
			}
			continue
		}
		if w.stateOf(k.ops) == windowOurs && !k.ops.Enabled(uintptr(w.H)) {
			continue
		}
		_, _, skipped := SetEnabledChecked(k.ops, w, false, EnableDeadline)
		if skipped {
			k.mu.Lock()
			delete(k.held, uintptr(w.H))
			k.mu.Unlock()
			dropped = true
		}
	}
	var fresh []Win
	k.mu.Lock()
	for _, h := range covered {
		if _, ok := k.held[h]; !ok {
			fresh = append(fresh, Win{H: uint64(h)})
		}
	}
	k.mu.Unlock()
	fresh = slices.DeleteFunc(fresh, func(w Win) bool {
		pid, class := k.ops.Identity(uintptr(w.H))
		return pid != owner.PID || class == "" || !k.ops.Enabled(uintptr(w.H))
	})
	for n := range fresh {
		_, class := k.ops.Identity(uintptr(fresh[n].H))
		fresh[n].QemuPID, fresh[n].QemuCreated, fresh[n].Class = owner.PID, owner.Created, class
	}
	if len(fresh) == 0 {
		if dropped {
			k.finishMark()
		}
		return
	}
	if k.mustNotDisable() {
		return
	}
	all := append(k.heldList(), fresh...)
	if err := k.writeMark(all); err != nil {
		k.warnOnce("mark", "实例 %d 记不下遮罩禁用的窗口（%v）：这次不禁用模拟器窗口（遮罩照样挡住鼠标，键盘没挡）", k.i, err)
		return
	}
	k.mu.Lock()
	for _, w := range fresh {
		k.held[uintptr(w.H)] = w
	}
	k.mu.Unlock()
	k.restoreCarried()
	failed := false
	for _, w := range fresh {
		if k.mustNotDisable() {
			return
		}
		ok, timedOut, skipped := SetEnabledChecked(k.ops, w, false, EnableDeadline)
		switch {
		case timedOut:
			k.log.Warnf("实例 %d 的模拟器窗口 %#x 没在 %v 内应答（EnableWindow），按已禁用对待，会照常恢复", k.i, w.H, EnableDeadline)
		case skipped || !ok:
			k.mu.Lock()
			delete(k.held, uintptr(w.H))
			k.mu.Unlock()
			failed = true
		}
	}
	if failed {
		k.finishMark()
	}
}

// ---- starting it ---------------------------------------------------------------------------------------------------------

// NewRound generates a fresh random round token.
func NewRound() string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return strconv.FormatInt(time.Now().UnixNano(), 36)
	}
	return hex.EncodeToString(b[:])
}

// Handle is the start's side of its spawned overlay process (layer 2 recovery guard).
type Handle struct {
	s     *Service
	i     int
	round string
	proc  host.Process
	stop  chan struct{}
}

// Start spawns the detached overlay process for instance i + round and attaches its exit guard.
func (s *Service) Start(i int, round string) *Handle {
	if OS == nil {
		return nil
	}
	spawn := s.Spawn
	if spawn == nil {
		spawn = s.DefaultSpawn
	}
	p, err := spawn(i, round)
	if err != nil {
		s.log().Warnf("实例 %d 开机画面没起来（开机照常进行，只是没有遮罩）: %v", i, err)
		return nil
	}
	h := &Handle{s: s, i: i, round: round, proc: p, stop: make(chan struct{})}
	exited := make(chan struct{})
	go func() {
		p.Wait(6 * time.Hour)
		close(exited)
	}()
	go func() {
		select {
		case <-h.stop:
			return
		case <-exited:
		}
		for {
			if _, done := s.RecoverMark(i, round, OS); done {
				return
			}
			select {
			case <-h.stop:
				return
			case <-time.After(GuardRetry):
			}
		}
	}()
	return h
}

// Proc returns the spawned overlay process.
func (h *Handle) Proc() host.Process { return h.proc }

// Confirm waits up to d for the overlay to release windows, killing and recovering if it stalls.
func (h *Handle) Confirm(d time.Duration) {
	if h == nil {
		return
	}
	deadline := time.Now().Add(d)
	for {
		if !h.proc.Alive() {
			h.s.RecoverMark(h.i, h.round, OS)
			return
		}
		if k, ok := h.s.ReadMark(h.i); !ok || k.Round != h.round {
			return
		}
		if !time.Now().Before(deadline) {
			h.s.log().Warnf("实例 %d 的开机遮罩在 %v 内没放开模拟器窗口，结束它并恢复窗口", h.i, d)
			h.proc.Kill()
			h.proc.Wait(time.Second)
			h.s.RecoverMark(h.i, h.round, OS)
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// Release stops the guard goroutine.
func (h *Handle) Release() {
	if h != nil {
		select {
		case <-h.stop:
		default:
			close(h.stop)
		}
	}
}

// ---- what to show and when to end -----------------------------------------------------------------------------------

// In is one poll observation fed into Machine.Next.
type In struct {
	Now          time.Time
	QemuFound    bool
	Tracked      bool
	Answered     bool
	Booted       bool
	StartHeld    bool
	WatchAlive   bool
	Setup        contract.BootSetupState
	BridgeBoot   *contract.BridgeBootState
	Progress     int
	ProgressStep string
}

// Out is the state machine decision for one poll tick.
type Out struct {
	Exit       bool
	Reason     string
	Release    bool
	Note       string
	Percent    float64
	Stage      string
	Decided    bool
	Done       bool
	Restarting bool
}

// Machine decides overlay lifecycle transitions look after look. Not safe for concurrent use.
type Machine struct {
	started      time.Time
	qemuSeen     bool
	qemuMissing  time.Time
	noStart      time.Time
	releasedAt   time.Time
	releasedStep string
	doneAt       time.Time
	trackedSeen  bool
	lastStage    string
}

// NewMachine constructs a Machine anchored at now.
func NewMachine(now time.Time) *Machine { return &Machine{started: now} }

// Next computes the next overlay decision for observation in.
func (om *Machine) Next(in In) Out {
	out := Out{Stage: "launch", Decided: true}
	done := !om.doneAt.IsZero()
	restarting := in.BridgeBoot != nil && in.BridgeBoot.Restarting
	switch {
	case !in.WatchAlive && !done:
		return Out{Exit: true, Reason: "watch-gone"}
	case in.QemuFound:
		om.qemuSeen, om.qemuMissing = true, time.Time{}
	case restarting:
		om.qemuMissing = time.Time{}
	case om.qemuSeen:
		if om.qemuMissing.IsZero() {
			om.qemuMissing = in.Now
		}
		if in.Now.Sub(om.qemuMissing) >= QemuGrace {
			return Out{Exit: true, Reason: "qemu-gone"}
		}
	case in.Now.Sub(om.started) >= StartLimit:
		return Out{Exit: true, Reason: "qemu-never"}
	}
	if in.StartHeld || in.BridgeBoot != nil || done {
		om.noStart = time.Time{}
	} else {
		if om.noStart.IsZero() {
			om.noStart = in.Now
		}
		if in.Now.Sub(om.noStart) >= NoStartGrace {
			return Out{Exit: true, Reason: "start-gone"}
		}
	}
	if in.Tracked {
		om.trackedSeen = true
	}
	if !om.trackedSeen {
		if in.Now.Sub(om.started) >= TrackGrace {
			return Out{Exit: true, Reason: "untracked"}
		}
		return Out{Stage: "launch", Percent: -1}
	}
	if !om.doneAt.IsZero() {
		out.Release, out.Done, out.Percent, out.Stage = true, true, 1, "ready"
		if el := in.Now.Sub(om.doneAt); el >= DoneCap {
			out.Exit, out.Reason = true, "done-cap"
		} else if el >= DoneShow {
			out.Exit, out.Reason = true, "ready"
		}
		return out
	}
	if !om.releasedAt.IsZero() {
		out.Release, out.Note, out.Percent, out.Stage = true, om.releasedStep, 1, "sdcard"
		if in.Now.Sub(om.releasedAt) >= CapNote {
			out.Exit, out.Reason = true, "cap"
		}
		return out
	}
	if task := in.BridgeBoot; task != nil && in.Now.Sub(om.started) < 2*HardCap()+BridgeScriptTimeout() &&
		(restarting || task.SetUp || task.Step == "bridge" || !CapPassed(in, om.started)) {
		out.Percent, out.Restarting = float64(task.Done)/contract.ProgressTotal, restarting
		if restarting || task.Step == "bridge" {
			out.Stage = task.Step
		} else {
			out.Stage = BridgeTaskStage(in)
		}
		om.lastStage = out.Stage
		return out
	}
	switch {
	case in.Booted && in.Setup.Ready && in.Setup.Unfinished != "":
		om.releasedAt, om.releasedStep = in.Now, in.Setup.Unfinished
		out.Release, out.Note, out.Percent, out.Stage = true, in.Setup.Unfinished, 1, in.Setup.Unfinished
	case !(in.Booted && in.Setup.Ready) && in.Now.Sub(om.started) >= HardCap():
		step := contract.OrText(om.lastStage, contract.ReadyStepBoot)
		om.releasedAt, om.releasedStep = in.Now, step
		out.Release, out.Note, out.Percent, out.Stage = true, step, 1, step
	case in.Booted && in.Setup.Ready:
		om.doneAt = in.Now
		return Out{Release: true, Done: true, Percent: 1, Stage: "ready", Decided: true}
	case in.Booted && in.Setup.Step != "" && in.Setup.Step != contract.ReadyStepBoot:
		out.Percent, out.Stage = float64(min(max(in.Setup.Progress, 0), 100))/100, in.Setup.Step
	case in.Booted:
		out.Percent, out.Stage = -1, contract.ReadyStepBoot
	case in.Answered || in.ProgressStep == contract.ReadyStepBoot:
		out.Percent, out.Stage = -1, "android"
	default:
		out.Percent, out.Stage = -1, "launch"
	}
	if in.Progress > 0 && !out.Release {
		out.Percent = StartBarFraction(in.Progress)
	}
	om.lastStage = out.Stage
	return out
}

// StartBarFraction maps a per-mille start bar value into [0, 1) before ready.
func StartBarFraction(done int) float64 {
	return float64(min(max(done, 0), contract.ProgressTotal-1)) / contract.ProgressTotal
}

// CapPassed reports whether either the setup cap or the overlay hard cap has elapsed.
func CapPassed(in In, started time.Time) bool {
	ready := in.Booted && in.Setup.Ready
	return ready && in.Setup.Unfinished != "" || !ready && in.Now.Sub(started) >= HardCap()
}

// BridgeTaskStage selects the stage shown during a bridge task's first boot.
func BridgeTaskStage(in In) string {
	switch {
	case in.Booted && !in.Setup.Ready && in.Setup.Step != "":
		return in.Setup.Step
	case in.Booted:
		return contract.ReadyStepBoot
	case in.Answered || in.BridgeBoot != nil && in.BridgeBoot.Step == contract.ReadyStepBoot:
		return "android"
	}
	return "launch"
}

// Title is the translated cover headline for a boot stage.
func Title(stage string) string {
	var s string
	switch stage {
	case "launch":
		s = "正在启动模拟器…"
	case "android":
		s = "正在等安卓开机…"
	case "vulkan_fix":
		s = "正在挂上客体库补丁…"
	case "ime":
		s = "正在设置输入法…"
	case "first_boot":
		s = "正在做首次初始化…"
	case "bridge":
		s = "正在更新执行桥…"
	case "bridge-restart":
		s = "正在为执行桥重新开机…"
	case contract.ReadyStepSDCard:
		s = "正在等存储就绪…"
	case contract.ReadyStepBoot:
		s = "正在收尾…"
	case "ready":
		s = "准备好了"
	default:
		s = "正在做开机后调优…"
	}
	return i18n.T(s)
}

// Note is the translated cap-expiry notice naming step.
func Note(step string) string {
	return i18n.T(fmt.Sprintf("「%s」还没做完，先放你进去，它会接着做", contract.ReadyStepText(step)))
}
