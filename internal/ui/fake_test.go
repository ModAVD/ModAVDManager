//go:build windows

package ui

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"modavd/internal/adb"
	"modavd/internal/appproxy"
	"modavd/internal/avd"
	"modavd/internal/bosskey"
	"modavd/internal/emu"
	"modavd/internal/errs"
	"modavd/internal/gamesource"
	"modavd/internal/host"
	"modavd/internal/logx"
	"modavd/internal/pagestate"
	"modavd/internal/root"
	"modavd/internal/testutil"
	"modavd/internal/typing"
)

const testToken = "test-token-0123456789"

// fake is the emu side of the tests: instances in memory, calls recorded, Start / Stop optionally held at a gate.
type fake struct {
	rootDir    string // the harness's root: Delete forgets what the page kept of an instance
	mu         sync.Mutex
	instances  map[int]emu.InstanceInfo
	infoErr    map[int]error
	created    []emu.CreateRequest
	createGate chan struct{} // Create waits here (after recording the request) when set
	spaceErr   func() error  // CreateSpaceError's answer when set
	updated    []emu.UpdateRequest
	deleted    []int
	forgotten  []int
	starts     []emu.StartOptions
	launches   []string      // "3 com.example.app/.Main" of each LaunchApp
	launchGate chan struct{} // LaunchApp waits here when set
	launchErr  error         // LaunchApp fails with it when set
	stops      []emu.StopOptions
	// imports: the sources of the import requests that reached the back end
	imports []gamesource.Source
	// importProgress: what ImportGames reports before it returns; importGate, when set, holds it there until it is closed
	importProgress []emu.Progress
	importGate     chan struct{}
	// estimates: the requests of the import dialog's time estimate ("source target bytes apps")
	estimates []string
	// estimateGate, when set, holds an estimate until it is closed or the request is given up
	estimateGate     chan struct{}
	estimateCanceled int // estimates whose request was given up while they waited
	// browseEnds: the sources the page said it stopped browsing
	browseEnds []gamesource.Source
	// sourceCalls: "players T", "apps S T" and "files S T" of the import dialog's source requests (T the target, -1 = none)
	sourceCalls []string
	shells      []string
	shellCode   int
	shellOut    string
	shellErr    error
	typed       []string // "3 text"
	touched     []string
	touchErr    error
	typeErr     error
	// onShell, when set, answers Shell instead (called without the lock, so it may wait)
	onShell  func(command string) (*emu.ShellResult, error)
	installs []fakeInstall
	disk     []string               // "info 3", "trim 3", "compact 3" in call order
	diskErr  error                  // returned by every disk call when set
	diskGate chan struct{}          // DiskCompact waits here when set
	reclaim  *emu.DiskReclaimResult // DiskReclaim's answer when set

	// the per-app proxy: AppProxy answers proxy[i] (a fresh unset one when missing); SetAppProxy records the change,
	// applies it to proxy[i] and answers with proxyApplied ("next_boot" when "")
	proxy        map[int]*emu.AppProxyResult
	proxySets    []appproxy.Change
	proxyApplied string
	proxyErr     error // SetAppProxy fails with it
	proxyCalls   atomic.Int32
	proxyAsked   []int // the index of each AppProxy call
	suggest      *emu.AppProxySuggestion
	suggestErr   error
	probes       []string // "server udp=true|false"
	probeErr     error
	startGate    chan struct{} // Start waits here (after its first progress) when set
	stopGate     chan struct{}
	stopErr      error // Stop fails with it (after its gate)
	cloneShared  bool
	cloneErr     error // Clone fails with it when set

	// boss keys: BossKeyTargets answers bossTargets / bossErr; ToggleBossKey and ShowHiddenWindows are recorded
	bossTargets []emu.BossKeyTarget
	bossErr     error
	toggles     []string
	showHidden  int

	// RaiseWindow answers windows and raiseErr
	raised   []int
	hidden   []int
	detached []int // Detach, which answers raiseErr
	windows  int
	raiseErr error

	listCalls atomic.Int32
	checks    atomic.Int32
}

type fakeInstall struct {
	path    string
	content string
}

func newFake() *fake {
	f := &fake{instances: map[int]emu.InstanceInfo{}, infoErr: map[int]error{}, proxy: map[int]*emu.AppProxyResult{}}
	f.put(3, emu.StatusOffline)
	f.put(4, emu.StatusOffline)
	return f
}

func (f *fake) put(i int, st emu.Status) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.instances[i] = emu.InstanceInfo{
		Index: i, Name: root.AvdName(i), Title: root.AvdName(i), Status: st,
		Running: st != emu.StatusOffline, Booted: st == emu.StatusOnline, Serial: fakePorts.Serial(i),
		Config: emu.InstanceConfig{MemoryMB: 6144, CPU: 6, FPS: 60, Width: 1280, Height: 720, DPI: 240},
	}
}

func (f *fake) get(i int) (emu.InstanceInfo, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	in, ok := f.instances[i]
	return in, ok
}

// The fake root has a port plan of its own (portBase 21000), so a serial counted from 20000 anywhere shows.
var fakeRoot = emu.RootInfo{Root: `C:\fake-root`, SDK: `C:\fake-root\sdk`, AdbServerPort: 21099,
	ScriptAdbServerPort: 21098, PortBase: 21000, Version: "0.35.0", BuildID: "mas-35", Build: 35}

var fakePorts = root.PortPlan{Base: fakeRoot.PortBase}

// fakeBackend is one backend built by the server (per job, per request kind) over the shared fake.
type fakeBackend struct {
	f   *fake
	log *logx.Logger
}

func canceledErr(ctx context.Context) error { return errs.Wrap(errs.Canceled, ctx.Err(), "已取消") }

func (b fakeBackend) List(ctx context.Context) (*emu.ListResult, error) {
	b.f.listCalls.Add(1)
	b.f.mu.Lock()
	defer b.f.mu.Unlock()
	res := &emu.ListResult{RootInfo: fakeRoot, Instances: []emu.InstanceInfo{}}
	for _, in := range b.f.instances {
		res.Instances = append(res.Instances, in)
	}
	sort.Slice(res.Instances, func(a, c int) bool { return res.Instances[a].Index < res.Instances[c].Index })
	return res, nil
}

func (b fakeBackend) Info(ctx context.Context, i int) (*emu.InstanceInfo, error) {
	b.f.mu.Lock()
	defer b.f.mu.Unlock()
	if err := b.f.infoErr[i]; err != nil {
		return nil, err
	}
	in, ok := b.f.instances[i]
	if !ok {
		return nil, errs.Newf(errs.NotFound, "ModAVD 实例 %d 不存在", i)
	}
	return &in, nil
}

func (b fakeBackend) Create(ctx context.Context, req emu.CreateRequest) (*emu.InstanceInfo, error) {
	b.f.mu.Lock()
	b.f.created = append(b.f.created, req)
	gate := b.f.createGate
	b.f.mu.Unlock()
	if gate != nil {
		select {
		case <-gate:
		case <-ctx.Done():
			return nil, canceledErr(ctx)
		}
	}
	i := 0
	if req.Index != nil {
		i = *req.Index
	} else {
		var err error
		if i, err = b.FreeIndex(); err != nil {
			return nil, err
		}
	}
	b.f.put(i, emu.StatusOffline)
	in, _ := b.f.get(i)
	in.Title = req.Title
	return &in, nil
}

// freeIndexIn is the index the real manager picks from the used ones (avd.FreeIndex): the first valid free one after
// the highest, then the smallest gap before it; the reserved 5 is never picked.
func freeIndexIn(used map[int]bool) (int, error) {
	highest := -1
	for i := range used {
		if root.ValidIndex(i) && i > highest {
			highest = i
		}
	}
	free := func(i int) bool { return root.ValidIndex(i) && !used[i] }
	for i := highest + 1; i <= root.MaxIndex; i++ {
		if free(i) {
			return i, nil
		}
	}
	for i := 0; i < highest && i <= root.MaxIndex; i++ {
		if free(i) {
			return i, nil
		}
	}
	return 0, errs.New(errs.AlreadyExists, "没有空闲编号")
}

// FreeIndex follows the real rule: after the highest instance (6 with 3 and 4 there), a gap only when none is left.
func (b fakeBackend) FreeIndex() (int, error) {
	b.f.mu.Lock()
	defer b.f.mu.Unlock()
	used := map[int]bool{}
	for i := range b.f.instances {
		used[i] = true
	}
	b.markReservedIndexes(used)
	return freeIndexIn(used)
}

// FreeIndexesAt is FreeIndex n times over (6, 7, 8 … with 3 and 4 there); errs.Busy when fewer are free.
func (b fakeBackend) FreeIndexesAt(n int, storageDir string) ([]int, error) {
	b.f.mu.Lock()
	defer b.f.mu.Unlock()
	used := map[int]bool{}
	for i := range b.f.instances {
		used[i] = true
	}
	b.markReservedIndexes(used)
	var out []int
	for len(out) < n {
		i, err := freeIndexIn(used)
		if err != nil {
			return nil, errs.Newf(errs.Busy, "只有 %d 个空闲编号（端口也要空着），建不了 %d 台", len(out), n)
		}
		used[i] = true
		out = append(out, i)
	}
	return out, nil
}

func (b fakeBackend) ReserveCreateIndexes(ctx context.Context, indexes []int) ([]*emu.CreateReservation, error) {
	r, err := root.New(b.f.rootDir)
	if err != nil {
		return nil, err
	}
	return emu.New(r, b.log).ReserveCreateIndexes(ctx, indexes)
}

func (b fakeBackend) markReservedIndexes(used map[int]bool) {
	if b.f.rootDir == "" {
		return
	}
	r, err := root.New(b.f.rootDir)
	if err != nil {
		return
	}
	for i := 0; i <= root.MaxIndex; i++ {
		path := filepath.Join(r.AvdHome(), "."+root.AvdName(i)+".create.lock")
		if _, err := os.Stat(path); err != nil {
			continue
		}
		held, _ := host.ExclusiveLockHeld(path)
		if held {
			used[i] = true
		}
	}
}

// CreateSpaceError answers spaceErr(): nil unless a test sets it.
func (b fakeBackend) CreateSpaceError(storageDir string) error {
	b.f.mu.Lock()
	fn := b.f.spaceErr
	b.f.mu.Unlock()
	if fn != nil {
		return fn()
	}
	return nil
}

func (b fakeBackend) DeviceOptions(_ context.Context, i int) (*emu.DeviceOptions, error) {
	if _, ok := b.f.get(i); !ok {
		return nil, errs.New(errs.NotFound, "找不到实例")
	}
	return &emu.DeviceOptions{DeviceProfiles: avd.DeviceProfiles(), ProfileAvailable: true}, nil
}

func (b fakeBackend) Update(ctx context.Context, i int, req emu.UpdateRequest) (*emu.UpdateResult, error) {
	b.f.mu.Lock()
	b.f.updated = append(b.f.updated, req)
	b.f.mu.Unlock()
	in, ok := b.f.get(i)
	if !ok {
		return nil, errs.Newf(errs.NotFound, "ModAVD 实例 %d 不存在", i)
	}
	applied := map[string]any{}
	if c := req.FrameGeneration; c.Any() {
		if err := c.Validate(); err != nil {
			return nil, err
		}
		if c.Backend != nil {
			in.Config.FrameGeneration = *c.Backend
			applied["frame_generation"] = *c.Backend
		}
		if c.Multiplier != nil {
			in.Config.FrameMultiplier = *c.Multiplier
			applied["frame_multiplier"] = *c.Multiplier
		}
		if c.Upscale != nil {
			in.Config.SuperResolution = *c.Upscale
			applied["super_resolution"] = *c.Upscale
		}
	}
	if req.ShowWindowFPS != nil {
		in.Config.ShowWindowFPS = *req.ShowWindowFPS
		applied["show_window_fps"] = *req.ShowWindowFPS
	}
	if req.NextTranslator != nil {
		in.Config.NextTranslator = *req.NextTranslator
		applied["next_translator"] = *req.NextTranslator
	}
	if req.GraphicsBackend != nil {
		in.Config.GraphicsBackend = *req.GraphicsBackend
		applied["graphics_backend"] = *req.GraphicsBackend
	}
	if req.NextInstaller != nil {
		in.Config.NextInstaller = *req.NextInstaller
		applied["next_installer"] = *req.NextInstaller
	}
	if req.DeviceProfile != nil {
		in.Config.DeviceProfile = *req.DeviceProfile
		applied["device_profile"] = *req.DeviceProfile
	}
	if req.SmartMemoryOptimization != nil {
		in.Config.SmartMemoryOptimization = *req.SmartMemoryOptimization
		applied["smart_memory_optimization"] = *req.SmartMemoryOptimization
	}
	if req.FPS != nil {
		applied["fps"] = *req.FPS
	}
	if req.Diagnostics != nil {
		in.Diagnostics = *req.Diagnostics
		applied["diagnostics"] = *req.Diagnostics
	}
	if req.Sound != nil {
		in.Config.Sound = *req.Sound
		applied["sound"] = string(*req.Sound)
	}
	if req.BossKey != nil {
		key, err := bosskey.Normalize(*req.BossKey)
		if err != nil {
			return nil, err
		}
		in.BossKey = key
		applied["boss_key"] = key
	}
	return &emu.UpdateResult{Instance: in, Applied: applied}, nil
}

func (b fakeBackend) BossKeyTargets(ctx context.Context) ([]emu.BossKeyTarget, error) {
	b.f.mu.Lock()
	defer b.f.mu.Unlock()
	return slices.Clone(b.f.bossTargets), b.f.bossErr
}

func (b fakeBackend) ToggleBossKey(ctx context.Context, key string) (*emu.BossKeyToggle, error) {
	b.f.mu.Lock()
	defer b.f.mu.Unlock()
	b.f.toggles = append(b.f.toggles, key)
	return &emu.BossKeyToggle{Key: key}, nil
}

func (b fakeBackend) ArrangeWindows(context.Context) (int, error) { return 2, nil }

func (b fakeBackend) RaiseWindow(_ context.Context, i int) (*emu.WindowResult, error) {
	b.f.mu.Lock()
	defer b.f.mu.Unlock()
	b.f.raised = append(b.f.raised, i)
	return &emu.WindowResult{Index: i, Visible: true, Windows: b.f.windows}, b.f.raiseErr
}

func (b fakeBackend) SetWindowVisible(_ context.Context, i int, visible bool) (*emu.WindowResult, error) {
	b.f.mu.Lock()
	defer b.f.mu.Unlock()
	if visible {
		b.f.raised = append(b.f.raised, i)
	} else {
		b.f.hidden = append(b.f.hidden, i)
	}
	return &emu.WindowResult{Index: i, Visible: visible, Windows: b.f.windows}, b.f.raiseErr
}

func (b fakeBackend) Detach(_ context.Context, i int) (*emu.WindowResult, error) {
	b.f.mu.Lock()
	defer b.f.mu.Unlock()
	b.f.detached = append(b.f.detached, i)
	return &emu.WindowResult{Index: i, Detached: true}, b.f.raiseErr
}

func (b fakeBackend) ShowHiddenWindows(ctx context.Context) ([]int, error) {
	b.f.mu.Lock()
	defer b.f.mu.Unlock()
	b.f.showHidden++
	return nil, nil
}

func (b fakeBackend) PreviewDiagnostics(ctx context.Context, i int) (*emu.DiagnosticsPreview, error) {
	if _, ok := b.f.get(i); !ok {
		return nil, errs.Newf(errs.NotFound, "ModAVD 实例 %d 不存在", i)
	}
	return &emu.DiagnosticsPreview{Index: i, DiagnosticsCleanup: emu.DiagnosticsCleanup{Files: 2, Bytes: 1024}}, nil
}

func (b fakeBackend) Delete(ctx context.Context, i int) (*emu.DeleteResult, error) {
	b.f.mu.Lock()
	defer b.f.mu.Unlock()
	if _, ok := b.f.instances[i]; !ok {
		return nil, errs.Newf(errs.NotFound, "ModAVD 实例 %d 不存在", i)
	}
	delete(b.f.instances, i)
	b.f.deleted = append(b.f.deleted, i)
	if b.f.rootDir != "" {
		_ = pagestate.Forget(b.f.rootDir, i) // as emu.Manager.Delete does (TestAppListFollowsCloneAndDelete)
	}
	return &emu.DeleteResult{Index: i, Name: root.AvdName(i)}, nil
}

func (b fakeBackend) ResumeStorageRemoval(ctx context.Context, i int) (*emu.DeleteResult, error) {
	b.f.mu.Lock()
	in := b.f.instances[i]
	b.f.mu.Unlock()
	if !in.StorageRemoving || in.LocalRemovalID != "" || in.DeletePendingID != "" {
		return nil, errs.New(errs.NotReady, "没有待继续的删除")
	}
	return b.Delete(ctx, i)
}

func (b fakeBackend) ResumePendingRemoval(ctx context.Context, i int, id string) (*emu.DeleteResult, error) {
	b.f.mu.Lock()
	in := b.f.instances[i]
	b.f.mu.Unlock()
	if !in.StorageRemoving || id == "" || id != in.DeletePendingID {
		return nil, errs.New(errs.NotReady, "没有待继续的删除")
	}
	return b.Delete(ctx, i)
}

func (b fakeBackend) ResumeLocalRemoval(ctx context.Context, i int, id string) (*emu.DeleteResult, error) {
	b.f.mu.Lock()
	in := b.f.instances[i]
	b.f.mu.Unlock()
	if !in.StorageRemoving || id == "" || id != in.LocalRemovalID {
		return nil, errs.New(errs.NotReady, "没有待继续的删除")
	}
	return b.Delete(ctx, i)
}

func (b fakeBackend) ForgetStorage(ctx context.Context, i int) error {
	b.f.mu.Lock()
	defer b.f.mu.Unlock()
	b.f.forgotten = append(b.f.forgotten, i)
	if !b.f.instances[i].StorageUnavailable {
		return errs.New(errs.NotReady, "存放位置仍可用")
	}
	delete(b.f.instances, i)
	return nil
}

// Clone copies a fake instance to the next free index (FreeIndex); the copy has the request's title.
func (b fakeBackend) Clone(ctx context.Context, i int, req emu.CloneRequest) (*emu.CloneResult, error) {
	b.f.mu.Lock()
	b.f.cloneShared = req.Shared
	cloneErr := b.f.cloneErr
	b.f.mu.Unlock()
	if cloneErr != nil {
		return nil, cloneErr
	}
	if _, ok := b.f.get(i); !ok {
		return nil, errs.Newf(errs.NotFound, "ModAVD 实例 %d 不存在", i)
	}
	j, err := b.FreeIndex()
	if err != nil {
		return nil, err
	}
	if req.Progress != nil {
		req.Progress(emu.Progress{Step: "copy", Message: "copy", Done: 500, Total: 1000})
	}
	b.f.put(j, emu.StatusOffline)
	in, _ := b.f.get(j)
	in.Title = req.Title
	return &emu.CloneResult{Source: i, Instance: in, CopiedBytes: 1 << 30}, nil
}

func (b fakeBackend) Start(ctx context.Context, i int, opt emu.StartOptions) (*emu.StartResult, error) {
	b.f.mu.Lock()
	b.f.starts = append(b.f.starts, opt)
	gate := b.f.startGate
	b.f.mu.Unlock()
	if _, ok := b.f.get(i); !ok {
		return nil, errs.Newf(errs.NotFound, "ModAVD 实例 %d 不存在", i)
	}
	opt.Progress(emu.Progress{Step: "launch", Message: "实例已拉起", Done: 50, Total: 1000})
	b.log.Warnf("测试警告 %d", i)
	b.f.put(i, emu.StatusStarting)
	if gate != nil {
		select {
		case <-gate:
		case <-ctx.Done():
			return nil, canceledErr(ctx)
		}
	}
	opt.Progress(emu.Progress{Step: "boot", Message: "安卓已开机", Done: 610, Total: 1000})
	b.f.put(i, emu.StatusOnline)
	in, _ := b.f.get(i)
	return &emu.StartResult{Instance: in, Launched: true, Warnings: []string{}}, nil
}

func (b fakeBackend) LaunchApp(ctx context.Context, i int, t emu.AppTarget) (*emu.LaunchResult, error) {
	b.f.mu.Lock()
	b.f.launches = append(b.f.launches, fmt.Sprintf("%d %s", i, t))
	gate, err := b.f.launchGate, b.f.launchErr
	b.f.mu.Unlock()
	if gate != nil {
		select {
		case <-gate:
		case <-ctx.Done():
			return nil, canceledErr(ctx)
		}
	}
	if err != nil {
		return nil, err
	}
	in, ok := b.f.get(i)
	if !ok {
		return nil, errs.Newf(errs.NotFound, "ModAVD 实例 %d 不存在", i)
	}
	if !in.Running {
		return nil, errs.Newf(errs.Unsupported, "ModAVD 实例 %d 没有在运行", i)
	}
	if t.Package == "com.example.missing" {
		return &emu.LaunchResult{Instance: i, App: &emu.AppLaunch{Package: t.Package, Code: errs.AppNotInstalled, Message: "实例里没有安装应用"}}, nil
	}
	return &emu.LaunchResult{Instance: i, App: &emu.AppLaunch{Package: t.Package, Component: t.Package + "/.Main", OK: true, State: emu.AppLaunched}}, nil
}

func (b fakeBackend) CheckBridgeRestart(int) error { return nil }

func (b fakeBackend) Stop(ctx context.Context, i int, opt emu.StopOptions) (*emu.StopResult, error) {
	if opt.BeforeShutdown != nil {
		opt.BeforeShutdown()
	}
	b.f.mu.Lock()
	b.f.stops = append(b.f.stops, opt)
	gate, stopErr := b.f.stopGate, b.f.stopErr
	b.f.mu.Unlock()
	if gate != nil {
		select {
		case <-gate:
		case <-ctx.Done():
			return nil, canceledErr(ctx)
		}
	}
	if stopErr != nil {
		return nil, stopErr
	}
	b.f.put(i, emu.StatusOffline)
	return &emu.StopResult{Index: i, Name: root.AvdName(i), Method: "graceful", Synced: true, Seconds: 1.5,
		Warnings: []string{}}, nil
}

// StopTargets: every instance that is not offline, ascending.
func (b fakeBackend) StopTargets(ctx context.Context) ([]int, error) {
	b.f.mu.Lock()
	defer b.f.mu.Unlock()
	out := []int{}
	for i, in := range b.f.instances {
		if in.Status != emu.StatusOffline {
			out = append(out, i)
		}
	}
	sort.Ints(out)
	return out, nil
}

func (b fakeBackend) Check(ctx context.Context, opt emu.CheckOptions) (*emu.CheckResult, error) {
	b.f.checks.Add(1)
	return &emu.CheckResult{RootInfo: fakeRoot, Ready: true, Items: []emu.CheckItem{}, Components: []emu.ComponentStatus{}}, nil
}

func (b fakeBackend) Shell(ctx context.Context, i int, command string, timeout time.Duration) (*emu.ShellResult, error) {
	b.f.mu.Lock()
	b.f.shells = append(b.f.shells, command)
	if answer := b.f.onShell; answer != nil {
		b.f.mu.Unlock()
		return answer(command)
	}
	defer b.f.mu.Unlock()
	if b.f.shellErr != nil {
		return nil, b.f.shellErr
	}
	return &emu.ShellResult{ExitCode: b.f.shellCode, Output: b.f.shellOut}, nil
}

func (b fakeBackend) Type(_ context.Context, i int, ops []typing.Op) error {
	b.f.mu.Lock()
	defer b.f.mu.Unlock()
	line := strconv.Itoa(i)
	for _, op := range ops {
		if line += " " + op.Text + op.Key; op.Times > 0 {
			line += "×" + strconv.Itoa(op.Times)
		}
	}
	b.f.typed = append(b.f.typed, line)
	return b.f.typeErr
}

func (b fakeBackend) Touch(_ context.Context, i int, source string, fingers []emu.Finger) error {
	b.f.mu.Lock()
	defer b.f.mu.Unlock()
	b.f.touched = append(b.f.touched, fmt.Sprintf("%d %s %v", i, source, fingers))
	return b.f.touchErr
}

func (b fakeBackend) TypingDone(i int) {
	b.f.mu.Lock()
	defer b.f.mu.Unlock()
	b.f.typed = append(b.f.typed, fmt.Sprintf("%d done", i))
}

func (b fakeBackend) AppProxy(ctx context.Context, i int) (*emu.AppProxyResult, error) {
	b.f.proxyCalls.Add(1)
	b.f.mu.Lock()
	defer b.f.mu.Unlock()
	b.f.proxyAsked = append(b.f.proxyAsked, i)
	if _, ok := b.f.instances[i]; !ok {
		return nil, errs.Newf(errs.NotFound, "ModAVD 实例 %d 不存在", i)
	}
	return b.f.proxyOf(i), nil
}

// proxyOf is a copy of proxy[i] (the caller holds mu).
func (f *fake) proxyOf(i int) *emu.AppProxyResult {
	r := &emu.AppProxyResult{Index: i, Apps: []string{}, Notes: []string{}}
	if p := f.proxy[i]; p != nil {
		*r = *p
		r.Apps = append([]string{}, p.Apps...)
	}
	return r
}

func (b fakeBackend) SetAppProxy(ctx context.Context, i int, c appproxy.Change) (*emu.AppProxyResult, error) {
	b.f.mu.Lock()
	defer b.f.mu.Unlock()
	b.f.proxySets = append(b.f.proxySets, c)
	if b.f.proxyErr != nil {
		return nil, b.f.proxyErr
	}
	r := b.f.proxyOf(i)
	if c.Enabled != nil {
		r.Enabled = *c.Enabled
	}
	if c.Server != nil {
		r.Server = *c.Server
	}
	if c.Apps != nil {
		r.Apps = append([]string{}, *c.Apps...)
	}
	r.Applied = b.f.proxyApplied
	if r.Applied == "" {
		r.Applied = "next_boot"
	}
	b.f.proxy[i] = r
	return b.f.proxyOf(i), nil
}

func (b fakeBackend) SuggestAppProxy(ctx context.Context) (*emu.AppProxySuggestion, error) {
	b.f.mu.Lock()
	defer b.f.mu.Unlock()
	return b.f.suggest, b.f.suggestErr
}

func (b fakeBackend) ProbeAppProxy(ctx context.Context, server string, withUDP bool) (*emu.AppProxyProbe, error) {
	b.f.mu.Lock()
	defer b.f.mu.Unlock()
	b.f.probes = append(b.f.probes, fmt.Sprintf("%s udp=%t", server, withUDP))
	if b.f.probeErr != nil {
		return nil, b.f.probeErr
	}
	return &emu.AppProxyProbe{Server: server, HostAddr: "127.0.0.1:7890",
		ProbeResult: appproxy.ProbeResult{Kind: "socks5", UDP: "ok"}, Notes: []string{}}, nil
}

func (b fakeBackend) InstallAPK(ctx context.Context, i int, apkPath string) (*emu.InstallResult, error) {
	data, err := os.ReadFile(apkPath)
	if err != nil {
		return nil, err
	}
	b.f.mu.Lock()
	b.f.installs = append(b.f.installs, fakeInstall{apkPath, string(data)})
	b.f.mu.Unlock()
	return &emu.InstallResult{Index: i, APK: apkPath, Package: "com.example", Output: "Success"}, nil
}

func (b fakeBackend) InstallNewAPK(ctx context.Context, i int, path, pkg string) (*emu.InstallResult, error) {
	res, err := b.InstallAPK(ctx, i, path)
	if err == nil {
		res.Package = pkg
	}
	return res, err
}

// diskCall records one disk call and returns the injected error, if any.
func (b fakeBackend) diskCall(what string, i int) error {
	b.f.mu.Lock()
	defer b.f.mu.Unlock()
	b.f.disk = append(b.f.disk, fmt.Sprintf("%s %d", what, i))
	return b.f.diskErr
}

func (b fakeBackend) DiskDetails(ctx context.Context, i int) (*emu.DiskDetailsResult, error) {
	if err := b.diskCall("details", i); err != nil {
		return nil, err
	}
	onDisk, backingOnDisk := int64(2<<30), int64(1<<30)
	sparse := true
	return &emu.DiskDetailsResult{Index: i, Overlay: `C:\fake\userdata-qemu.img.qcow2`, LogicalBytes: 64 << 30,
		OnDiskBytes: &onDisk, Sparse: &sparse,
		Backing: &emu.DiskFileInfo{Path: `C:\fake\userdata.img`, LogicalBytes: 64 << 30, OnDiskBytes: &backingOnDisk, Sparse: &sparse}}, nil
}

func (b fakeBackend) DiskCompact(ctx context.Context, i int) (*emu.DiskCompactResult, error) {
	if err := b.diskCall("compact", i); err != nil {
		return nil, err
	}
	b.f.mu.Lock()
	gate := b.f.diskGate
	b.f.mu.Unlock()
	if gate != nil {
		select {
		case <-gate:
		case <-ctx.Done():
			return nil, canceledErr(ctx)
		}
	}
	return &emu.DiskCompactResult{Index: i, Overlay: `C:\fake\userdata-qemu.img.qcow2`,
		BeforeOnDiskBytes: 12 << 30, AfterOnDiskBytes: 10 << 30, FreedBytes: 2 << 30}, nil
}

func (b fakeBackend) DiskReclaim(ctx context.Context, i int, opt emu.DiskReclaimOptions) (*emu.DiskReclaimResult, error) {
	if err := b.diskCall("reclaim", i); err != nil {
		return nil, err
	}
	if opt.Progress != nil {
		opt.Progress(emu.Progress{Step: "reclaim_trim", Message: "正在回收磁盘空间"})
	}
	if gate := b.f.diskGate; gate != nil {
		if opt.Progress != nil {
			opt.Progress(emu.Progress{Step: "reclaim_compact", Message: "实例 3 第 5/5 步：正在整理磁盘", Done: 715, Total: 1000})
		}
		select {
		case <-gate:
		case <-ctx.Done():
			return nil, canceledErr(ctx)
		}
	}

	if b.f.reclaim != nil {
		return b.f.reclaim, nil
	}
	return &emu.DiskReclaimResult{Index: i, WasRunning: opt.Yes, Restarted: opt.Yes, Stopped: !opt.Yes,
		TrimConfirmed: true, DiscardMaxBytes: 1 << 31,
		Compact:  &emu.DiskCompactResult{Index: i, Overlay: `C:\fake\userdata-qemu.img.qcow2`, BeforeOnDiskBytes: 12 << 30, AfterOnDiskBytes: 10 << 30, FreedBytes: 2 << 30},
		Warnings: []string{}}, nil
}

func (fakeBackend) AdbRun(context.Context, adb.RunOptions, ...string) adb.Result {
	panic("Windows manager screenshots must use shared memory")
}

func (b fakeBackend) RootInfo() emu.RootInfo { return fakeRoot }

func (fakeBackend) ExportInstance(context.Context, int, string, func(emu.Progress)) (*emu.InstanceArchiveResult, error) {
	return nil, errs.New(errs.Unsupported, "unused by this test backend")
}

func (fakeBackend) ImportInstance(context.Context, string, string, func(emu.Progress)) (*emu.InstanceArchiveResult, error) {
	return nil, errs.New(errs.Unsupported, "unused by this test backend")
}

func (b fakeBackend) Serial(i int) string { return fakePorts.Serial(i) }

// ---- harness -----------------------------------------------------------------------------------------------------

type harness struct {
	t      *testing.T
	s      *server
	ts     *httptest.Server
	f      *fake
	client *http.Client

	mu     sync.Mutex
	opened []string
}

func newHarness(t *testing.T, mod func(*Options)) *harness {
	t.Helper()
	r, err := root.New(testutil.TempDir(t))
	if err != nil {
		t.Fatal(err)
	}
	h := &harness{t: t, f: newFake()}
	h.f.rootDir = r.Dir
	opt := Options{
		Root:       r,
		token:      testToken,
		newBackend: func(l *logx.Logger) backend { return fakeBackend{h.f, l} },
		openPath: func(p string) error {
			h.mu.Lock()
			h.opened = append(h.opened, p)
			h.mu.Unlock()
			return nil
		},
		launch: func(string) (*Window, error) { return nil, errors.New("no windows in tests") },
	}
	if mod != nil {
		mod(&opt)
	}
	s, err := newServer(opt)
	if err != nil {
		t.Fatal(err)
	}
	s.pollEvery = 50 * time.Millisecond
	s.stopWait = 2 * time.Second
	// the rotation watcher would dial the temporary root's adb server port, which defaults to the production one
	// (20050); a test that needs rotations sets its own
	s.readDisplayRotation = func(context.Context, int, string, func(displayRotation)) {}
	s.picturesDir = func() (string, string) { return "", "not in tests" } // never the user's own
	s.downloadsDir = s.picturesDir
	s.desktopDir = s.picturesDir
	s.firewall = func() error { return opt.openPath("firewall") }
	h.s = s
	h.ts = httptest.NewUnstartedServer(s)
	s.port = h.ts.Listener.Addr().(*net.TCPAddr).Port
	if opt.Tray && opt.newTray != nil { // as Run does, before serving
		s.startTray(opt.newTray)
	}
	h.ts.Start()
	go s.pollLoop()
	go s.proxyLoop()
	h.client = &http.Client{
		Timeout:       15 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	t.Cleanup(func() {
		s.cancel()
		s.hub.closeAll()
		s.jobCancel()
		h.ts.Close()
		s.jobs.waitIdle(5 * time.Second)
		s.apps.wg.Wait() // readings of apps still write under the temporary root
	})
	return h
}

type reqOpt func(*http.Request)

func noCookie(r *http.Request) { r.Header.Del("Cookie") }
func withHeader(k, v string) reqOpt {
	return func(r *http.Request) {
		if v == "" {
			r.Header.Del(k)
		} else {
			r.Header.Set(k, v)
		}
	}
}
func withHost(host string) reqOpt { return func(r *http.Request) { r.Host = host } }

// do sends a request with the login cookie and our Origin; body is nil, a raw JSON string, or a value to marshal.
func (h *harness) do(method, path string, body any, opts ...reqOpt) *http.Response {
	h.t.Helper()
	var rd io.Reader
	switch b := body.(type) {
	case nil:
	case string:
		rd = strings.NewReader(b)
	case []byte:
		rd = bytes.NewReader(b)
	default:
		data, err := json.Marshal(b)
		if err != nil {
			h.t.Fatal(err)
		}
		rd = bytes.NewReader(data)
	}
	req, err := http.NewRequest(method, h.ts.URL+path, rd)
	if err != nil {
		h.t.Fatal(err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Cookie", h.s.cookieName()+"="+testToken)
	if method != http.MethodGet {
		req.Header.Set("Origin", h.ts.URL)
	}
	for _, o := range opts {
		o(req)
	}
	resp, err := h.client.Do(req)
	if err != nil {
		h.t.Fatalf("%s %s: %v", method, path, err)
	}
	return resp
}

// expect checks the status and decodes the JSON body into out (when not nil).
func expect(t *testing.T, resp *http.Response, status int, out any) {
	t.Helper()
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != status {
		t.Fatalf("%s %s: status %d, want %d; body %s", resp.Request.Method, resp.Request.URL.Path, resp.StatusCode,
			status, data)
	}
	if out != nil {
		if err := json.Unmarshal(data, out); err != nil {
			t.Fatalf("%s %s: body is not JSON: %v: %s", resp.Request.Method, resp.Request.URL.Path, err, data)
		}
	}
}

type apiError struct {
	Error errorBody `json:"error"`
}

// expectError checks the status and the error code of a JSON error.
func expectError(t *testing.T, resp *http.Response, status int, code string) errorBody {
	t.Helper()
	if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		t.Errorf("error Content-Type %q", ct)
	}
	var e apiError
	expect(t, resp, status, &e)
	if e.Error.Code != code {
		t.Fatalf("error code %q (%s), want %q", e.Error.Code, e.Error.Message, code)
	}
	if e.Error.Message == "" {
		t.Fatalf("error without message: %+v", e.Error)
	}
	return e.Error
}

// waitJob polls GET /api/jobs/{id} until pred holds.
func (h *harness) waitJob(id string, pred func(jobView) bool) jobView {
	h.t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		var v jobView
		expect(h.t, h.do("GET", "/api/jobs/"+id, nil), http.StatusOK, &v)
		if pred(v) {
			return v
		}
		if time.Now().After(deadline) {
			h.t.Fatalf("job %s never reached the expected state; last %+v", id, v)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func stateIs(state string) func(jobView) bool {
	return func(v jobView) bool { return v.State == state }
}

// ---- event stream reader -----------------------------------------------------------------------------------------

type sseEvent struct {
	name string
	data string
}

type sseStream struct {
	t      *testing.T
	resp   *http.Response
	events chan sseEvent
}

func (h *harness) events() *sseStream {
	h.t.Helper()
	resp := h.do("GET", "/api/events", nil)
	if resp.StatusCode != http.StatusOK {
		h.t.Fatalf("events: status %d", resp.StatusCode)
	}
	if ct := resp.Header.Get("Content-Type"); ct != "text/event-stream" {
		h.t.Fatalf("events Content-Type %q", ct)
	}
	st := &sseStream{t: h.t, resp: resp, events: make(chan sseEvent, 1024)}
	go func() {
		defer close(st.events)
		sc := bufio.NewScanner(resp.Body)
		sc.Buffer(make([]byte, 64<<10), 4<<20)
		var ev sseEvent
		for sc.Scan() {
			line := sc.Text()
			switch {
			case line == "":
				if ev.name != "" {
					st.events <- ev
				}
				ev = sseEvent{}
			case strings.HasPrefix(line, "event: "):
				ev.name = strings.TrimPrefix(line, "event: ")
			case strings.HasPrefix(line, "data: "):
				ev.data = strings.TrimPrefix(line, "data: ")
			}
		}
	}()
	h.t.Cleanup(func() { resp.Body.Close() })
	return st
}

func (st *sseStream) close() { st.resp.Body.Close() }

// waitFor returns the first event named name for which pred (given the decoded data) holds.
func waitFor[T any](st *sseStream, name string, pred func(T) bool) T {
	st.t.Helper()
	timeout := time.After(5 * time.Second)
	for {
		select {
		case ev, ok := <-st.events:
			if !ok {
				st.t.Fatalf("event stream ended while waiting for %s", name)
			}
			if ev.name != name {
				continue
			}
			var v T
			if err := json.Unmarshal([]byte(ev.data), &v); err != nil {
				st.t.Fatalf("%s event is not JSON: %v: %s", name, err, ev.data)
			}
			if pred == nil || pred(v) {
				return v
			}
		case <-timeout:
			st.t.Fatalf("no matching %s event within 5 s", name)
		}
	}
}
