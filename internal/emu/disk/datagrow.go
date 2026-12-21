package disk

import (
	"context"
	"fmt"
	"math"
	"modavd/internal/emu/contract"
	"regexp"
	"strconv"
	"strings"
	"time"

	"modavd/internal/avd"
	"modavd/internal/engine"
)

const (
	DataSizeScript   = `d=$(grep " /data " /proc/mounts | head -n 1 | cut -d" " -f1); ` + dataSizeRead
	dataSizePrefix   = `echo "dev: $d"; echo "device: $(blockdev --getsize64 "$d")"; tune2fs -l "$d" | grep -E `
	dataStatFS       = `echo "statfs: $(stat -f -c "%S %b %a" /data)"`
	dataSizeRead     = dataSizePrefix + `"^Block (count|size):"; ` + dataStatFS
	NextDataSizeRead = dataSizePrefix + `"^(Block count|Block size|Blocks per group|Reserved GDT blocks|Filesystem features):"; ` + dataStatFS
	NextDataMount    = `d=; while read -r dev where fs opts rest; do ` +
		`[ "$where" = /data ] || continue; [ "$fs" = ext4 ] || exit 1; ` +
		`case ",$opts," in *,rw,*) d="$dev";; esac; break; done < /proc/mounts; ` +
		`[ -b "$d" ] || exit 1; `

	DataGrowMin     = 128 << 20
	dataGrowTimeout = 3 * time.Minute
)

var dataDevRe = regexp.MustCompile(`^/dev/block/[A-Za-z0-9._-]+$`)

// DataSize holds the parsed block device size, ext4 size, and statfs reading for /data.
type DataSize struct {
	Dev                   string
	Device, FSSize        int64
	AtNextBackup          bool
	FreeBytes, TotalBytes int64
}

// ParseDataSize parses the output of DataSizeScript / NextDataSizeRead.
func ParseDataSize(out string) (DataSize, bool) {
	l := parseStatusLines(out)
	device, err1 := strconv.ParseInt(l["device"], 10, 64)
	count, err2 := strconv.ParseInt(l["Block count"], 10, 64)
	bs, err3 := strconv.ParseInt(l["Block size"], 10, 64)
	if err1 != nil || err2 != nil || err3 != nil || device <= 0 || count <= 0 || bs <= 0 || count > device/bs || !dataDevRe.MatchString(l["dev"]) {
		return DataSize{}, false
	}
	s := DataSize{Dev: l["dev"], Device: device, FSSize: count * bs}
	s.AtNextBackup = NextBackupLayout(l, s.FSSize)
	if f := strings.Fields(l["statfs"]); len(f) == 3 {
		size, err1 := strconv.ParseInt(f[0], 10, 64)
		total, err2 := strconv.ParseInt(f[1], 10, 64)
		avail, err3 := strconv.ParseInt(f[2], 10, 64)
		if err1 == nil && err2 == nil && err3 == nil && size > 0 && total > 0 && total <= math.MaxInt64/size && avail >= 0 && avail <= total {
			s.FreeBytes, s.TotalBytes = avail*size, total*size
		}
	}
	return s, true
}

// GrowData runs online ext4 resize2fs on /data when its backing block device grew past DataGrowMin.
func (s *Service) GrowData(ctx context.Context, i int) (DataSize, bool, bool) {
	in, err := avd.Get(s.Root, i)
	if err != nil {
		return DataSize{}, false, false
	}
	if s.SkipStep(in, func(d engine.DiskOps) bool { return d.Grow }, "数据盘扩容") {
		return DataSize{}, false, false
	}
	probe := DataSizeScript
	next := in.Engine == engine.Next
	if next {
		if !in.NextPlay() {
			return DataSize{}, false, false
		}
		probe = NextDataMount + NextDataSizeRead
	}
	res := s.Su(ctx, i, probe, 0)
	before, ok := ParseDataSize(res.Out)
	if !ok || (next && res.Code != 0) {
		s.log().Warnf("实例 %d 读不到数据盘大小，没检查要不要扩: %s", i, contract.OrText(contract.Tail(res.Out, 200), fmt.Sprintf("退出码 %d", res.Code)))
		return DataSize{}, false, false
	}
	var previous *DataGrowth
	var actual int64
	var target int
	if next {
		gb, configured := in.DataPartitionGB()
		if hdr, ok := NextDiskHeader(in); ok && configured && gb >= avd.MinDataPartitionGB && gb <= avd.MaxDataPartitionGB {
			actual, target = hdr.VirtualSize, gb
			if actual < int64(target)<<30 {
				return before, true, false
			}
			previous = NextGrowthStatus(in, s.Root.InstanceMeta(i), false, actual)
			if before.Device > actual || before.Device < actual-DataSizeSlack {
				s.recordNextGrowth(i, target, actual, GuestPending, "")
				return before, true, false
			}
			if previous.SkipGuestResize(before) {
				s.log().Infof("实例 %d 数据盘停在 %.3f GiB（已知的旧盘在线扩容上限），跳过这次在线扩容",
					i, float64(before.FSSize)/(1<<30))
				return before, true, true
			}
		}
	}
	record := func(state string, size DataSize) {
		if actual > 0 && (previous != nil || state != "") {
			s.saveNextGrowth(i, target, actual, state, "", size)
		}
	}
	if before.Device-before.FSSize < DataGrowMin {
		record("", before)
		return before, true, false
	}
	s.log().Infof("实例 %d 数据盘: 磁盘 %s，文件系统 %s，在线扩大", i, GiB(before.Device), GiB(before.FSSize))
	started := time.Now()
	cmd := "resize2fs " + before.Dev + " 2>&1"
	if next {
		cmd = NextDataMount + `[ "$d" = "` + before.Dev + `" ] && ` + cmd
	}
	grow := s.Su(ctx, i, cmd, dataGrowTimeout)
	took := time.Since(started).Seconds()
	check := s.Su(ctx, i, probe, 0)
	after, ok := ParseDataSize(check.Out)
	if !ok || (next && (check.Code != 0 || after.Dev != before.Dev || after.Device != before.Device || after.FSSize < before.FSSize)) {
		record(GuestPending, DataSize{})
		s.log().Warnf("实例 %d 扩完读不到数据盘大小（resize2fs 退出码 %d）: %s", i, grow.Code, contract.Tail(grow.Out, 300))
		return DataSize{}, false, false
	}
	if next {
		record(NextGuestResult(before, after, grow.Code, grow.Out), after)
	}
	if after.Device-after.FSSize < DataGrowMin {
		s.log().Infof("实例 %d 数据盘已扩到 %s（%.1f 秒）", i, GiB(after.FSSize), took)
		return after, true, false
	}
	if !next && DataOldLayout(s.Su(ctx, i, "dmesg | grep -m 1 reserve_backup_gdb", 0).Out) {
		s.log().Warnf("实例 %d 数据盘只能扩到 %s（磁盘 %s）：这台实例的数据盘是 0.36 之前按 16 GB 及以下建的，"+
			"当时的建盘工具留下的结构让在线扩容过不去，可用空间就到这里。要更大只能新建一台实例再搬游戏", i,
			GiB(after.FSSize), GiB(after.Device))
		return after, true, true
	}
	s.log().Warnf("实例 %d 数据盘没扩满（磁盘 %s，文件系统 %s，原来 %s；resize2fs 退出码 %d）: %s", i, GiB(after.Device),
		GiB(after.FSSize), GiB(before.FSSize), grow.Code, contract.Tail(grow.Out, 300))
	return after, true, true
}

// DataOldLayout detects the pre-0.36 reserved GDT block error in kernel dmesg.
func DataOldLayout(dmesg string) bool {
	return strings.Contains(dmesg, "reserve_backup_gdb") && strings.Contains(dmesg, "not at offset")
}
