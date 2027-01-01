package disk

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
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

const (
	UserdataOverlay    = "userdata-qemu.img.qcow2"
	UserdataBacking    = "userdata-qemu.img"
	UserdataCompactTmp = "userdata-qemu.cmp"

	diskTrimTimeout  = 2 * time.Minute
	diskCheckTimeout = 5 * time.Minute
	DiskInfoTimeout  = time.Minute
	statusAdbTimeout = 5 * time.Second

	// CompactSpaceSlack is the minimum free headroom beyond the rewritten overlay (2 GiB).
	CompactSpaceSlack = 2 << 30

	VDCDiscardMaxPath = "/sys/block/vdc/queue/discard_max_bytes"
	NextDiscardProbe  = `while read -r id parent dev root mount rest; do
    [ "$mount" = /data ] || continue
    block=/sys/dev/block/$dev
    [ ! -f "$block/partition" ] || block=$block/..
    cat "$block/queue/discard_max_bytes"
    exit $?
done < /proc/self/mountinfo
exit 1`

	DamagedDiskAdvice = "modavd disk <id> info 只读取文件头和宿主占用，关机且取得锁后还会运行只读的 qemu-img check 检查 qcow2 元数据；不会修复镜像，也不检查客体文件系统。请保持关机，先备份整个实例目录及其引用的后备镜像；有正常备份时恢复整套镜像，无备份时保留副本和检查输出并联系维护者排查。确认不需要原有数据后，可用 modavd delete <id> --yes 删除，再用 modavd create 新建"
)

// CompactFileSystems are the journaled file systems where durable write-through replace is atomic.
var CompactFileSystems = map[string]bool{"NTFS": true, "REFS": true}

// VolumeFileSystem reads the file system of the volume holding a path; tests replace it.
var VolumeFileSystem = host.VolumeFileSystem

// TrimResult reports a successful trim request, not guest FITRIM completion.
type TrimResult struct {
	Index           int   `json:"index"`
	DiscardMaxBytes int64 `json:"discard_max_bytes"`
}

// InfoResult reports `modavd disk <id> info`.
type InfoResult struct {
	Index            int       `json:"index"`
	Overlay          string    `json:"overlay"`
	Running          bool      `json:"running"`
	NeedsShutdown    bool      `json:"needs_shutdown"`
	LogicalBytes     int64     `json:"logical_bytes,omitempty"`
	OnDiskBytes      *int64    `json:"on_disk_bytes,omitempty"`
	ClusterBytes     int64     `json:"cluster_bytes,omitempty"`
	AllocatedBytes   *int64    `json:"allocated_bytes,omitempty"`
	ReclaimableBytes *int64    `json:"reclaimable_bytes,omitempty"`
	Sparse           *bool     `json:"sparse,omitempty"`
	Backing          *FileInfo `json:"backing,omitempty"`
	Warnings         []string  `json:"warnings,omitempty"`
}

// FileInfo is one data disk file and what it takes on the host.
type FileInfo struct {
	Path         string `json:"path"`
	LogicalBytes int64  `json:"logical_bytes,omitempty"`
	OnDiskBytes  *int64 `json:"on_disk_bytes,omitempty"`
	Sparse       *bool  `json:"sparse,omitempty"`
}

// DetailsResult reports lightweight data disk sizes/sparse flags without taking locks or running qemu-img.
type DetailsResult struct {
	Index        int       `json:"index"`
	Overlay      string    `json:"overlay"`
	LogicalBytes int64     `json:"logical_bytes,omitempty"`
	OnDiskBytes  *int64    `json:"on_disk_bytes,omitempty"`
	Sparse       *bool     `json:"sparse,omitempty"`
	Backing      *FileInfo `json:"backing,omitempty"`
	Warnings     []string  `json:"warnings,omitempty"`
}

// CompactOutcome reports `modavd disk <id> compact`.
type CompactOutcome struct {
	Index                     int    `json:"index"`
	Overlay                   string `json:"overlay"`
	BeforeOnDiskBytes         int64  `json:"before_on_disk_bytes"`
	AfterOnDiskBytes          int64  `json:"after_on_disk_bytes"`
	FreedBytes                int64  `json:"freed_bytes"`
	OnDiskDeltaBytes          int64  `json:"on_disk_delta_bytes"`
	Skipped                   bool   `json:"skipped"`
	EstimatedReclaimableBytes *int64 `json:"estimated_reclaimable_bytes,omitempty"`
	ReclaimThresholdBytes     int64  `json:"reclaim_threshold_bytes"`
}

// Qcow2Header holds the parsed virtual size and cluster size from a qcow2 header.
type Qcow2Header struct {
	VirtualSize int64
	ClusterSize int64
}

// QemuImgCheck holds decoded `qemu-img check --output=json` fields.
type QemuImgCheck struct {
	AllocatedClusters *int64 `json:"allocated-clusters"`
	ImageEndOffset    *int64 `json:"image-end-offset"`
	CheckErrors       int64  `json:"check-errors"`
	Corruptions       int64  `json:"corruptions"`
	TotalClusters     *int64 `json:"total-clusters"`
	Format            string `json:"format"`
	AllocationKnown   bool
}

// QemuImgInfoResult holds decoded `qemu-img info --output=json` fields.
type QemuImgInfoResult struct {
	Format             string            `json:"format"`
	VirtualSize        int64             `json:"virtual-size"`
	BackingFilename    string            `json:"backing-filename"`
	BackingFilenameFmt string            `json:"backing-filename-format"`
	Snapshots          []json.RawMessage `json:"snapshots"`
}

// Service implements disk operations using callbacks into the core manager.
type Service struct {
	Root                  *root.Root
	Log                   *logx.Logger
	RequireLifecycle      func() error
	Instance              func(i int) (*avd.Instance, error)
	StrictEngine          func(in *avd.Instance) (engine.Spec, error)
	RequireDiskEngine     func(in *avd.Instance, op func(engine.DiskOps) bool, what string) (engine.Spec, error)
	RequireDiskInfoEngine func(in *avd.Instance) (engine.Spec, error)
	SharedBacking         func(overlay string) (string, error) // verified relative name, empty for a private disk
	LockPath              func(i int, kind string) string
	CompactBusy           func(i int) error
	TryOperationLock      func(i int, kind string) (*host.FileLock, bool, error)
	QemuRunning           func(i int) (bool, error)
	Initialized           func(i int) bool
	BootCompleted         func(ctx context.Context, i int, timeout time.Duration, reregister bool) bool
	Shell                 func(ctx context.Context, i int, cmd string, timeout time.Duration) adb.Result
	Su                    func(ctx context.Context, i int, cmd string, timeout time.Duration) adb.Result
	PushGuestScript       func(ctx context.Context, i int, name string) (string, bool)
	CreateBoot            func(i int) bool
	BridgeWanted          func(i int, cfg *avd.Ini) bool
}

func (s *Service) log() *logx.Logger {
	if s != nil && s.Log != nil {
		return s.Log
	}
	return logx.Nop()
}

// ParseDiscardMaxBytes reads a decimal integer from sysfs discard_max_bytes output.
func ParseDiscardMaxBytes(out string) (int64, bool) {
	n, err := strconv.ParseInt(strings.TrimSpace(out), 10, 64)
	if err != nil {
		return 0, false
	}
	return n, true
}

// ProbeDiscardMax queries the guest's /data block device discard_max_bytes.
func (s *Service) ProbeDiscardMax(ctx context.Context, i int, kind engine.Kind, timeout time.Duration) (int64, bool) {
	script := "cat " + VDCDiscardMaxPath
	if kind == engine.Next {
		script = NextDiscardProbe
	}
	probe := s.Su(ctx, i, script, timeout)
	if kind == engine.Next && probe.Code != 0 {
		return 0, false
	}
	return ParseDiscardMaxBytes(probe.Out)
}

// RunIdleMaint triggers `sm idle-maint run` as root inside guest i.
func (s *Service) RunIdleMaint(ctx context.Context, i int, timeout time.Duration) adb.Result {
	return s.Su(ctx, i, "sm idle-maint run", timeout)
}

// Trim triggers a guest FITRIM request on /data via vold idle maintenance.
func (s *Service) Trim(ctx context.Context, i int) (*TrimResult, error) {
	if err := s.RequireLifecycle(); err != nil {
		return nil, err
	}
	in, err := s.Instance(i)
	if err != nil {
		return nil, err
	}
	if _, err := s.RequireDiskEngine(in, func(d engine.DiskOps) bool { return d.Trim }, "回收磁盘空间"); err != nil {
		return nil, err
	}
	if running, err := s.QemuRunning(i); err != nil {
		return nil, err
	} else if !running {
		return nil, errs.Newf(errs.Unsupported, "ModAVD 实例 %d 没有在运行，请先开机再回收磁盘空间", i)
	}
	if !s.BootCompleted(ctx, i, statusAdbTimeout, true) {
		if err := contract.CtxErr(ctx); err != nil {
			return nil, err
		}
		return nil, errs.Newf(errs.Unsupported, "ModAVD 实例 %d 还没开机完成，请开机后再回收磁盘空间", i)
	}

	maxBytes, ok := s.ProbeDiscardMax(ctx, i, in.Engine, 0)
	if err := contract.CtxErr(ctx); err != nil {
		return nil, err
	}
	if !ok || maxBytes <= 0 {
		if in.Engine == engine.Next {
			return nil, errs.New(errs.Unsupported, "未能确认此实例的数据盘支持空间回收，本次不能回收")
		}
		return nil, errs.New(errs.Unsupported, "这个模拟器版本不支持回收数据盘空间").
			WithAdvice("请把 ModAVD 更新到带磁盘回收的版本，实例和游戏数据不受影响")
	}

	res := s.RunIdleMaint(ctx, i, diskTrimTimeout)
	if err := contract.CtxErr(ctx); err != nil {
		return nil, err
	}
	if res.Code != 0 {
		return nil, errs.Newf(errs.Internal, "实例 %d 未能开始回收磁盘空间，没能识别原因", i).WithOutput(fmt.Sprintf("idle maintenance (exit %d): %s", res.Code, contract.Tail(res.Out, 300))).WithAdvice("重新启动实例后再试")
	}
	return &TrimResult{Index: i, DiscardMaxBytes: maxBytes}, nil
}

// ParseQcow2Header parses the magic, cluster_bits, and virtual size from the first 32 bytes of a qcow2 image.
func ParseQcow2Header(b []byte) (Qcow2Header, error) {
	if len(b) < 32 {
		return Qcow2Header{}, errs.New(errs.Internal, "数据盘文件太短，无法识别格式")
	}
	if binary.BigEndian.Uint32(b[0:4]) != 0x514649fb {
		return Qcow2Header{}, errs.New(errs.Internal, "数据盘文件不是支持的格式")
	}
	bits := binary.BigEndian.Uint32(b[20:24])
	size := binary.BigEndian.Uint64(b[24:32])
	if bits < 9 || bits > 21 || size > 1<<62 {
		return Qcow2Header{}, errs.New(errs.Internal, "数据盘文件的容量信息无效")
	}
	return Qcow2Header{VirtualSize: int64(size), ClusterSize: int64(1) << bits}, nil
}

// ReadQcow2Header reads and parses the first 32 bytes of path.
func ReadQcow2Header(path string) (Qcow2Header, error) {
	f, err := root.OpenShared(path)
	if err != nil {
		return Qcow2Header{}, errs.Wrap(errs.Internal, err, "无法打开实例的数据盘文件").WithOutput(err.Error())
	}
	defer f.Close()
	buf := make([]byte, 32)
	if _, err := io.ReadFull(f, buf); err != nil {
		return Qcow2Header{}, errs.Wrap(errs.Internal, err, "无法读取数据盘的格式信息").WithOutput(err.Error())
	}
	return ParseQcow2Header(buf)
}

// ParseQemuImgCheck decodes `qemu-img check --output=json`.
func ParseQemuImgCheck(out []byte) (QemuImgCheck, error) {
	var c QemuImgCheck
	start := bytes.IndexByte(out, '{')
	if start < 0 {
		return c, errs.New(errs.Internal, "未能获取数据盘检查结果，没能识别原因").WithOutput(contract.OrText(contract.Tail(string(out), 200), "(empty)"))
	}
	if err := json.NewDecoder(bytes.NewReader(out[start:])).Decode(&c); err != nil {
		return c, errs.Wrap(errs.Internal, err, "数据盘检查结果格式有误，无法读取").WithOutput(fmt.Sprintf("%v\n%s", err, contract.Tail(string(out), 200)))
	}
	c.AllocationKnown = c.AllocatedClusters != nil || (c.TotalClusters != nil && *c.TotalClusters >= 0 && c.Format == "qcow2")
	if c.AllocatedClusters == nil {
		zero := int64(0)
		c.AllocatedClusters = &zero
	} else if *c.AllocatedClusters < 0 {
		return c, errs.New(errs.Internal, "数据盘检查结果有误，已用空间不能为负数").WithOutput(fmt.Sprintf("allocated-clusters: %d", *c.AllocatedClusters))
	}
	return c, nil
}

// RunQemuImgCheck runs `qemu-img check --output=json` on an image.
func (s *Service) RunQemuImgCheck(ctx context.Context, image string) (out []byte, failure string, err error) {
	return s.runQemuImgCheck(ctx, image)
}

func (s *Service) runQemuImgCheck(ctx context.Context, image string) (out []byte, failure string, err error) {
	return s.checkImage(ctx, image, false)
}

func (s *Service) checkImage(ctx context.Context, image string, requireClean bool) (out []byte, failure string, err error) {
	exe, err := s.Root.QemuImgExe()
	if err != nil {
		return nil, "", err
	}
	cctx, cancel := context.WithTimeout(ctx, diskCheckTimeout)
	defer cancel()
	stdout, stderr, state, err := host.RunBound(cctx, exe, "check", "--output=json", image)
	if ctx.Err() != nil {
		return nil, "", errs.Wrap(errs.Canceled, ctx.Err(), "数据盘操作已取消")
	}
	if cctx.Err() == context.DeadlineExceeded {
		return nil, "", errs.Newf(errs.Timeout, "数据盘检查在 %.0f 分钟内未完成", diskCheckTimeout.Minutes())
	}
	if state == nil {
		return nil, "", errs.Wrap(errs.Internal, err, "无法启动数据盘处理工具").WithOutput(err.Error()).WithAdvice("请重新完整解压 ModAVD 安装包后再试")
	}
	code := state.ExitCode()
	if code == 0 || (!requireClean && (code == 2 || code == 3)) {
		return stdout, "", nil
	}
	return nil, fmt.Sprintf("qemu-img check 失败（退出码 %d）: %s", code,
		contract.OrText(contract.Tail(strings.TrimSpace(string(stderr)), 300), "没有输出")), nil
}

// Reclaimable returns max(onDisk - allocated, 0).
func Reclaimable(onDisk, allocated int64) int64 {
	if onDisk > allocated {
		return onDisk - allocated
	}
	return 0
}

func diskFileInfo(path string) (*FileInfo, []string) {
	fi := &FileInfo{Path: path}
	st, err := os.Stat(path)
	if err != nil {
		return fi, []string{"读不到数据盘文件 " + path + "：" + err.Error()}
	}
	fi.LogicalBytes = st.Size()
	var warnings []string
	if n, err := host.AllocatedFileBytes(path); err != nil {
		warnings = append(warnings, "读不到数据盘文件的宿主占用："+err.Error())
	} else {
		fi.OnDiskBytes = new(int64(n))
	}
	if sparse, err := host.IsSparseFile(path); err != nil {
		warnings = append(warnings, "读不到数据盘文件的稀疏属性："+err.Error())
	} else {
		fi.Sparse = &sparse
	}
	return fi, warnings
}

// Only the manager can validate a shared object. Never follow a name read
// directly from an image header or guess a local backing on a failed check.
func (s *Service) nextBacking(overlay string, spec engine.Spec) (name, format string, err error) {
	if s.SharedBacking != nil {
		name, err = s.SharedBacking(overlay)
		if err != nil {
			return "", "", err
		}
		if name != "" {
			return name, "qcow2", nil
		}
	}
	return spec.DataDiskBacking(), "raw", nil
}

func (s *Service) nextBackingInfo(overlay string, spec engine.Spec) (*FileInfo, []string, bool) {
	name, format, err := s.nextBacking(overlay, spec)
	if err != nil {
		return nil, []string{err.Error()}, false
	}
	file, warnings := diskFileInfo(filepath.Join(filepath.Dir(overlay), filepath.FromSlash(name)))
	return file, warnings, format == "qcow2"
}

// Info reports instance i's data disk sizes and (when offline and locked) qemu-img check allocation.
func (s *Service) Info(ctx context.Context, i int) (*InfoResult, error) {
	if err := s.RequireLifecycle(); err != nil {
		return nil, err
	}
	in, err := s.Instance(i)
	if err != nil {
		return nil, err
	}
	spec, err := s.RequireDiskInfoEngine(in)
	if err != nil {
		return nil, err
	}
	overlay := filepath.Join(in.Dir, spec.DataDiskOverlay())
	if !contract.RegularFile(overlay) {
		return nil, errs.Newf(errs.NotFound, "未找到实例 %d 的数据盘文件", i).WithOutput(overlay).
			WithAdvice("实例还没开过机，或数据盘不是这种格式")
	}
	if err := contract.CtxErr(ctx); err != nil {
		return nil, err
	}
	res := &InfoResult{Index: i, Overlay: overlay}
	startLock, locked, lockErr := s.TryOperationLock(i, "start")
	defer startLock.Unlock()
	if lockErr != nil {
		res.Warnings = append(res.Warnings, lockErr.Error()+"；仅报告当前可读取的文件头和宿主占用，未运行 qemu-img check")
	} else if !locked {
		res.NeedsShutdown = true
		res.Warnings = append(res.Warnings, "实例启动锁被占用，可能正在启动或更新；仅报告当前可读取的文件头和宿主占用，未运行 qemu-img check")
	}
	running, err := s.QemuRunning(i)
	if err != nil {
		return nil, err
	}
	res.Running = running
	if running {
		res.NeedsShutdown = true
		res.Warnings = append(res.Warnings, "实例在运行：已分配和可回收的大小要关机后才能算")
	}

	if onDisk, err := host.AllocatedFileBytes(overlay); err != nil {
		res.Warnings = append(res.Warnings, "读不到数据盘的宿主占用："+err.Error())
	} else {
		res.OnDiskBytes = new(int64(onDisk))
	}
	hdr, herr := ReadQcow2Header(overlay)
	if herr != nil {
		res.Warnings = append(res.Warnings, herr.Error())
	} else {
		res.LogicalBytes, res.ClusterBytes = hdr.VirtualSize, hdr.ClusterSize
	}
	shared := false
	if spec.Kind == engine.Next {
		if sparse, err := host.IsSparseFile(overlay); err != nil {
			res.Warnings = append(res.Warnings, "读不到覆盖层的稀疏属性："+err.Error())
		} else {
			res.Sparse = &sparse
		}
		var warnings []string
		res.Backing, warnings, shared = s.nextBackingInfo(overlay, spec)
		res.Warnings = append(res.Warnings, warnings...)
		if res.Backing == nil {
			return res, nil
		}
	}
	if !locked || running || herr != nil {
		return res, nil
	}

	out, failure, err := s.runQemuImgCheck(ctx, overlay)
	if err != nil {
		return nil, err
	}
	if failure != "" {
		res.Warnings = append(res.Warnings, "算不出已分配和可回收的大小："+failure)
		return res, nil
	}
	chk, err := ParseQemuImgCheck(out)
	if err != nil {
		return nil, err
	}
	if chk.CheckErrors > 0 || chk.Corruptions > 0 {
		res.Warnings = append(res.Warnings, "数据盘镜像检查发现错误，已分配和可回收的大小不可信，已省略。"+DamagedDiskAdvice)
		return res, nil
	}
	if res.ClusterBytes == 0 {
		return nil, errs.New(errs.Internal, "无法确定数据盘的空间分配单位")
	}
	alloc := *chk.AllocatedClusters * res.ClusterBytes
	res.AllocatedBytes = &alloc
	if res.OnDiskBytes != nil && !shared {
		rec := Reclaimable(*res.OnDiskBytes, alloc)
		res.ReclaimableBytes = &rec
	}
	return res, nil
}

// Details reports lock-free header and host file attributes for the instance details page.
func (s *Service) Details(ctx context.Context, i int) (*DetailsResult, error) {
	if err := s.RequireLifecycle(); err != nil {
		return nil, err
	}
	in, err := s.Instance(i)
	if err != nil {
		return nil, err
	}
	spec, err := s.RequireDiskInfoEngine(in)
	if err != nil {
		return nil, err
	}
	overlay := filepath.Join(in.Dir, spec.DataDiskOverlay())
	if !contract.RegularFile(overlay) {
		return nil, errs.Newf(errs.NotFound, "未找到实例 %d 的数据盘文件", i).WithOutput(overlay).
			WithAdvice("实例还没开过机，或数据盘不是这种格式")
	}
	if err := contract.CtxErr(ctx); err != nil {
		return nil, err
	}
	res := &DetailsResult{Index: i, Overlay: overlay}
	if onDisk, err := host.AllocatedFileBytes(overlay); err != nil {
		res.Warnings = append(res.Warnings, "读不到数据盘的宿主占用："+err.Error())
	} else {
		res.OnDiskBytes = new(int64(onDisk))
	}
	hdr, herr := ReadQcow2Header(overlay)
	if herr != nil {
		res.Warnings = append(res.Warnings, herr.Error())
	} else {
		res.LogicalBytes = hdr.VirtualSize
	}
	if sparse, err := host.IsSparseFile(overlay); err != nil {
		res.Warnings = append(res.Warnings, "读不到覆盖层的稀疏属性："+err.Error())
	} else {
		res.Sparse = &sparse
	}
	if spec.Kind == engine.Next {
		backing, warnings, _ := s.nextBackingInfo(overlay, spec)
		res.Backing = backing
		res.Warnings = append(res.Warnings, warnings...)
	}
	return res, nil
}

// RequireCompactFS refuses volumes where atomic durable replace is unsupported.
func RequireCompactFS(overlay string) error {
	return requireReplaceFS(overlay, false)
}

// RequireSharedFS uses the same durable replacement rules as compact.
func RequireSharedFS(overlay string) error {
	return requireReplaceFS(overlay, true)
}

func requireReplaceFS(overlay string, sharing bool) error {
	fs, err := VolumeFileSystem(overlay)
	if err != nil {
		return err
	}
	if root.CurrentPlatform().MirrorOS == "macos" {
		if !strings.EqualFold(fs, "APFS") {
			if sharing {
				return errs.Newf(errs.Unsupported, "数据盘所在卷是 %s，macOS 只能在 APFS 卷上更改数据盘共享状态", fs)
			}
			return errs.Newf(errs.Unsupported, "数据盘所在卷是 %s，macOS 只能在 APFS 卷上整理磁盘", fs).
				WithAdvice("请先备份数据，再将实例放到 APFS 卷上整理")
		}
		return nil
	}
	if !CompactFileSystems[strings.ToUpper(fs)] {
		if sharing {
			return errs.Newf(errs.Unsupported, "数据盘所在卷是 %s，只能在 NTFS 或 ReFS 卷上更改数据盘共享状态", fs)
		}
		return errs.Newf(errs.Unsupported, "数据盘所在卷是 %s，只能在 NTFS 或 ReFS 卷上整理磁盘", fs).
			WithAdvice("在这种文件系统上换文件不是原子操作，中途断电可能丢数据；请把实例放到 NTFS 卷上再整理")
	}
	return nil
}

// LockInstanceForCompact acquires all instance operation locks required for compact.
func (s *Service) LockInstanceForCompact(i int) (func(), error) {
	return s.lockInstanceForCompact(i)
}

func (s *Service) lockInstanceForCompact(i int) (func(), error) {
	kinds := []struct{ kind, what string }{
		{"disk", "正在整理磁盘"},
		{"start", "正在启动"},
		{"stop", "正在关闭"},
		{"bridge", "正在装卸执行桥"},
		{"create", "正在新建"},
	}
	var locks []*host.FileLock
	unlock := func() {
		for k := len(locks) - 1; k >= 0; k-- {
			locks[k].Unlock()
		}
	}
	for _, kw := range kinds {
		path := s.LockPath(i, kw.kind)
		var l *host.FileLock
		var ok bool
		var err error
		if kw.kind == "disk" {
			l, ok, err = host.Lock(path, 100*time.Millisecond)
		} else {
			l, ok, err = host.TryLock(path)
		}
		if err != nil {
			unlock()
			return nil, errs.Wrap(errs.Internal, err, "无法开始整理数据盘").WithOutput(fmt.Sprintf("%s: %v", path, err))
		}
		if !ok {
			unlock()
			if kw.kind == "disk" {
				if err := s.CompactBusy(i); err != nil {
					return nil, err
				}
				return nil, errs.WithDetails(errs.Newf(errs.Busy, "ModAVD 实例 %d 的磁盘状态正在读取，请稍后再整理", i), map[string]string{errs.Reason: "locked", errs.Lock: "disk"})
			}
			return nil, errs.WithDetails(errs.Newf(errs.Busy, "ModAVD 实例 %d %s，无法整理磁盘", i, kw.what), map[string]string{errs.Reason: "locked", errs.Lock: kw.kind})
		}
		locks = append(locks, l)
	}
	return unlock, nil
}

// RunQemuImg executes qemu-img with a bounded timeout.
func (s *Service) RunQemuImg(ctx context.Context, timeout time.Duration, args ...string) (stdout, stderr []byte, code int, err error) {
	return s.runQemuImg(ctx, timeout, args...)
}

func (s *Service) runQemuImg(ctx context.Context, timeout time.Duration, args ...string) (stdout, stderr []byte, code int, err error) {
	exe, err := s.Root.QemuImgExe()
	if err != nil {
		return nil, nil, 0, err
	}
	cctx, cancel := QemuImgContext(ctx, timeout)
	defer cancel()
	so, se, state, runErr := host.RunBound(cctx, exe, args...)
	if ctx.Err() != nil {
		return nil, nil, 0, errs.Wrap(errs.Canceled, ctx.Err(), "数据盘操作已取消")
	}
	if cctx.Err() == context.DeadlineExceeded {
		return nil, nil, 0, errs.Newf(errs.Timeout, "数据盘操作在 %s内未完成", QemuImgTimeoutText(timeout)).WithOutput("qemu-img " + args[0])
	}
	if state == nil {
		return nil, nil, 0, errs.Wrap(errs.Internal, runErr, "无法启动数据盘处理工具").WithOutput(runErr.Error()).WithAdvice("请重新完整解压 ModAVD 安装包后再试")
	}
	return so, se, state.ExitCode(), nil
}

// QemuImgFail formats the most informative error snippet from qemu-img output.
func QemuImgFail(stdout, stderr []byte) string { return qemuImgFail(stdout, stderr) }

func qemuImgFail(stdout, stderr []byte) string {
	return contract.OrText(contract.Tail(strings.TrimSpace(string(stderr)), 300),
		contract.OrText(contract.Tail(strings.TrimSpace(string(stdout)), 300), "没有输出"))
}

// QemuImgInfo runs `qemu-img info --output=json` on an image.
func (s *Service) QemuImgInfo(ctx context.Context, image string) (*QemuImgInfoResult, error) {
	return s.qemuImgInfo(ctx, image)
}

func (s *Service) qemuImgInfo(ctx context.Context, image string) (*QemuImgInfoResult, error) {
	so, se, code, err := s.runQemuImg(ctx, DiskInfoTimeout, "info", "--output=json", image)
	if err != nil {
		return nil, err
	}
	if code != 0 {
		return nil, errs.New(errs.Internal, "无法读取实例的磁盘信息，没能识别原因").WithOutput(fmt.Sprintf("qemu-img info (exit %d): %s", code, qemuImgFail(so, se)))
	}
	return DecodeQemuImgInfo(so)
}

// DecodeQemuImgInfo decodes `qemu-img info --output=json`.
func DecodeQemuImgInfo(so []byte) (*QemuImgInfoResult, error) {
	start := bytes.IndexByte(so, '{')
	if start < 0 {
		return nil, errs.New(errs.Internal, "没有收到可识别的数据盘信息").WithOutput(contract.OrText(contract.Tail(string(so), 200), "(empty)"))
	}
	var r QemuImgInfoResult
	if err := json.NewDecoder(bytes.NewReader(so[start:])).Decode(&r); err != nil {
		return nil, errs.Wrap(errs.Internal, err, "数据盘信息格式有误，无法读取").WithOutput(fmt.Sprintf("%v\n%s", err, contract.Tail(string(so), 200)))
	}
	return &r, nil
}

func (s *Service) verifyNextBacking(ctx context.Context, tmp, backing string, growing bool) error {
	so, se, code, err := s.runQemuImg(ctx, DiskInfoTimeout, "info", "--backing-chain", "--output=json", tmp)
	if err != nil {
		return err
	}
	if code != 0 {
		return errs.New(errs.Internal, "无法检查数据盘副本，原盘未动，没能识别原因").WithOutput(fmt.Sprintf("qemu-img info (exit %d): %s", code, qemuImgFail(so, se)))
	}
	var chain []QemuImgInfoResult
	if json.Unmarshal(so, &chain) != nil || len(chain) != 2 || chain[0].Format != "qcow2" ||
		chain[0].BackingFilename != backing || chain[0].BackingFilenameFmt != "raw" || chain[1].Format != "raw" {
		if growing {
			return errs.New(errs.Internal, "无法确认扩容后的副本是否使用了正确的基础磁盘，原盘未动").WithOutput(fmt.Sprintf("expected raw backing: %s\n%s", backing, contract.Tail(string(so), 300)))
		}
		return errs.New(errs.Internal, "无法确认整理后的副本是否使用了正确的基础磁盘，原盘未动").WithOutput(fmt.Sprintf("expected raw backing: %s\n%s", backing, contract.Tail(string(so), 300)))
	}
	return nil
}

func (s *Service) verifyCompacted(ctx context.Context, orig, tmp string, spec engine.Spec, growing bool) error {
	out, failure, err := s.checkImage(ctx, tmp, spec.Kind == engine.Next)
	if err != nil {
		return err
	}
	if failure != "" {
		if growing {
			return errs.New(errs.Internal, "扩容后的副本未通过检查，原盘未动").WithOutput(failure)
		}
		return errs.New(errs.Internal, "整理后的副本未通过检查，原盘未动").WithOutput(failure)
	}
	chk, err := ParseQemuImgCheck(out)
	if err != nil {
		return err
	}
	if chk.CheckErrors > 0 || chk.Corruptions > 0 {
		if growing {
			return errs.Newf(errs.Internal, "扩容副本有 %d 处检查错误、%d 处损坏，原盘未动", chk.CheckErrors, chk.Corruptions)
		}
		return errs.Newf(errs.Internal, "整理后的数据盘有 %d 处检查错误、%d 处损坏，放弃替换，原盘未动",
			chk.CheckErrors, chk.Corruptions)
	}
	if spec.Kind == engine.Next {
		if err := s.verifyNextBacking(ctx, tmp, spec.DataDiskBacking(), growing); err != nil {
			return err
		}
	}
	equal, err := s.compareEqual(ctx, orig, tmp)
	if err != nil {
		return err
	}
	if !equal {
		if growing {
			return errs.New(errs.Internal, "扩容副本与原数据盘的内容不一致，原盘未动")
		}
		return errs.New(errs.Internal, "整理前后的数据盘内容对不上，放弃替换，原盘未动")
	}
	return nil
}

// CompareEqual reports whether two disk images have identical guest contents.
func (s *Service) CompareEqual(ctx context.Context, a, b string) (bool, error) {
	return s.compareEqual(ctx, a, b)
}

func (s *Service) compareEqual(ctx context.Context, a, b string) (bool, error) {
	var virtual int64
	ah, ae := ReadQcow2Header(a)
	bh, be := ReadQcow2Header(b)
	if ae == nil && be == nil {
		virtual = max(ah.VirtualSize, bh.VirtualSize)
	}
	so, se, code, err := s.runQemuImg(ctx, CompactTimeout(virtual, 0, 0, 2, 20*time.Minute), "compare", a, b)
	if err != nil {
		return false, err
	}
	switch code {
	case 0:
		return true, nil
	case 1:
		return false, nil
	default:
		return false, errs.New(errs.Internal, "无法核对原盘与副本的内容，没能识别原因").WithOutput(fmt.Sprintf("qemu-img compare (exit %d): %s", code, qemuImgFail(so, se)))
	}
}

// SyncFile flushes the file's pending writes to disk.
func SyncFile(path string) error { return syncFile(path) }

// syncFile flushes the file's pending writes to disk (FlushFileBuffers on Windows).
func syncFile(path string) error {
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		return err
	}
	serr := f.Sync()
	if cerr := f.Close(); serr == nil {
		serr = cerr
	}
	return serr
}

func (s *Service) probeCompactAllocated(ctx context.Context, overlay string, clusterBytes int64, requireClean, growing bool) (*int64, error) {
	var out []byte
	var failure string
	var err error
	if growing {
		var stderr []byte
		var code int
		out, stderr, code, err = s.runQemuImg(ctx, diskCheckTimeout, "check", "--output=json", overlay)
		if err == nil && code == 2 {
			return nil, nextGrowthUnsafeDisk(errs.New(errs.Internal, "原数据盘镜像损坏，不能扩容或开机").WithAdvice(DamagedDiskAdvice))
		}
		if err == nil && code != 0 {
			failure = fmt.Sprintf("qemu-img check 失败（退出码 %d）: %s", code, qemuImgFail(out, stderr))
		}
	} else {
		out, failure, err = s.checkImage(ctx, overlay, requireClean)
	}
	if err != nil {
		return nil, err
	}
	if failure != "" {
		if growing {
			return nil, errs.New(errs.Internal, "数据盘没有通过扩容前的检查，原盘未动").WithOutput(failure)
		}
		return nil, errs.New(errs.Internal, "数据盘没有通过检查，本次没有整理").WithOutput(failure)
	}
	chk, err := ParseQemuImgCheck(out)
	if err != nil {
		return nil, err
	}
	if chk.CheckErrors > 0 || chk.Corruptions > 0 {
		if growing {
			return nil, nextGrowthUnsafeDisk(errs.Newf(errs.Unsupported, "原数据盘镜像有 %d 处检查错误、%d 处损坏，不能扩容或开机",
				chk.CheckErrors, chk.Corruptions).WithAdvice(DamagedDiskAdvice))
		}
		return nil, errs.Newf(errs.Unsupported,
			"数据盘镜像有 %d 处检查错误、%d 处损坏，先修复再整理", chk.CheckErrors, chk.Corruptions).
			WithAdvice(DamagedDiskAdvice)
	}
	if !chk.AllocationKnown {
		return nil, nil
	}
	allocated, err := CheckedCompactAllocation(*chk.AllocatedClusters, clusterBytes)
	if err != nil {
		if growing {
			return nil, errs.Wrap(errs.Internal, err, "数据盘已分配大小不合理，不能扩容")
		}
		return nil, err
	}
	return &allocated, nil
}

// CompactHostBytes returns the host disk allocation of path as int64.
func CompactHostBytes(path string) (int64, error) {
	n, err := host.AllocatedFileBytes(path)
	if err != nil {
		return 0, err
	}
	if n > math.MaxInt64 {
		return 0, errs.New(errs.Internal, "无法计算数据盘在电脑上占用的空间，不能整理")
	}
	return int64(n), nil
}

func (s *Service) clearStrayCompactTmp(tmp string) error {
	if err := CheckCompactRecovery(tmp); err != nil {
		return err
	}
	if _, err := os.Lstat(tmp); err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return errs.Wrap(errs.Internal, err, "无法检查磁盘整理留下的临时文件").WithOutput(err.Error())
	}
	s.log().Infof("删除上次整理遗留的临时文件（数据盘是完整的原盘，未受影响）：%s", tmp)
	return removeCompactTmp(tmp)
}

func removeCompactTmp(tmp string) error {
	if err := os.Remove(tmp); err != nil && !os.IsNotExist(err) {
		return errs.Wrap(errs.Internal, err, "无法清理磁盘整理留下的临时文件").WithOutput(err.Error())
	}
	return nil
}

// Compact offline-compacts instance i's data disk overlay, optionally reporting progress.
func (s *Service) Compact(ctx context.Context, i int, progress func(contract.Progress)) (*CompactOutcome, error) {
	if err := s.RequireLifecycle(); err != nil {
		return nil, err
	}
	in, err := s.Instance(i)
	if err != nil {
		return nil, err
	}
	spec, err := s.RequireDiskEngine(in, func(d engine.DiskOps) bool { return d.Compact }, "整理磁盘")
	if err != nil {
		return nil, err
	}
	overlay := filepath.Join(in.Dir, spec.DataDiskOverlay())
	st, err := os.Lstat(overlay)
	if err != nil && !os.IsNotExist(err) {
		return nil, errs.Wrap(errs.Internal, err, "无法查看实例的数据盘文件").WithOutput(fmt.Sprintf("%s: %v", overlay, err))
	}
	if err == nil {
		if err := CheckCompactOverlayLinks(overlay, st); err != nil {
			return nil, err
		}
	}
	if err != nil || !st.Mode().IsRegular() {
		return nil, errs.Newf(errs.NotFound, "未找到实例 %d 的数据盘文件", i).WithOutput(overlay).
			WithAdvice("实例还没开过机，或数据盘不是这种格式")
	}
	if err := RequireCompactFS(overlay); err != nil {
		return nil, err
	}
	unlock, err := s.lockInstanceForCompact(i)
	if err != nil {
		return nil, err
	}
	defer unlock()
	if running, err := s.QemuRunning(i); err != nil {
		return nil, err
	} else if running {
		return nil, errs.WithDetails(errs.Newf(errs.Busy, "ModAVD 实例 %d 未关闭，无法整理磁盘", i).
			WithAdvice(fmt.Sprintf("请先正常关闭实例 %d，再整理磁盘", i)), map[string]string{errs.Reason: "running"})
	}
	return s.rewriteDataDisk(ctx, in, spec, st, 0, false, progress)
}

// DetachFirst is used by operations that rewrite or export a local chain.
func DetachFirst(i int) error {
	return errs.New(errs.Unsupported, "此操作需要独立数据盘").WithAdvice(fmt.Sprintf("关机后运行 modavd disk %d detach，再重试", i))
}

func (s *Service) requirePrivate(i int, overlay string) error {
	if s.SharedBacking != nil {
		if name, err := s.SharedBacking(overlay); err != nil {
			return err
		} else if name != "" {
			return DetachFirst(i)
		}
	}
	return nil
}

func (s *Service) rewriteDataDisk(ctx context.Context, in *avd.Instance, spec engine.Spec, st os.FileInfo, growTo int64, checkOnly bool, progress func(contract.Progress)) (*CompactOutcome, error) {
	i := in.Index
	overlay := filepath.Join(in.Dir, spec.DataDiskOverlay())
	growing := growTo > 0
	if err := contract.CtxErr(ctx); err != nil {
		return nil, err
	}
	// A pending detach may already have installed a local layer. Check
	// under the lifecycle locks before compact touches it. Growth checks
	// earlier because a mode change can skip the rewrite entirely.
	if !growing {
		if err := s.requirePrivate(i, overlay); err != nil {
			return nil, err
		}
	}

	var original *os.File
	if !growing && root.CurrentPlatform().Windows() {
		var err error
		original, err = host.OpenStableRead(overlay)
		if err != nil {
			return nil, errs.Wrap(errs.Busy, err, "无法查看实例的数据盘文件").WithOutput(err.Error())
		}
		defer original.Close()
		// File.Stat binds the Windows file ID now. Lstat may fetch it by path only at SameFile.
		st, err = original.Stat()
		if err != nil {
			return nil, errs.Wrap(errs.Internal, err, "无法查看实例的数据盘文件").WithOutput(err.Error())
		}
		if err := CheckCompactOverlayLinks(overlay, st); err != nil {
			return nil, err
		}
	}
	info, err := s.qemuImgInfo(ctx, overlay)
	if err != nil {
		return nil, err
	}
	if len(info.Snapshots) > 0 {
		if growing {
			return nil, errs.Newf(errs.Unsupported, "数据盘有 %d 个内部快照，不能扩容", len(info.Snapshots)).
				WithAdvice("先删掉快照再扩容")
		}
		return nil, errs.Newf(errs.Unsupported, "数据盘里有 %d 个内部快照，整理磁盘会丢掉它们", len(info.Snapshots)).
			WithAdvice("先删掉快照再整理")
	}
	if DirHasEntries(filepath.Join(in.Dir, "snapshots")) {
		if growing {
			return nil, errs.New(errs.Unsupported, "实例有内存快照，不能扩容数据盘").
				WithAdvice("先删掉快照再扩容")
		}
		return nil, errs.New(errs.Unsupported, "实例保留了内存快照，不能安全整理数据盘").
			WithAdvice("先删掉快照再整理")
	}
	if info.BackingFilename == "" {
		if growing {
			return nil, errs.New(errs.Unsupported, "无法确认原数据盘所依赖的基础磁盘，原盘未动")
		}
		return nil, errs.New(errs.Unsupported, "数据盘未引用基础磁盘，为避免复制整个磁盘，本次不整理")
	}
	if info.BackingFilenameFmt == "" {
		if growing {
			return nil, errs.New(errs.Unsupported, "无法确认原数据盘所依赖的基础磁盘，原盘未动")
		}
		return nil, errs.New(errs.Unsupported, "无法确定基础磁盘的格式，本次不整理")
	}
	if strings.Contains(strings.ToLower(info.BackingFilename), contract.SharedDiskPool) {
		return nil, DetachFirst(i)
	}
	backingName := filepath.Base(info.BackingFilename)
	next := spec.Kind == engine.Next
	if next {
		backingName = spec.DataDiskBacking()
		if info.BackingFilename != backingName || info.BackingFilenameFmt != "raw" || !contract.RegularFile(filepath.Join(in.Dir, backingName)) {
			if growing {
				return nil, errs.New(errs.Unsupported, "无法确认原数据盘所依赖的基础磁盘，原盘未动")
			}
			return nil, errs.New(errs.Unsupported, "无法确认数据盘使用了正确的基础磁盘，不能整理").WithOutput(fmt.Sprintf("expected raw backing: %s", backingName))
		}
	}

	before, err := CompactHostBytes(overlay)
	if err != nil {
		return nil, err
	}

	tmp := CompactTempPath(in, spec)
	if !checkOnly {
		var err error
		if growing {
			err = s.clearStaleNextGrowCopy(tmp, backingName, st)
		} else {
			err = s.clearStrayCompactTmp(tmp)
		}
		if err != nil {
			return nil, err
		}
	}

	hdr, err := ReadQcow2Header(overlay)
	if err != nil {
		return nil, err
	}
	if growTo != 0 && (!next || info.Format != "qcow2" || info.VirtualSize != hdr.VirtualSize ||
		hdr.VirtualSize <= 0 || hdr.VirtualSize >= growTo || growTo > avd.MaxDataPartitionGB<<30) {
		return nil, errs.New(errs.Unsupported, "数据盘格式或容量不符合扩容条件，原盘未动")
	}
	allocated, err := s.probeCompactAllocated(ctx, overlay, hdr.ClusterSize, next, growing)
	if err != nil {
		return nil, err
	}
	estimate, threshold := CompactBenefit(before, allocated)
	if err := contract.CtxErr(ctx); err != nil {
		return nil, err
	}
	if growTo == 0 {
		if estimate != nil && *estimate < threshold {
			s.log().Infof("ModAVD 实例 %d 预计可回收 %d 字节，低于 %d 字节，跳过磁盘重写", i, *estimate, threshold)
			return CompactResult(i, overlay, before, before, estimate, threshold, true), nil
		}
	}
	workAllocated := hdr.VirtualSize
	if allocated != nil {
		workAllocated = *allocated
	}
	free, err := HostDiskFree(in.Dir)
	if err != nil {
		return nil, err
	}
	need, err := CompactRequiredSpace(workAllocated)
	if err != nil {
		if growing {
			return nil, errs.Wrap(errs.Unsupported, err, "无法计算这次扩容需要的磁盘空间")
		}
		return nil, err
	}
	if checkOnly && growing && free < uint64(need) && TrustedNextGrowthDir(in.Dir, avd.Dir(s.Root, i)) &&
		NextGrowthSource(in, spec, overlay, hdr) == nil {
		if owned, _ := StaleNextGrowCopy(tmp, backingName, st); owned {
			if n, err := CompactHostBytes(tmp); err == nil {
				free += uint64(n)
			}
		}
	}
	if free < uint64(need) {
		if growing {
			return nil, errs.WithBootResult(
				errs.Newf(errs.PrecheckFailed, "扩容需要电脑上约 %s 空间，现在只剩 %s，请再腾出约 %s",
					GiB(need), GiB(int64(free)), GiB(need-int64(free))),
				errs.BootResultPrecheckDisk)
		}
		return nil, errs.Newf(errs.Unsupported,
			"整理数据盘需要约 %s 空间，电脑磁盘只剩 %s，请再腾出约 %s",
			GiB(need), GiB(int64(free)), GiB(need-int64(free))).WithOutput(in.Dir).
			WithAdvice("整理会先写一份新的数据盘，空间不够会写满磁盘、拖累同一个磁盘上开着的其他实例")
	}

	if checkOnly {
		return nil, nil
	}
	budget := CompactTimeout(hdr.VirtualSize, workAllocated, before, 3, 30*time.Minute)
	stopProgress := WatchCompact(tmp, workAllocated, progress)
	so, se, code, err := s.runQemuImg(ctx, budget, "convert",
		"-O", "qcow2", "-B", backingName, "-o", "backing_fmt="+info.BackingFilenameFmt, overlay, tmp)
	stopProgress()
	if err != nil {
		_ = os.Remove(tmp)
		return nil, err
	}
	if code != 0 {
		_ = os.Remove(tmp)
		return nil, errs.Newf(errs.Internal, "实例 %d 的数据盘副本未能创建完成，原盘未动，没能识别原因", i).WithOutput(fmt.Sprintf("qemu-img convert (exit %d): %s", code, qemuImgFail(so, se)))
	}

	if progress != nil {
		progress(contract.Progress{Done: CompactConverted, Total: contract.ProgressTotal})
	}
	if next {
		if err := s.prepareNextCopy(ctx, tmp, hdr.VirtualSize, growTo); err != nil {
			_ = os.Remove(tmp)
			return nil, err
		}
	}
	var copyInfo os.FileInfo
	if original != nil {
		if err := syncFile(tmp); err != nil {
			_ = os.Remove(tmp)
			return nil, errs.Wrap(errs.Internal, err, "无法确认整理后的数据盘已保存")
		}
		copyInfo, err = compactFileInfo(tmp)
		if err != nil {
			return nil, err
		}
	}
	if err := s.verifyCompacted(ctx, overlay, tmp, spec, growing); err != nil {
		_ = os.Remove(tmp)
		return nil, err
	}
	if progress != nil {
		progress(contract.Progress{Done: 980, Total: contract.ProgressTotal})
	}
	var after int64
	if original != nil {
		_ = original.Close()
		after, err = replaceCompacted(ctx, overlay, st, tmp, copyInfo)
		if errs.DetailsOf(err)[errs.Reason] == CompactImageChanged {
			return nil, preserveCompactCopy(tmp, err)
		}
	} else {
		if err := syncFile(tmp); err != nil {
			_ = os.Remove(tmp)
			if growing {
				return nil, errs.Wrap(errs.Internal, err, "无法确认扩容后的副本已保存，原盘未动")
			}
			return nil, errs.Wrap(errs.Internal, err, "无法确认整理后的数据盘已保存")
		}
		after, err = CompactHostBytes(tmp)
		if err != nil {
			_ = os.Remove(tmp)
			return nil, err
		}
		if err := contract.CtxErr(ctx); err != nil {
			_ = os.Remove(tmp)
			return nil, err
		}
		current, statErr := os.Lstat(overlay)
		if statErr != nil || !os.SameFile(st, current) || current.Size() != st.Size() || !current.ModTime().Equal(st.ModTime()) {
			_ = os.Remove(tmp)
			if growing {
				return nil, errs.New(errs.Busy, "扩容期间原数据盘已变化，未继续开机")
			}
			return nil, errs.New(errs.Busy, "整理期间原数据盘已变化，保留原盘，未替换")
		}
		if err := CheckCompactOverlayLinks(overlay, current); err != nil {
			_ = os.Remove(tmp)
			return nil, err
		}
		err = host.ReplaceFileDurable(tmp, overlay)
	}
	if err != nil {
		_ = os.Remove(tmp)
		return nil, err
	}

	if growTo != 0 {
		s.log().Infof("实例 %d 数据盘容量已从 %s 扩到 %s，开机后核对文件系统", i, GiB(hdr.VirtualSize), GiB(growTo))
	} else {
		s.log().Infof("ModAVD 实例 %d 整理磁盘完成：占用 %s → %s", i, GiB(before), GiB(after))
	}
	return CompactResult(i, overlay, before, after, estimate, threshold, false), nil
}
