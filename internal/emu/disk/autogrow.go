package disk

import (
	"context"
	"fmt"
	"path/filepath"
	"time"

	"modavd/internal/avd"
	"modavd/internal/engine"
	"modavd/internal/errs"
	"modavd/internal/host"
	"modavd/internal/jsonord"
	"modavd/internal/root"
)

const (
	DataLowBytes     = int64(5) << 30
	DataLowPercent   = 10
	HostLowBytes     = int64(20) << 30
	DataSizeSlack    = int64(1) << 30
	DataSpaceKey     = "dataSpace"
	DataStateLow     = "low"
	DataStateHostLow = "host_low"
)

// Test hooks for host disk queries and auto-disk preview metadata.
var (
	HostDiskFree        = host.DiskFree
	HostAllocated       = host.AllocatedFileBytes
	AutoDiskPreviewMeta = (*root.Root).InstanceMeta
)

// DataSpaceRecord is instances.<i>.dataSpace in mas-avd.json.
type DataSpaceRecord struct {
	FreeBytes, TotalBytes int64
	SizeGB                int
	FSBehind              bool
	At                    int64
}

// DataLow reports whether /data free space is below the warning threshold.
func DataLow(free, total int64) bool {
	return free < DataLowBytes || free*100 < total*DataLowPercent
}

// ManualGrowTarget suggests the next manual `set --data-gb` size.
func ManualGrowTarget(current int) int {
	return min(avd.MaxDataPartitionGB, max(current+16, current*3/2))
}

// AutoDiskTarget returns the automatic target size when auto mode should raise current GB, else 0.
func AutoDiskTarget(auto bool, current int, currentOK bool) int {
	if !auto || !currentOK || current >= avd.AutoDataPartitionGB {
		return 0
	}
	return avd.AutoDataPartitionGB
}

// ReadDataSpace decodes instances.<i>.dataSpace from metadata.
func ReadDataSpace(meta *jsonord.Obj) (DataSpaceRecord, bool) {
	o := meta.Get(DataSpaceKey).Obj()
	if o == nil {
		return DataSpaceRecord{}, false
	}
	free, ok1 := o.Get("freeBytes").Int()
	total, ok2 := o.Get("totalBytes").Int()
	size, ok3 := o.Get("sizeGb").Int()
	if !ok1 || !ok2 || !ok3 || total <= 0 || free < 0 {
		return DataSpaceRecord{}, false
	}
	behind, _ := o.Get("fsBehind").BoolVal()
	at, _ := o.Get("at").Int()
	return DataSpaceRecord{FreeBytes: free, TotalBytes: total, SizeGB: int(size), FSBehind: behind, At: at}, true
}

func (s *Service) writeDataSpace(i int, rec DataSpaceRecord) error {
	return s.Root.EditInstanceMeta(i, func(meta *jsonord.Obj) error {
		v := jsonord.NewObject()
		o := v.Obj()
		o.Set("freeBytes", jsonord.NewInt(rec.FreeBytes))
		o.Set("totalBytes", jsonord.NewInt(rec.TotalBytes))
		o.Set("sizeGb", jsonord.NewInt(int64(rec.SizeGB)))
		o.Set("fsBehind", jsonord.NewBool(rec.FSBehind))
		o.Set("at", jsonord.NewInt(rec.At))
		meta.Set(DataSpaceKey, v)
		return nil
	})
}

// ApplyAutoDisk raises automatic-mode data partition configs before launch.
func (s *Service) ApplyAutoDisk(i int) {
	defer func() {
		if r := recover(); r != nil {
			s.log().Warnf("实例 %d 数据盘自动扩盘出错，已跳过: %v", i, r)
		}
	}()
	in, err := avd.Get(s.Root, i)
	if err != nil {
		return
	}
	if s.SkipStep(in, func(d engine.DiskOps) bool { return d.Grow }, "数据盘自动扩盘") {
		return
	}
	if in.Engine == engine.Next && !in.NextPlay() {
		return
	}
	current, ok := in.DataPartitionGB()
	to := AutoDiskTarget(avd.DataDiskAutoMeta(AutoDiskPreviewMeta(s.Root, i)), current, ok)
	if to == 0 {
		return
	}
	raised, err := avd.GrowAutomaticDataDisk(s.Root, i)
	if err != nil {
		if in.Engine == engine.Next {
			warning := errs.WrapCause(errs.CodeOf(err), err, "实例 %d 数据盘自动扩盘已跳过（%d GB → %d GB）：%s", i, current, to)
			if warning.Advice == "" {
				warning.Advice = "请先核对当前磁盘模式和配置能否读取"
			}
			s.log().Warnf("%s", warning)
			s.log().Infof("%s", errs.LogText(warning))
		} else {
			warning := errs.WrapCause(errs.CodeOf(err), err, "实例 %d 数据盘没能改成自动扩盘（%d GB → %d GB）：%s", i, current, to)
			if warning.Advice == "" {
				warning.Advice = fmt.Sprintf("可以手动运行 modavd set %d --data-gb auto", i)
			}
			s.log().Warnf("%s", warning)
			s.log().Infof("%s", errs.LogText(warning))
		}
		return
	}
	if raised > 0 {
		s.log().Infof("实例 %d 数据盘自动扩盘：开机前从 %d GB 扩到 %d GB（按实际写入占宿主盘）", i, current, raised)
	}
}

// CheckDataSpace grows /data if needed and persists the statfs reading.
func (s *Service) CheckDataSpace(ctx context.Context, i int) {
	size, ok, behind := s.GrowData(ctx, i)
	if !ok || ctx.Err() != nil {
		return
	}
	s.RecordDataSpace(i, size, behind)
}

// RecordDataSpace persists a /data size reading and logs warnings when low.
func (s *Service) RecordDataSpace(i int, size DataSize, behind bool) {
	if size.TotalBytes <= 0 {
		s.log().Warnf("实例 %d 读不到数据盘剩余空间", i)
		return
	}
	rec := DataSpaceRecord{FreeBytes: size.FreeBytes, TotalBytes: size.TotalBytes, FSBehind: behind, At: time.Now().Unix()}
	in, err := avd.Get(s.Root, i)
	if err == nil {
		if gb, ok := dataDiskGB(in); ok && size.Device >= int64(gb)<<30-DataSizeSlack {
			rec.SizeGB = gb
		}
	}
	if err := s.writeDataSpace(i, rec); err != nil {
		s.log().Warnf("实例 %d 记不下数据盘剩余空间: %v", i, err)
	}
	if rec.SizeGB > 0 && DataLow(rec.FreeBytes, rec.TotalBytes) {
		shared := false
		if in.Engine == engine.Next && s.SharedBacking != nil {
			spec, _ := engine.For(in.Engine)
			name, err := s.SharedBacking(filepath.Join(in.Dir, spec.DataDiskOverlay()))
			if err != nil {
				s.log().Warnf("实例 %d 无法确认共享数据盘状态：%v", i, err)
				return
			}
			shared = name != ""
		}
		d := DataSpaceInfo(i, s.Root.InstanceMeta(i), rec.SizeGB, -1, shared)
		s.log().Warnf("实例 %d %s；%s", i, d.Message, d.Advice)
	}
}

// dataDiskGB is the size of the data disk that the guest gets.
func dataDiskGB(in *avd.Instance) (int, bool) {
	if hdr, ok := NextDiskHeader(in); ok {
		return int(hdr.VirtualSize >> 30), true
	}
	return in.DataPartitionGB()
}

// DataGrowthDue: the next CheckDataSpace may still have to grow /data to the size of its disk. The download disk must
// come after it: with too little space it gives up for the whole boot within seconds.
func (s *Service) DataGrowthDue(in *avd.Instance) bool {
	gb, ok := dataDiskGB(in)
	last, known := ReadDataSpace(s.Root.InstanceMeta(in.Index))
	return !ok || !known || last.SizeGB != gb || last.FSBehind
}

// HostDataBytes sums allocated host bytes across an instance's engine data disk files; -1 if unreadable.
func HostDataBytes(dir string, kind engine.Kind) int64 {
	spec, _ := engine.For(kind)
	var total int64
	found := false
	for _, name := range spec.DataDisk {
		n, err := HostAllocated(filepath.Join(dir, name))
		if err != nil {
			continue
		}
		found = true
		total += int64(min(n, uint64(1)<<62))
	}
	if !found {
		return -1
	}
	return total
}

// DataSpace is InstanceInfo.DataSpace.
type DataSpace struct {
	FreeBytes     int64  `json:"free_bytes"`
	TotalBytes    int64  `json:"total_bytes"`
	CheckedAt     string `json:"checked_at"`
	Low           bool   `json:"low"`
	HostBytes     int64  `json:"host_bytes"`
	SharedObject  string `json:"shared_object,omitempty"`
	SharedBytes   int64  `json:"shared_bytes,omitempty"`
	HostFreeBytes int64  `json:"host_free_bytes"`
	State         string `json:"state"`
	Message       string `json:"message"`
	Advice        string `json:"advice"`
}

func sharedGrowthAdvice(i int) string {
	return fmt.Sprintf("共享期间暂停扩容。如需扩容，请先关机并运行 modavd disk %d detach", i)
}

// DataSpaceInfo constructs the user-facing DataSpace summary from metadata and host free space.
func DataSpaceInfo(i int, meta *jsonord.Obj, current int, hostFree int64, shared bool) DataSpace {
	d := DataSpace{HostBytes: -1, HostFreeBytes: hostFree}
	auto := avd.DataDiskAutoMeta(meta)
	space, spaceOK := ReadDataSpace(meta)
	if spaceOK {
		d.FreeBytes, d.TotalBytes = space.FreeBytes, space.TotalBytes
		if space.At > 0 {
			d.CheckedAt = time.Unix(space.At, 0).Format(time.RFC3339)
		}
	}
	d.Low = spaceOK && current > 0 && space.SizeGB == current && DataLow(space.FreeBytes, space.TotalBytes)
	bigger := fmt.Sprintf("modavd set %d --data-gb %d", i, ManualGrowTarget(current))
	switch {
	case d.Low:
		d.State = DataStateLow
		d.Message = fmt.Sprintf("数据盘只剩 %s（共 %s）", GiB(space.FreeBytes), GiB(space.TotalBytes))
		kind, _ := engine.Of(meta)
		switch {
		case space.FSBehind && kind == engine.Next:
			d.Advice = "安卓内可用的容量尚未达到设置值，请查看实例状态里的扩容提示"
		case space.FSBehind:
			d.Advice = "这个数据盘由 0.36 以前的版本按 16 GB 或更小容量创建，无法继续扩容；需要更大容量时请新建实例并迁移游戏"
		case current >= avd.MaxDataPartitionGB:
			d.Advice = "已是最大的数据盘，清理不用的游戏或数据"
		case shared:
			d.Advice = sharedGrowthAdvice(i)
		case auto && current >= avd.AutoDataPartitionGB:
			d.Message += fmt.Sprintf("，已到自动扩盘的 %d GB", avd.AutoDataPartitionGB)
			d.Advice = "要更大就改成指定大小：" + bigger + fmt.Sprintf("（最大 %d GB，下次开机生效）", avd.MaxDataPartitionGB)
		case auto:
			d.Advice = fmt.Sprintf("下次开机会自动扩到 %d GB", avd.AutoDataPartitionGB)
		default:
			d.Advice = fmt.Sprintf("改成自动扩盘：modavd set %d --data-gb auto；或者改大：%s（下次开机生效）", i, bigger)
		}
	case auto && hostFree >= 0 && hostFree < HostLowBytes:
		d.State = DataStateHostLow
		d.Message = fmt.Sprintf("存放实例的电脑磁盘只剩 %s，写满后游戏将无法继续保存数据", GiB(hostFree))
		d.Advice = "请清理这个磁盘上不需要的文件"
	}
	return d
}
