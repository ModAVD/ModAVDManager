// Package gameimport imports installed games and their Android data/OBB resources
// from external emulators (MuMu, LDPlayer) or classic ModAVD instances into a target instance.
package gameimport

import (
	"context"
	"fmt"
	"path/filepath"
	"strconv"
	"time"

	"modavd/internal/adb"
	"modavd/internal/avd"
	"modavd/internal/emu/contract"
	"modavd/internal/engine"
	"modavd/internal/errs"
	"modavd/internal/host"
	"modavd/internal/logx"
	"modavd/internal/root"
)

type Progress = contract.Progress

// ImportDurationText and ImportEstimateText alias the shared progress formatters in contract.
func ImportDurationText(seconds float64) string { return contract.ImportDurationText(seconds) }
func ImportEstimateText(seconds float64) string { return contract.ImportEstimateText(seconds) }

const dataSizeSlack = int64(1) << 30

// BootOptions configures a temporary headless start for game import browsing or transfer.
type BootOptions struct {
	Headless bool
	NoBridge bool
}

// StartOutcome is the subset of a start result that game import needs to track and clean up its own boot.
type StartOutcome struct {
	Launched bool
	Qemu     host.Process
	Launcher host.Process
}

// InstanceSummary is the subset of an instance status needed to list local ModAVD import sources.
type InstanceSummary struct {
	Index   int
	Engine  string
	Title   string
	Running bool
	Booted  bool
	AdbPort int
}

// DataSpaceRecord is the last recorded guest data-partition free space snapshot.
type DataSpaceRecord struct {
	SizeGB    int
	FreeBytes int64
	At        int64
}

// Service performs game discovery, size/time estimation, and transfer on one ModAVD root.
type Service struct {
	Root                  *root.Root
	Log                   *logx.Logger
	ADB                   *adb.Client
	WithRuntime           func(r *root.Root) *Service
	Instance              func(i int) (*avd.Instance, error)
	ListInstances         func(ctx context.Context) ([]InstanceSummary, error)
	QemuOf                func(i int) (host.Process, bool, error)
	LockGuestForInstall   func(ctx context.Context, i int) (*host.FileLock, error)
	Start                 func(ctx context.Context, i int, opt BootOptions) (StartOutcome, error)
	StopExpect            func(ctx context.Context, i int, expect host.Process) error
	ReadInstanceEngine    func(i int, action string) (engine.Kind, error)
	RequireBootableEngine func(in *avd.Instance) error
	ReadDataSpace         func(i int) (DataSpaceRecord, bool)
	HostDataBytes         func(dir string, k engine.Kind) int64
	HostDiskFree          func(path string) (uint64, error)
}

// Test hooks mirrored from package emu for unit tests in this package.
var (
	hostDiskFree     = host.DiskFree
	qemuScan         func(indexes []int) map[int]host.Process
	startingQemuWait = 10 * time.Second
	startingQemuPoll = 500 * time.Millisecond
)

func (s *Service) log() *logx.Logger {
	if s != nil && s.Log != nil {
		return s.Log
	}
	return logx.Nop()
}

func (s *Service) withRuntime(r *root.Root) *Service {
	if s.WithRuntime != nil {
		return s.WithRuntime(r)
	}
	c := *s
	c.Root = r
	if s.ADB != nil {
		c.ADB = s.ADB.Derive(c.log(), nil)
		c.ADB.Root = r
	} else {
		c.ADB = adb.New(r, c.log())
	}
	return &c
}

func (s *Service) instance(i int) (*avd.Instance, error) {
	if s.Instance != nil {
		return s.Instance(i)
	}
	if !root.ValidIndex(i) {
		return nil, errs.Newf(errs.InvalidArgument, "实例编号 %d 不可用（只能是 0–9，5 除外）", i)
	}
	return avd.Get(s.Root, i)
}

func (s *Service) listInstances(ctx context.Context) ([]InstanceSummary, error) {
	if s.ListInstances != nil {
		return s.ListInstances(ctx)
	}
	list, err := avd.List(s.Root)
	if err != nil {
		return nil, err
	}
	ports := s.Root.Ports()
	out := make([]InstanceSummary, 0, len(list))
	for _, in := range list {
		eng := ""
		if in.Engine != engine.Classic {
			eng = string(in.Engine)
		}
		_, running, _ := s.qemuOf(in.Index)
		out = append(out, InstanceSummary{
			Index:   in.Index,
			Engine:  eng,
			Title:   in.Title,
			Running: running,
			AdbPort: ports.Adb(in.Index),
		})
	}
	return out, nil
}

func (s *Service) qemuOf(i int) (host.Process, bool, error) {
	if s.QemuOf != nil {
		return s.QemuOf(i)
	}
	if qemuScan != nil {
		p, ok := qemuScan([]int{i})[i]
		return p, ok, nil
	}
	return host.Process{}, false, nil
}

func (s *Service) lockGuestForInstall(ctx context.Context, i int) (*host.FileLock, error) {
	if s.LockGuestForInstall != nil {
		return s.LockGuestForInstall(ctx, i)
	}
	path := filepath.Join(s.Root.AvdHome(), "."+root.AvdName(i)+".guest.lock")
	l, ok, err := host.TryLock(path)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, errs.Newf(errs.Busy, "实例 %d 正在挂驱动补丁，稍后再装", i)
	}
	return l, nil
}

func (s *Service) readInstanceEngine(i int, action string) (engine.Kind, error) {
	if s.ReadInstanceEngine != nil {
		return s.ReadInstanceEngine(i, action)
	}
	v, err := s.Root.ReadMetadata()
	if err != nil {
		return "", errs.Wrap(errs.MetadataUnreadable, err, fmt.Sprintf("读不到实例 %d 的引擎类型，%s", i, action))
	}
	kind, known := engine.Of(v.Obj().Get("instances").Obj().Get(strconv.Itoa(i)).Obj())
	if !known {
		if kind == engine.Unknown {
			return "", errs.Newf(errs.Unsupported,
				"实例 %d 的引擎不明：%s 里 instances.%d.engine 不是可识别的引擎名（只认识 classic 和 next）",
				i, root.MetadataFile, i).
				WithAdvice("把 engine 改成 classic 或 next，或者删掉这个键")
		}
		return "", errs.Newf(errs.Unsupported, "实例 %d 用的是未知引擎 %q（这一版只认识 classic 和 next）", i, kind).
			WithAdvice("升级 ModAVD，或者把 engine 改成 classic 或 next")
	}
	return kind, nil
}

func (s *Service) requireBootableEngine(in *avd.Instance) error {
	if s.RequireBootableEngine != nil {
		return s.RequireBootableEngine(in)
	}
	spec, hostOK := engine.For(in.Engine)
	if spec.Kind == "" {
		return errs.Newf(errs.Unsupported, "实例 %d 用的是未知引擎 %q（这一版只认识 classic 和 next）", in.Index, in.Engine)
	}
	if !hostOK {
		return errs.Newf(errs.Unsupported, "这台电脑上跑不了%s（新引擎第一版只支持 Windows）", spec.Name)
	}
	if in.LegacyNext() {
		return errs.Newf(errs.Unsupported, "实例 %d 是用 0.51 预览版新引擎创建的，当前版本不再支持这个 Android 17 Google APIs 镜像", in.Index).
			WithAdvice("请先备份需要保留的数据，再删除这个实例并新建一个实例。公告见 https://github.com/ModAVD/ModAVD/issues/614")
	}
	if !engine.Offered(spec) {
		return errs.New(errs.Unsupported, "这个引擎还是预览功能，还没有打开").
			WithAdvice("设置环境变量 " + engine.PreviewEnv + "=1 后再试")
	}
	return nil
}

func (s *Service) readDataSpace(i int) (DataSpaceRecord, bool) {
	if s.ReadDataSpace == nil {
		panic("gameimport.Service.ReadDataSpace is required")
	}
	return s.ReadDataSpace(i)
}

func (s *Service) hostDataBytes(dir string, k engine.Kind) int64 {
	if s.HostDataBytes == nil {
		panic("gameimport.Service.HostDataBytes is required")
	}
	return s.HostDataBytes(dir, k)
}

func (s *Service) diskFree(path string) (uint64, error) {
	if s.HostDiskFree != nil {
		return s.HostDiskFree(path)
	}
	return hostDiskFree(path)
}

func gib(b int64) string { return fmt.Sprintf("%.1f GB", float64(b)/(1<<30)) }

func validPackageName(s string) bool {
	if s == "" {
		return false
	}
	for k, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z':
		case k > 0 && (r >= '0' && r <= '9' || r == '_' || r == '.'):
		default:
			return false
		}
	}
	return true
}

func differentBootProcess(old, now host.Process) bool {
	return old.PID != 0 && (old.PID != now.PID || old.Created != 0 && now.Created != 0 && old.Created != now.Created)
}
