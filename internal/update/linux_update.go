package update

// The update of the Linux package by the manager that is in it (LinuxUpdate). The manager downloads, unpacks and verifies
// the new package while everything runs (Prepare), looks for programs in the way before it shuts down any instance
// (Blockers), and closes its server. Then, still the only manager of the root, it puts the package in place and starts the
// new manager, which confirms once it answers requests (Ready). When that does not happen the old version goes back and is
// started again (Finish). A manager that finds a swap nobody waits for takes it back (StartLinuxPackage).

import (
	"context"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"modavd/internal/errs"
	"modavd/internal/host"
	"modavd/internal/logx"
	"modavd/internal/root"
)

const (
	// linuxReadyWait is how long the new manager may take until it answers.
	linuxReadyWait = time.Minute
	linuxKillWait  = 10 * time.Second
	linuxLockWait  = 5 * time.Second
)

// LinuxUpdate updates the package that this process's manager is part of.
type LinuxUpdate struct {
	root *root.Root
	log  *logx.Logger
	l    layout

	mu       sync.Mutex
	prepared bool       // .update/pkg is to be put in place once the server is closed
	swap     *linuxSwap // the swap this process has to confirm, nil when none

	// test hooks
	configure func(*Updater)
	processes func() ([]linuxProcess, error)
	readyWait time.Duration
	helpers   time.Duration
}

// NewLinuxUpdate is the update of r, nil when this computer has no Linux package.
func NewLinuxUpdate(r *root.Root, log *logx.Logger) *LinuxUpdate {
	if !linuxPackages {
		return nil
	}
	if log == nil {
		log = logx.Nop()
	}
	return &LinuxUpdate{root: r, log: log, l: layout{root: r.Dir}, processes: linuxProcesses, readyWait: linuxReadyWait, helpers: shutdownHelperWait}
}

func (p *LinuxUpdate) updater(opt Options) *Updater {
	u := New(p.root, p.log, opt)
	if p.configure != nil {
		p.configure(u)
	}
	return u
}

// Status and Check are the Updater's.
func (p *LinuxUpdate) Status() *Status { return p.updater(Options{}).Status() }

func (p *LinuxUpdate) Check(ctx context.Context) (*Status, error) {
	return p.updater(Options{}).Check(ctx)
}

// packageID names one exact package, so that what the user agreed to is what is installed. The digest is not written in
// hex: clients take 64 hex digits for a login token and blank them.
func (r *release) packageID() string {
	sum, err := hex.DecodeString(r.sha256)
	if err != nil {
		return ""
	}
	return r.tag + "@" + base64.RawURLEncoding.EncodeToString(sum)
}

// linuxBlocked is why this root cannot be updated here, nil when it can. It reads the manifest only.
func (u *Updater) linuxBlocked() error {
	if _, err := readLinuxManifest(u.l.root); err != nil {
		return errs.New(errs.NotReady, "这个根目录不是 ModAVD 的 Linux x64 整包，不能自动更新").WithOutput(err.Error()).
			WithAdvice(u.l.linuxByHand(linuxReleases))
	}
	return u.checkMetadata()
}

// linuxWorkspace: nothing the updater writes to in the root is a link to somewhere else.
func (l layout) linuxWorkspace() error {
	for _, p := range []string{l.dir(), l.download(), l.pkg(), filepath.Join(l.root, linuxOldDir)} {
		if lexists(p) && !isRealDir(p) {
			return errs.Newf(errs.NotReady, "更新用的 %s 不是普通文件夹", p).WithAdvice("请把它移走后再更新")
		}
	}
	return nil
}

func managerOnly() error {
	return errs.New(errs.Unsupported, "Linux 整包在管理器里更新，命令行只能查看和检查").
		WithAdvice("请运行根目录里的 modavd-gui，在「设置」里点「更新」。上次没有完成的更新，打开管理器时会自动处理")
}

// Prepare downloads and verifies the package id, which a check has offered, and leaves it next to the installed one. The
// caller then either has it put in place after the server has closed (finish(true), Finish) or gives it up (finish(false)).
// The download stays for another try.
func (p *LinuxUpdate) Prepare(ctx context.Context, id string, report func(Progress)) (version string, finish func(install bool), err error) {
	u := p.updater(Options{Progress: report})
	st := u.status()
	if !st.Updatable {
		return "", nil, st.blocked
	}
	if err := p.l.linuxWorkspace(); err != nil {
		return "", nil, err
	}
	lock, err := u.lock(ctx)
	if err != nil {
		return "", nil, err
	}
	defer lock.Unlock()
	if p.l.linuxSwapPending() {
		return "", nil, errs.New(errs.Busy, "上次更新还没有完成").WithAdvice("请重新打开管理器后再试")
	}
	if u, err = u.forNetwork(); err != nil {
		return "", nil, err
	}
	u.step("checking", "查最新版本")
	r, err := u.githubLatest(ctx)
	if err != nil {
		return "", nil, err
	}
	if id == "" || id != r.packageID() || !u.Offers(r.version) {
		return "", nil, errs.New(errs.NotReady, "发布的新版和刚才检查到的不同，没有更新").WithAdvice("请重新检查更新")
	}
	if err := u.minUpdaterCheck(r); err != nil {
		return "", nil, err
	}
	if err := r.setGitHubRoutes(u.networkSettings.githubMirror); err != nil {
		return "", nil, err
	}
	u.step("verifying", "正在核对已安装的文件")
	installed, err := p.l.checkInstalled(ctx)
	if err != nil {
		return "", nil, canceledOr(ctx, err, "无法核对已安装的文件")
	}
	if err := p.l.probeLinuxSwap(p.l.dir()); err != nil {
		return "", nil, errs.New(errs.NotReady, "安装目录不能安全地换上新版").WithOutput(err.Error()).
			WithAdvice(fmt.Sprintf("请检查当前用户能否写入安装目录。磁盘不支持原子交换时，只能手动更新：%s", p.l.linuxByHand(linuxReleases)))
	}
	// the archive, and about three times as much unpacked
	if free, err := diskFree(p.l.root); err == nil && free < uint64(4*r.size+linuxSpaceMargin) {
		return "", nil, linuxNoSpace(free, 4*r.size+linuxSpaceMargin)
	}
	archive, err := u.download(ctx, r)
	if err != nil {
		return "", nil, err
	}
	if err := p.stage(ctx, u, archive, r.version, installed); err != nil {
		if rmErr := removeTree(p.l.pkg()); rmErr != nil {
			p.log.Warnf("删不掉没有用上的更新文件: %v", rmErr)
		}
		return "", nil, canceledOr(ctx, err, "无法准备更新文件")
	}
	return r.version.String(), func(install bool) {
		if !install {
			if err := removeTree(p.l.pkg()); err != nil {
				p.log.Warnf("删不掉没有用上的更新文件: %v", err)
			}
			return
		}
		p.mu.Lock()
		p.prepared = true
		p.mu.Unlock()
	}, nil
}

func (p *LinuxUpdate) stage(ctx context.Context, u *Updater, archive string, version Version, installed *linuxManifest) error {
	if err := removeTree(p.l.pkg()); err != nil {
		return err
	}
	f, err := os.Open(archive)
	if err != nil {
		return err
	}
	defer f.Close()
	u.step("extracting", "正在解包并核对每个文件")
	next, err := unpackLinuxPackage(ctx, f, p.l.pkg(), version)
	if err != nil {
		return err
	}
	_, err = p.l.linuxPlan(p.l.pkg(), installed, next)
	return err
}

// canceledOr words err: a cancellation, an error that is worded already, or what went wrong with the files.
func canceledOr(ctx context.Context, err error, message string) error {
	if ctx.Err() != nil {
		return errs.Wrap(errs.Canceled, ctx.Err(), "已取消")
	}
	var worded *errs.Error
	if errors.As(err, &worded) {
		return err
	}
	return errs.Wrap(errs.Internal, err, message).WithOutput(err.Error()).WithAdvice("请检查安装目录的权限和磁盘空间")
}

// ---- programs in the way

// linuxProcess is a running program: its file and command line.
type linuxProcess struct {
	pid  uint32
	exe  string
	args []string
}

func linuxProcesses() ([]linuxProcess, error) {
	procs, err := host.ListProcesses()
	if err != nil {
		return nil, err
	}
	var out []linuxProcess
	for _, p := range procs {
		exe, err := p.ImagePath()
		if err != nil {
			continue // another user's, or gone: neither runs from here
		}
		args, _ := p.CommandLine()
		out = append(out, linuxProcess{pid: p.PID, exe: exe, args: args})
	}
	return out, nil
}

// scan lists the programs of the package that would go on with files of the old version. FlutterUI is not one of them: it
// only talks to the manager, and finds the new one. helpers are the manager's own background programs, which end with
// their instance. stopping are the instances about to be shut down; that closes their windows, too.
func (p *LinuxUpdate) scan(stopping []int) (blockers []string, helpers bool, err error) {
	procs, err := p.processes()
	if err != nil {
		return nil, false, errs.Wrap(errs.Internal, err, "无法确认是否有其他程序正在使用这份整包").WithOutput(err.Error())
	}
	dir := realOrSame(p.l.root)
	for _, proc := range procs {
		if int(proc.pid) == os.Getpid() {
			continue
		}
		rel, err := filepath.Rel(dir, proc.exe)
		if err != nil {
			continue
		}
		name := filepath.ToSlash(rel)
		switch {
		case name == "modavd" || name == linuxManagerFile:
			if len(proc.args) > 1 && strings.HasPrefix(proc.args[1], "__") {
				helpers = true
				continue
			}
			if slices.Contains(proc.args, "mcp") {
				name += " mcp"
			}
		case strings.HasPrefix(name, "ui/fishtank/"):
			if slices.ContainsFunc(stopping, func(i int) bool { return slices.Contains(proc.args, "@"+root.AvdName(i)) }) {
				continue
			}
			name = "Fishtank"
		default:
			continue
		}
		blockers = append(blockers, fmt.Sprintf("%s（pid %d）", name, proc.pid))
	}
	return blockers, helpers, nil
}

// Blockers names the programs that the user has to close first, with their PID.
func (p *LinuxUpdate) Blockers(stopping []int) ([]string, error) {
	blockers, _, err := p.scan(stopping)
	return blockers, err
}

// waitUntilFree waits for the helpers of the instances that were just shut down.
func (p *LinuxUpdate) waitUntilFree() error {
	deadline := time.Now().Add(p.helpers)
	for {
		blockers, helpers, err := p.scan(nil)
		if err != nil {
			return err
		}
		if len(blockers) == 0 && !helpers {
			return nil
		}
		if len(blockers) > 0 || time.Now().After(deadline) {
			if len(blockers) == 0 {
				blockers = []string{"modavd"}
			}
			return LinuxBlocked(blockers)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// LinuxBlocked is the refusal over the programs of Blockers.
func LinuxBlocked(names []string) error {
	return errs.Newf(errs.Busy, "%s 正在使用这份整包，没有更新", strings.Join(names, "、")).WithAdvice("请先关闭，再点「更新」，不用重新下载")
}

// flutterRuns: a FlutterUI that was started from dir, or from what was dir's place before a swap, is open.
func (p *LinuxUpdate) flutterRuns(dir string) bool {
	procs, err := p.processes()
	if err != nil {
		return true
	}
	dir = realOrSame(dir)
	return slices.ContainsFunc(procs, func(proc linuxProcess) bool {
		rel, err := filepath.Rel(dir, proc.exe)
		return err == nil && filepath.IsLocal(rel) && strings.HasSuffix(filepath.ToSlash(rel), linuxFlutterFile)
	})
}

// FlutterRuns: a FlutterUI that belongs to the manager of this root is open, also one of the version that was just
// replaced. One of a package in a folder below, or one that was started for another root, belongs to another manager.
func (p *LinuxUpdate) FlutterRuns() bool {
	procs, err := p.processes()
	if err != nil {
		return false // rather a second window than none
	}
	dir := realOrSame(p.l.root)
	return slices.ContainsFunc(procs, func(proc linuxProcess) bool {
		rel, err := filepath.Rel(dir, proc.exe)
		if err != nil {
			return false
		}
		name := filepath.ToSlash(rel)
		if old, ok := strings.CutPrefix(name, linuxOldDir+"/"); ok {
			_, name, _ = strings.Cut(old, "/")
		}
		name = strings.TrimPrefix(name, linuxSwapDir+"/")
		if name != linuxFlutterFile {
			return false
		}
		of := flutterRoot(proc.args)
		return of == "" || realOrSame(of) == dir
	})
}

// flutterRoot is the --root among the arguments of a FlutterUI, "" for the one that it is in.
func flutterRoot(args []string) string {
	for i, arg := range args {
		value, ok := strings.CutPrefix(arg, "--root=")
		if arg == "--root" && i+1 < len(args) {
			value, ok = args[i+1], true
		}
		if value = strings.TrimSpace(value); ok && value != "" {
			return value
		}
	}
	return ""
}

// linuxRecordLeft is the advice when the old version is back and only the record of the swap could not be put away.
const linuxRecordLeft = "更新用的文件还没能收起来。请先清理安装目录所在的磁盘，再重新打开管理器"

// ---- the start of a manager

// LinuxStart is what a manager of a Linux package does when it has become the only one of its root.
type LinuxStart int

const (
	LinuxGo      LinuxStart = iota // go on
	LinuxWait                      // another manager is putting a new version in place: leave
	LinuxRestart                   // another version may be in the root now: run its manager instead of this one
)

// Start deals with a swap that is under way or was cut off. The caller holds the root's manager lock. id is the
// --update-handoff this process was started with.
func (p *LinuxUpdate) Start(id HandoffID) (LinuxStart, error) {
	if !p.l.linuxSwapPending() {
		if p.l.linuxWorkspace() == nil {
			_ = removeTree(p.l.pkg()) // a preparation that was cut off
		}
		p.l.purgeLinuxOld(p.flutterRuns)
		return LinuxGo, nil
	}
	lock, ok, err := host.Lock(p.l.lock(), linuxLockWait)
	if err != nil {
		return LinuxGo, err
	}
	if !ok {
		return LinuxWait, nil
	}
	defer lock.Unlock()
	if !p.l.linuxSwapPending() {
		return LinuxRestart, nil // decided while we waited: we may not be the manager that is in the root now
	}
	plan, err := p.l.readLinuxSwap(p.l.linuxSwapDir())
	if err != nil {
		return LinuxGo, p.l.linuxSwapError(err.Error())
	}
	replaced, err := p.l.switched(p.l.linuxSwapDir(), linuxManagerFile, plan.Units[linuxManagerFile])
	if err != nil {
		return LinuxGo, p.l.linuxSwapError(err.Error())
	}
	// With the old manager in the root nobody waits: the one that made the swap holds the lock until it is done.
	if replaced {
		if plan.ID == "" && plan.PID == os.Getpid() || plan.ID != "" && plan.ID == id {
			// We are the new manager: 0.61.x became us by exec, a later one started us and waits.
			p.swap = plan
			return LinuxGo, nil
		}
		if plan.ID != "" && (host.Process{PID: uint32(plan.PID), Created: plan.Created}).Alive() {
			return LinuxWait, nil
		}
	}
	failure := errs.New(errs.Internal, "上次更新中断了，已恢复原来的版本").WithAdvice("可以重新更新")
	left, err := p.takeBack()
	if err != nil {
		return LinuxGo, err
	}
	p.log.Warnf("上次更新中断了，已恢复原来的版本")
	if left {
		failure.WithAdvice(linuxRecordLeft)
	}
	if id == "" { // else the manager that gave the update up has saved the reason
		if err := RecordManagerFailure(p.root, failure); err != nil {
			p.log.Warnf("无法保存上次更新的错误详情: %v", err)
		}
	}
	if left && !replaced {
		return LinuxGo, nil // this is the old manager; another start would find the same
	}
	return LinuxRestart, nil
}

// takeBack puts the old version back and deletes the new one, which an old manager of 0.61.x would not do. left: only
// the record of the swap could not be put away.
func (p *LinuxUpdate) takeBack() (left bool, err error) {
	if err := p.l.undoLinuxSwap(); err != nil {
		if !p.l.linuxRestored() {
			return false, err
		}
		p.log.Warnf("更新用的文件没能收起来: %s", errs.OutputOf(err))
		return true, nil
	}
	p.l.purgeLinuxOld(p.flutterRuns)
	return false, nil
}

// LinuxSuccessor: id is the --update-handoff of the manager that a swap of r waits for.
func LinuxSuccessor(r *root.Root, id HandoffID) bool {
	l := layout{root: r.Dir}
	if !linuxPackages || id == "" || !l.linuxSwapPending() {
		return false
	}
	plan, err := l.readLinuxSwap(l.linuxSwapDir())
	return err == nil && plan.ID == id
}

// LinuxUpdating: a new version is being put in place in r.
func LinuxUpdating(r *root.Root) bool { return linuxPackages && layout{root: r.Dir}.linuxSwapPending() }

// Ready confirms the new version: this manager answers requests. From here on nothing takes it back.
func (p *LinuxUpdate) Ready() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.swap == nil {
		return nil
	}
	// against the manager that waits for us and may just have given up
	lock, ok, err := host.Lock(p.l.lock(), linuxLockWait)
	if err != nil {
		return err
	}
	if !ok || !p.l.linuxSwapPending() {
		if ok {
			lock.Unlock()
		}
		return errs.New(errs.Busy, "新版没有及时确认，正在恢复原来的版本")
	}
	defer lock.Unlock()
	if err := p.l.retireLinuxSwap(); err != nil {
		return err
	}
	p.swap = nil
	p.log.Infof("新版已经换上")
	if p.l.linuxWorkspace() == nil {
		_ = removeTree(p.l.download())
	}
	p.l.purgeLinuxOld(p.flutterRuns)
	return nil
}

// Abort takes back a swap of 0.61.x when this manager, the new one, cannot start: that version left nobody waiting. true:
// run the manager in the root instead of this one.
func (p *LinuxUpdate) Abort() (bool, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.swap == nil || p.swap.ID != "" {
		return false, nil
	}
	p.swap = nil
	_, err := p.takeBack()
	return true, err
}

// ---- the end of the old manager

// Prepared: a package waits to be put in place now that the server is closed.
func (p *LinuxUpdate) Prepared() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.prepared
}

// ManagerProcess is the manager that Finish starts.
type ManagerProcess interface {
	Alive() bool
	Wait(time.Duration) bool
	Kill() error
}

// Finish puts the prepared package in place, starts the manager in the root and waits until it is ready. Whatever goes
// wrong, the old version goes back and its manager is started, with the reason. The server is closed; release lets go of
// the root's manager lock, for the manager that is started. An error means that no manager runs now.
func (p *LinuxUpdate) Finish(release func(), start func(HandoffID) (ManagerProcess, error)) error {
	id, err := NewHandoffID()
	var next string
	if err == nil {
		next, err = p.install(id)
	}
	release()
	if err == nil {
		if err = p.handOver(id, next, start); err == nil {
			return nil
		}
	}
	if p.l.linuxSwapPending() && !p.l.linuxRestored() {
		return err // it could not be taken back: the next start tries again or says what to do
	}
	p.log.Warnf("新版没有换上：%s", errs.LogText(err))
	back, idErr := NewHandoffID()
	if idErr != nil {
		return errors.Join(err, idErr)
	}
	if saveErr := SaveHandoff(p.root, NewHandoffResult(back, p.Status(), err, time.Now())); saveErr != nil {
		p.log.Warnf("无法保存本次更新结果: %v", saveErr)
	}
	if _, startErr := start(back); startErr != nil {
		return errors.Join(err, startErr)
	}
	return nil
}

// install puts the prepared package in place. digest is that of its manifest.
func (p *LinuxUpdate) install(id HandoffID) (digest string, err error) {
	defer removeTree(p.l.pkg())
	lock, ok, err := host.Lock(p.l.lock(), linuxLockWait)
	if err != nil {
		return "", err
	}
	if !ok {
		return "", errs.New(errs.Busy, "这个根目录正在更新").WithAdvice("等它做完")
	}
	defer lock.Unlock()
	release, err := p.updater(Options{}).lockStarts("更新")
	if err != nil {
		return "", err
	}
	defer release()
	if err := p.waitUntilFree(); err != nil {
		return "", err
	}
	// Both sides once more: minutes may have passed since they were compared.
	installed, err := p.l.checkInstalled(context.Background())
	if err != nil {
		return "", canceledOr(context.Background(), err, "无法核对已安装的文件")
	}
	next, err := readLinuxManifest(p.l.pkg())
	if err == nil {
		err = verifyLinuxPackage(context.Background(), p.l.pkg(), next)
	}
	if err != nil {
		return "", errs.New(errs.UpdateRejected, "准备好的新版被改动过，没有换上").WithOutput(err.Error()).WithAdvice("请重新更新")
	}
	plan, err := p.l.linuxPlan(p.l.pkg(), installed, next)
	if err != nil {
		return "", canceledOr(context.Background(), err, "无法准备更新文件")
	}
	self, ok := host.FindProcess(uint32(os.Getpid()))
	if !ok || self.Created == 0 {
		return "", errs.New(errs.Internal, "无法确认正在运行的更新程序，新版未安装")
	}
	plan.PID, plan.Created, plan.ID = os.Getpid(), self.Created, id
	p.log.Infof("正在把整包从 %s 换成 %s", installed.Version, next.Version)
	if err := p.l.startLinuxSwap(p.l.pkg(), plan); err != nil {
		const restored = "没能换上新版，已恢复原来的版本"
		if !p.l.linuxSwapPending() {
			return "", canceledOr(context.Background(), err, restored)
		}
		if !p.l.linuxRestored() {
			return "", p.l.linuxSwapError(err.Error())
		}
		return "", errs.New(errs.Internal, restored).WithOutput(err.Error()).WithAdvice(linuxRecordLeft)
	}
	return next.digest, nil
}

// handOver starts the new manager and waits for its Ready. When that does not come the new manager is ended, if it still
// runs, and the old version goes back. next is the digest of the new manifest.
func (p *LinuxUpdate) handOver(id HandoffID, next string, start func(HandoffID) (ManagerProcess, error)) error {
	st := p.Status()
	st.Updated, st.Message = true, "已更新到 "+displayVersion(st.CurrentVersion)
	if err := SaveHandoff(p.root, NewHandoffResult(id, st, nil, time.Now())); err != nil {
		p.log.Warnf("无法保存本次更新结果: %v", err)
	}
	failed := errs.New(errs.LaunchFailed, "新版的管理器没有启动，已恢复原来的版本").
		WithAdvice("原因可以查看 logs/" + ManagerUpdateLog + "，处理后再更新")
	proc, err := start(id)
	started := err == nil
	// settled: the swap was ended by another manager. Ready leaves the new version in the root; the updater of 0.61.x
	// takes back a swap that it did not make and goes on as the old manager.
	settled := func() error {
		if m, err := readLinuxManifest(p.l.root); err == nil && m.digest == next {
			return nil
		}
		TakeHandoff(p.root, id, time.Now())
		if !started || !proc.Alive() {
			return failed
		}
		p.log.Warnf("新版没有换上：%s", errs.LogText(failed))
		if err := SaveHandoff(p.root, NewHandoffResult(id, p.Status(), failed, time.Now())); err != nil {
			p.log.Warnf("无法保存本次更新结果: %v", err)
		}
		return nil
	}
	if !started {
		failed.WithOutput(err.Error())
	} else {
		for deadline := time.Now().Add(p.readyWait); proc.Alive() && time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
			if !p.l.linuxSwapPending() {
				return settled()
			}
		}
	}
	lock, ok, lockErr := host.Lock(p.l.lock(), linuxLockWait)
	if lockErr != nil || !ok {
		return errors.Join(failed, lockErr)
	}
	defer lock.Unlock()
	if !p.l.linuxSwapPending() {
		return settled()
	}
	if started && proc.Alive() {
		if err := proc.Kill(); err != nil || !proc.Wait(linuxKillWait) {
			return failed.WithOutput(fmt.Sprintf("kill: %v", err))
		}
	}
	TakeHandoff(p.root, id, time.Now()) // nobody will read it
	if err := p.l.undoLinuxSwap(); err != nil {
		if !p.l.linuxRestored() {
			return err
		}
		p.log.Warnf("更新用的文件没能收起来: %s", errs.OutputOf(err))
	}
	return failed
}

// ManagerUpdateLog, in the root's logs, has what the manager started by an update prints: the loader's words when a library
// is missing, for example.
const ManagerUpdateLog = "modavd-update.log"
