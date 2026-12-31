package watch

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"modavd/internal/adb"
	"modavd/internal/emu/contract"
	"modavd/internal/emu/hostsched"
	emuoverlay "modavd/internal/emu/overlay"
	"modavd/internal/engine"
	"modavd/internal/errs"
	"modavd/internal/host"
	"modavd/internal/hostmem"
	"modavd/internal/logx"
	"modavd/internal/root"
)

// BootWatchArg is the hidden subcommand both executables route to RunBootWatch.
const BootWatchArg = "__bootwatch"

// OverlayOnlyArg is the watch of a new engine instance: it gives the windows back after a lost boot screen, runs the smart
// memory option and records what the computer was doing (watchComputer). No guest or ADB monitoring.
const OverlayOnlyArg = "--overlay-only"

// Interval controls how often the boot watch checks guest boot_id; tests replace it.
var Interval = 5 * time.Second

const (
	LogName          = "modavd-bootwatch.log"
	LogMax           = 4 << 20
	GuestBootTimeout = 5 * time.Second
	ReregisterAfter  = 30 * time.Second
	GuestBootScript  = "getprop sys.boot_completed; cat /proc/sys/kernel/random/boot_id"

	MemorySampleInterval = time.Minute
	MemoryInterval       = 10 * time.Minute
	MemoryChange         = 256 << 20
)

// GuestBoot wraps guest boot_id probing with optional test override.
func (s *Service) GuestBoot(ctx context.Context, i int, reregister bool) (booted bool, bootID string, missing bool) {
	if s.GuestBootRead != nil {
		return s.GuestBootRead(i, reregister)
	}
	serial := s.Root.Ports().Serial(i)
	var res adb.Result
	if reregister {
		res = s.ADB.Shell(ctx, serial, GuestBootScript, GuestBootTimeout)
	} else {
		// Passive probes must not re-register a missing device.
		res = s.ADB.Run(ctx, adb.RunOptions{Serial: serial, Timeout: GuestBootTimeout}, "shell", GuestBootScript)
	}
	booted, bootID = ParseGuestBoot(res.Out)
	return booted, bootID, res.Code != 0 && adb.DeviceMissing(serial, res.Out)
}

// ParseGuestBoot parses GuestBootScript output into (booted, bootID).
func ParseGuestBoot(out string) (booted bool, bootID string) {
	lines := contract.OutputLines(out)
	for k, line := range lines {
		line = strings.TrimSpace(line)
		if k == 0 && line == "1" {
			booted = true
		}
		if bootID == "" && contract.IsBootID(line) {
			bootID = strings.ToLower(line)
		}
	}
	return booted, bootID
}

// BootRecordPath is <avd>/.mas_<i>.boot.
func (s *Service) BootRecordPath(i int) string {
	return filepath.Join(s.Root.AvdHome(), "."+root.AvdName(i)+".boot")
}

// ReadBootRecord reads .mas_<i>.boot for instance i.
func (s *Service) ReadBootRecord(i int) (contract.BootRecord, bool) {
	var r contract.BootRecord
	b, err := os.ReadFile(s.BootRecordPath(i))
	if err != nil || json.Unmarshal(b, &r) != nil {
		return contract.BootRecord{}, false
	}
	return r, r.QemuPID != 0
}

// WriteBootRecord atomically replaces .mas_<i>.boot.
func (s *Service) WriteBootRecord(i int, r contract.BootRecord) {
	b, err := json.Marshal(r)
	if err == nil {
		err = contract.WriteFileReplace(s.BootRecordPath(i), b, strconv.Itoa(os.Getpid()))
	}
	if err != nil {
		s.log().Warnf("实例 %d 记不下这次开机的客体 boot_id（%v）：客体自己重启后不会自动补做开机调优", i, err)
	}
}

// RemoveBootRecord removes .mas_<i>.boot on delete; best effort.
func (s *Service) RemoveBootRecord(i int) {
	if err := os.Remove(s.BootRecordPath(i)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		s.log().Debugf("实例 %d 删不掉开机记录: %v", i, err)
	}
}

// ShortBootID returns the first segment of a boot_id UUID for logging.
func ShortBootID(id string) string {
	if k := strings.IndexByte(id, '-'); k > 0 {
		return id[:k]
	}
	return contract.OrText(id, "?")
}

// Argv builds the command line for launching the detached boot watch helper; tests replace it.
var Argv = func(rootDir string, i int, q host.Process) ([]string, error) {
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	return []string{exe, BootWatchArg, rootDir, strconv.Itoa(i), strconv.FormatUint(uint64(q.PID), 10),
		strconv.FormatUint(q.Created, 10)}, nil
}

// StartBootWatch spawns the detached boot watch for qemu q unless one already holds the watch lock.
func (s *Service) StartBootWatch(i int, q host.Process, kind engine.Kind) {
	// The detached helper reopens a portable root by path. It cannot
	// authenticate or retain a native workspace's leased program binding.
	if s.Root.WorkspaceID() != "" || s.lockHeld(i, "watch") {
		return
	}
	overlayOnly := kind.Runtime().Setup == engine.SetupModules
	argv, err := Argv(s.Root.Dir, i, q)
	if err == nil {
		if overlayOnly {
			argv = append(argv, OverlayOnlyArg)
		}
		logPath := filepath.Join(s.Root.LogsDir(), LogName)
		contract.RotateLog(logPath, LogMax)
		var p host.Process
		if p, err = s.SpawnBootProcess(argv[0], argv[1:], host.StartOptions{OutputPath: logPath}); err == nil {
			s.log().Debugf("实例 %d 开机守护已起（pid %d，日志 %s）", i, p.PID, logPath)
			return
		}
	}
	if overlayOnly {
		s.log().Warnf("实例 %d 开机守护没起来（开机遮罩不会禁用窗口，也不记录电脑的 CPU 和内存占用）: %v", i, err)
		return
	}
	s.log().Warnf("实例 %d 开机守护没起来（客体自己重启后不会自动补做开机调优，要再 start 一次）: %v", i, err)
}

// RunBootWatch runs the detached boot watch helper process.
func RunBootWatch(args []string, w io.Writer, newSvc func(*root.Root, *logx.Logger) *Service) int {
	log := logx.NewFields(logx.JSONFieldSink(w, logx.Info))
	overlayOnly := len(args) == 5 && args[4] == OverlayOnlyArg
	if len(args) != 4 && !overlayOnly {
		log.Errorf("开机守护的参数不对: %q", args)
		return 2
	}
	i, err1 := strconv.Atoi(args[1])
	pid, err2 := strconv.ParseUint(args[2], 10, 32)
	created, err3 := strconv.ParseUint(args[3], 10, 64)
	if err := errors.Join(err1, err2, err3); err != nil || !root.ValidIndex(i) || pid == 0 || created == 0 {
		log.Errorf("开机守护的参数不对: %q", args)
		return 2
	}
	r, err := root.New(args[0])
	if err != nil {
		log.Errorf("开机守护找不到根目录 %s: %v", args[0], err)
		return errs.ExitCode(err)
	}
	s := newSvc(r, log)
	q := host.Process{PID: uint32(pid), Created: created}

	l, free, err := host.TryLock(s.LockPath(i, "watch"))
	if err != nil {
		log.Errorf("实例 %d 开机守护的锁文件打不开: %v", i, err)
		return 1
	}
	if !free {
		return 0
	}
	defer l.Unlock()
	if !q.Alive() {
		return 0
	}
	if me, ok := host.FindProcess(uint32(os.Getpid())); ok {
		s.WriteWatchInfo(i, WatchInfo{QemuPID: q.PID, QemuCreated: q.Created, WatchPID: me.PID, WatchCreated: me.Created})
		defer s.RemoveWatchInfo(i, me)
	}
	watch := &BootWatch{S: s, I: i, Q: q}
	ctx, cancel := context.WithCancel(context.Background())
	linuxNext := engine.Next.Runtime().Process == engine.LinuxNextProcess
	if linuxNext {
		// QEMU can outlive a stopped helper. Release owned thread masks
		// before handing back the instance lock.
		var stop context.CancelFunc
		ctx, stop = signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
		defer stop()
	}
	var ccd sync.WaitGroup
	defer ccd.Wait()
	defer cancel()
	go func() {
		host.WaitProcessExit(ctx, q, time.Second)
		cancel()
	}()
	// Windows Next uses the overlay-only watcher. Linux Next runs the
	// regular guest watcher. In both cases keep the lock through rollback.
	if overlayOnly || linuxNext {
		ccd.Go(func() { hostsched.WatchCCD(ctx, r, i, q, log) })
	}
	if overlayOnly {
		watch.NoWindow = true
		waitComputer := watch.watchComputer(ctx)
		smartDone := make(chan struct{})
		go func() {
			defer close(smartDone)
			if s.WatchSmartMemory != nil {
				s.WatchSmartMemory(ctx, i, q)
			}
		}()
		watch.WatchOverlayMarks(ctx, emuoverlay.WatchRecoverEvery)
		cancel()
		<-smartDone
		waitComputer()
		return 0
	}
	if exe, err := os.Executable(); err == nil {
		host.SetOrphanHelper(exe)
	}
	log.Infof("实例 %d 开机守护已起（qemu pid %d）：客体自己重启后补做开机后调优", i, q.PID)
	waitComputer := watch.watchComputer(ctx)
	shareDone := make(chan struct{})
	go func() {
		defer close(shareDone)
		ticker := time.NewTicker(ShareInterval)
		defer ticker.Stop()
		watch.ShareDefaultAdb(ctx, ticker.C)
	}()
	scriptDone := make(chan struct{})
	go func() {
		defer close(scriptDone)
		ticker := time.NewTicker(Interval)
		defer ticker.Stop()
		watch.WatchScriptServer(ctx, ticker.C)
	}()
	overlayDone := make(chan struct{})
	go func() {
		defer close(overlayDone)
		watch.WatchOverlayMarks(ctx, emuoverlay.WatchRecoverEvery)
	}()
	for !q.Wait(Interval) {
		if ctx.Err() != nil {
			break
		}
		watch.Tick(ctx, time.Now())
	}
	cancel()
	<-shareDone
	<-scriptDone
	<-overlayDone
	waitComputer()
	if s.Wait != nil {
		s.Wait(10 * time.Second)
	}
	if !linuxNext || !q.Alive() {
		log.Infof("实例 %d 的模拟器（qemu pid %d）已退出，开机守护结束", i, q.PID)
	}
	return 0
}

// watchComputer records what the computer was doing while the emulator ran, until ctx ends: the host samples (WatchHost)
// and a line a minute with the memory and the busiest programs (recordMemory); Windows only, both of them. wait returns
// when they have written their last record.
func (w *BootWatch) watchComputer(ctx context.Context) (wait func()) {
	w.Probe = &HostProbe{}
	var running sync.WaitGroup
	running.Go(func() { w.WatchHost(ctx) })
	running.Go(func() { w.recordMemory(ctx) })
	return running.Wait
}

// BootWatch holds the runtime state of one boot watch helper for instance I and qemu Q.
type BootWatch struct {
	S            *Service
	I            int
	Q            host.Process
	missingSince time.Time
	serverPID    uint32
	scriptSeen   bool
	Memory       MemoryState
	shareFailing bool
	Probe        PressureProbe
	NoWindow     bool // the emulator's window belongs to another program: its state is not recorded
}

// MemorySample holds one sampled process memory reading.
type MemorySample struct {
	At time.Time
	PM host.ProcessMemory
}

// MemoryState tracks memory sampling state and lifetime maxima.
type MemoryState struct {
	Last, Logged             *MemorySample
	Samples, Failures        uint64
	MaxCommit, MaxWorkingSet uint64
	ReadErr                  error
	Pressure                 PressureState
}

// ProcessMemory and SystemMemory read OS memory counters; tests replace them.
var (
	ProcessMemory = host.GetProcessMemory
	SystemMemory  = host.GetSystemMemory
)

// WatchMemory samples process memory on ticks until ctx is canceled.
func (w *BootWatch) WatchMemory(ctx context.Context, ticks <-chan time.Time) {
	for {
		select {
		case <-ctx.Done():
			w.LogMemorySummary()
			return
		case <-ticks:
			if ctx.Err() == nil {
				w.LogMemory(time.Now())
			}
		}
	}
}

// LogMemory samples once and logs according to delta/interval/pressure policy.
func (w *BootWatch) LogMemory(now time.Time) {
	m := &w.Memory
	pm, err := ProcessMemory(w.Q)
	if err != nil {
		m.Failures++
		if m.ReadErr == nil {
			w.S.log().Warnf("实例 %d 模拟器内存采样失败（qemu pid %d）：%v；一分钟后重试", w.I, w.Q.PID, err)
		}
		m.ReadErr = err
		return
	}
	recovered := m.ReadErr != nil
	m.ReadErr = nil
	m.Last = &MemorySample{At: now, PM: pm}
	m.Samples++
	m.MaxCommit = max(m.MaxCommit, pm.Commit)
	m.MaxWorkingSet = max(m.MaxWorkingSet, pm.WorkingSet)
	write := m.Logged == nil || recovered || now.Sub(m.Logged.At) >= MemoryInterval ||
		max(pm.Commit, m.Logged.PM.Commit)-min(pm.Commit, m.Logged.PM.Commit) > MemoryChange
	var sys *host.SystemMemory
	readSystem := func() {
		if sm, err := SystemMemory(); err == nil {
			sys = &sm
		}
	}
	var sample hostmem.Sample
	var extra string
	if w.Probe != nil {
		readSystem()
		sample, extra = w.PressureSample(now, pm, sys)
		tight := sample.System.Tight()
		write = write || w.Dense(now) || tight != m.Pressure.tight || sample.TopCPU != nil
		m.Pressure.tight = tight
	}
	if !write {
		return
	}
	if w.Probe == nil {
		readSystem()
	}
	m.Logged = m.Last
	const mb = 1 << 20
	msg := fmt.Sprintf("实例 %d 模拟器内存（qemu pid %d）：提交 %d MB（OS 提交峰值 %d MB），工作集 %d MB", w.I, w.Q.PID,
		pm.Commit/mb, pm.PeakCommit/mb, pm.WorkingSet/mb)
	if sys != nil {
		msg += fmt.Sprintf("；电脑：物理内存可用 %d / %d MB，提交 %d / %d MB", sys.AvailPhys/mb, sys.TotalPhys/mb,
			sys.Committed/mb, sys.CommitLimit/mb)
	}
	if extra != "" {
		msg += "；" + extra
	}
	if recovered {
		msg += "；内存采样已恢复"
	}
	if w.Probe == nil {
		w.S.log().Infof("%s", msg)
		return
	}
	w.S.log().LogFields(logx.Info, msg, logx.Fields{hostmem.Field: sample})
}

// LogMemorySummary logs the exit memory summary line.
func (w *BootWatch) LogMemorySummary() {
	m := &w.Memory
	msg := fmt.Sprintf("实例 %d 模拟器内存退出汇总（qemu pid %d）：成功采样 %d 次，读取失败 %d 次", w.I, w.Q.PID,
		m.Samples, m.Failures)
	if m.Last == nil {
		msg += "；没有成功样本"
	} else {
		const mb = 1 << 20
		pm := m.Last.PM
		msg += fmt.Sprintf("；最后成功采样 %s：提交 %d MB，OS 提交峰值 %d MB，工作集 %d MB；采样最大提交 %d MB，工作集 %d MB",
			m.Last.At.Format(time.RFC3339), pm.Commit/mb, pm.PeakCommit/mb, pm.WorkingSet/mb,
			m.MaxCommit/mb, m.MaxWorkingSet/mb)
	}
	if m.ReadErr != nil {
		msg += fmt.Sprintf("；最近读取失败：%v", m.ReadErr)
	}
	w.S.log().Infof("%s；精确退出峰值未知", msg)
}

// WatchInfo is the content of .mas_<i>.watchinfo.
type WatchInfo struct {
	QemuPID      uint32 `json:"qemu_pid"`
	QemuCreated  uint64 `json:"qemu_created"`
	WatchPID     uint32 `json:"watch_pid"`
	WatchCreated uint64 `json:"watch_created"`
}

// WatchInfoPath is <avd>/.mas_<i>.watchinfo.
func (s *Service) WatchInfoPath(i int) string {
	return filepath.Join(s.Root.AvdHome(), "."+root.AvdName(i)+".watchinfo")
}

// WriteWatchInfo publishes the watcher's own identity.
func (s *Service) WriteWatchInfo(i int, w WatchInfo) {
	b, err := json.Marshal(w)
	if err == nil {
		err = contract.WriteFileReplace(s.WatchInfoPath(i), b, strconv.Itoa(os.Getpid()))
	}
	if err != nil {
		s.log().Warnf("实例 %d 开机守护记不下自己是谁（%v）：开机遮罩会因此不禁用模拟器窗口", i, err)
	}
}

// RemoveWatchInfo removes .mas_<i>.watchinfo if it names process me.
func (s *Service) RemoveWatchInfo(i int, me host.Process) {
	if w, ok := s.ReadWatchInfo(i); ok && w.WatchPID == me.PID && w.WatchCreated == me.Created {
		os.Remove(s.WatchInfoPath(i))
	}
}

// ReadWatchInfo reads .mas_<i>.watchinfo.
func (s *Service) ReadWatchInfo(i int) (WatchInfo, bool) {
	var w WatchInfo
	b, err := os.ReadFile(s.WatchInfoPath(i))
	if err != nil || json.Unmarshal(b, &w) != nil {
		return WatchInfo{}, false
	}
	return w, w.WatchPID != 0 && w.WatchCreated != 0 && w.QemuPID != 0 && w.QemuCreated != 0
}

// WatchRunningFor reports whether the watch helper for exact qemu process q is alive and holds the watch lock.
func (s *Service) WatchRunningFor(i int, q host.Process) bool {
	w, ok := s.ReadWatchInfo(i)
	return ok && w.QemuPID == q.PID && w.QemuCreated == q.Created &&
		(host.Process{PID: w.WatchPID, Created: w.WatchCreated}).Alive() && s.lockHeld(i, "watch")
}

// WatchOverlayMarks periodically recovers orphaned disabled emulator windows left by a dead boot overlay.
func (w *BootWatch) WatchOverlayMarks(ctx context.Context, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		if k, ok := w.S.ReadOverlayMark(w.I); ok && k.QemuPID == w.Q.PID && k.QemuCreated == w.Q.Created {
			w.S.RecoverOverlay(w.I)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// ShareInterval controls default-adb-server sharing cadence.
var ShareInterval = 30 * time.Second

// ShareDefaultAdbServer registers an instance with the default adb server; tests replace it.
var ShareDefaultAdbServer = adb.ShareWithDefaultServer

// ShareDefaultAdb periodically shares the instance with the default adb server (5037).
func (w *BootWatch) ShareDefaultAdb(ctx context.Context, ticks <-chan time.Time) {
	for {
		if ctx.Err() != nil {
			return
		}
		w.ShareDefaultAdbOnce(ctx)
		select {
		case <-ctx.Done():
			return
		case <-ticks:
		}
	}
}

// ShareDefaultAdbOnce runs one share attempt against the default adb server.
func (w *BootWatch) ShareDefaultAdbOnce(ctx context.Context) bool {
	s, i := w.S, w.I
	rec, ok := s.ReadBootRecord(i)
	if !ok || !rec.Names(w.Q) || s.stopping(i) || !s.Root.ShareDefaultAdbServer() {
		return false
	}
	console := s.Root.Ports().Console(i)
	registered, err := ShareDefaultAdbServer(ctx, console)
	switch {
	case err != nil:
		if !w.shareFailing && ctx.Err() == nil {
			s.log().Warnf("实例 %d 没能登记到默认的 adb server（端口 %d），别的工具里可能看不到它: %v", i,
				adb.DefaultServerPort, err)
		}
		w.shareFailing = true
	case registered:
		s.log().Infof("实例 %d 已登记到默认的 adb server（端口 %d），那边是 emulator-%d", i, adb.DefaultServerPort, console)
		w.shareFailing = false
	default:
		w.shareFailing = false
	}
	return true
}

// ServerRestarted tracks private adb server restarts across ticks.
func (w *BootWatch) ServerRestarted(startsBefore uint64) bool {
	starts, pid := w.S.serverIdentity()
	restarted := starts != startsBefore || (w.serverPID != 0 && pid != 0 && pid != w.serverPID)
	if pid != 0 {
		w.serverPID = pid
	}
	return restarted
}

// WatchScriptServer monitors the script-dedicated adb server and revives it if killed externally.
func (w *BootWatch) WatchScriptServer(ctx context.Context, ticks <-chan time.Time) {
	for {
		if ctx.Err() != nil {
			return
		}
		w.ScriptServerOnce(ctx)
		select {
		case <-ctx.Done():
			return
		case <-ticks:
		}
	}
}

// ScriptServerOnce runs one check of the script-dedicated adb server.
func (w *BootWatch) ScriptServerOnce(ctx context.Context) {
	s, i := w.S, w.I
	rec, ok := s.ReadBootRecord(i)
	if !ok || !rec.Names(w.Q) || s.stopping(i) {
		return
	}
	up, err := s.scriptServerUp()
	if err != nil {
		return
	}
	seen := w.scriptSeen
	w.scriptSeen = up
	if up || !seen {
		return
	}
	port := s.Root.ScriptAdbServerPort()
	s.log().Warnf("实例 %d：脚本专用 adb server（端口 %d）刚才还在，现在没了（可能被别的程序结束），重新起来", i, port)
	if up, err := s.ensureScriptServer(ctx); err != nil || !up {
		s.log().Warnf("实例 %d：脚本专用 adb server（端口 %d）没能重新起来: %s", i, port, contract.OrText(errText(err), "没监听上"))
		return
	}
	w.scriptSeen = true
	console := s.Root.Ports().Console(i)
	if registered, err := s.shareScriptServer(ctx, console); err != nil {
		s.log().Warnf("实例 %d：没能登记到重新起来的脚本专用 adb server（端口 %d）: %v", i, port, err)
	} else if registered {
		s.log().Infof("实例 %d 已登记到重新起来的脚本专用 adb server（端口 %d），那边是 emulator-%d", i, port, console)
	}
}

// Tick runs one boot_id / adb-server check for qemu Q of instance I.
func (w *BootWatch) Tick(ctx context.Context, now time.Time) {
	s, i, q := w.S, w.I, w.Q
	if s.stopping(i) || s.lockHeld(i, "start") {
		return
	}
	rec, ok := s.ReadBootRecord(i)
	if !ok || !rec.Names(q) {
		return
	}
	reregister := !w.missingSince.IsZero() && now.Sub(w.missingSince) >= ReregisterAfter
	startsBefore, _ := s.serverIdentity()
	booted, bootID, missing := s.GuestBoot(ctx, i, reregister)
	if w.ServerRestarted(startsBefore) && missing && !reregister {
		s.log().Infof("实例 %d：私有 adb server 刚重启过，不认识这台实例，马上替它重新登记", i)
		reregister = true
		booted, bootID, missing = s.GuestBoot(ctx, i, true)
	}
	switch {
	case !missing:
		w.missingSince = time.Time{}
	case reregister || w.missingSince.IsZero():
		w.missingSince = now
	}
	if !booted || !rec.GuestRebooted(q, bootID) {
		return
	}
	s.log().Infof("实例 %d 的客体自己重启过（模拟器 pid %d 没变，boot_id %s → %s），补做开机后调优", i, q.PID,
		ShortBootID(rec.BootID), ShortBootID(bootID))
	totalSeconds, warnings, err := s.StartForWatch(ctx, i, q)
	switch {
	case errs.CodeOf(err) == errs.Busy:
		s.log().Infof("实例 %d 正在开机或关机，开机后调优等它做完再看", i)
	case err != nil:
		s.log().Warnf("实例 %d 补做开机后调优没做完: %v", i, err)
	default:
		s.log().Infof("实例 %d 客体重启后的开机后调优已补做（%.1f 秒，%d 条警告）", i, totalSeconds, warnings)
	}
}

// WatchStartLock acquires the start lock non-blockingly for a watch-triggered setup.
func (s *Service) WatchStartLock(i int) (*host.FileLock, error) {
	path := s.LockPath(i, "start")
	l, free, err := host.TryLock(path)
	if err != nil {
		return nil, errs.Wrap(errs.Internal, err, "无法确认实例是否正被其他操作使用").WithOutput(path + ": " + err.Error())
	}
	if !free {
		return nil, errs.WithDetails(errs.Newf(errs.Busy, "实例 %d 正由另一次启动开机或做开机后设置", i), map[string]string{errs.Reason: "locked", errs.Lock: "start"})
	}
	if s.stopping(i) {
		l.Unlock()
		return nil, errs.WithDetails(errs.Newf(errs.Busy, "实例 %d 正在关机", i), map[string]string{errs.Reason: "locked", errs.Lock: "stop"})
	}
	return l, nil
}
