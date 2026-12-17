package emu

// Growing the data partition's file system after `set --data-gb` raised it. The emulator (sdk-mas36 on) grows the
// overlay userdata-qemu.img.qcow2 at launch when disk.dataPartition.size is larger than it; vold then sets up the
// metadata encryption mapping over the whole, larger disk, and the ext4 inside is grown here, online (resize2fs on the
// mounted /data, 0.3 s for 64 -> 96 GB on 10-29).
// Next's host step is in datagrow_next.go. Its API 37 Play image also has
// metadata-encrypted ext4, tune2fs and resize2fs; never resize the raw vdc.
//
// Data partitions of 16 GB or less created before sdk-mas36 carry a resize inode the kernel's online resize cannot
// fully use (the emulator's ext4_utils put the last reserved GDT block in the wrong slot): growing them stops at the
// first new block group holding a superblock backup (16 GB -> 30.4 GB instead of 32 GB). That is reported, not
// repaired: rewriting the metadata of a mounted /data (errors=panic) is not worth the risk.

import (
	"context"
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
	"time"

	"modavd/internal/avd"
	"modavd/internal/engine"
)

// dataSizeScript prints /data's block device, the device's size in bytes, the ext4 block count and size, and /data's
// statfs (block size, total blocks, blocks available to apps) for the automatic growth (autogrow.go). su, so no single
// quotes; mksh arithmetic is 32-bit, so the numbers are computed on the host.
const dataSizeScript = `d=$(grep " /data " /proc/mounts | head -n 1 | cut -d" " -f1); ` +
	dataSizeRead

const dataSizePrefix = `echo "dev: $d"; echo "device: $(blockdev --getsize64 "$d")"; tune2fs -l "$d" | grep -E `
const dataStatFS = `echo "statfs: $(stat -f -c "%S %b %a" /data)"`
const dataSizeRead = dataSizePrefix + `"^Block (count|size):"; ` + dataStatFS
const nextDataSizeRead = dataSizePrefix +
	`"^(Block count|Block size|Blocks per group|Reserved GDT blocks|Filesystem features):"; ` + dataStatFS

// Require the live, writable ext4 mount, not the fstab device beneath
// metadata encryption. Repeat the check immediately before the resize.
const nextDataMount = `d=; while read -r dev where fs opts rest; do ` +
	`[ "$where" = /data ] || continue; [ "$fs" = ext4 ] || exit 1; ` +
	`case ",$opts," in *,rw,*) d="$dev";; esac; break; done < /proc/mounts; ` +
	`[ -b "$d" ] || exit 1; `

const (
	// dataGrowMin: less slack than one block group (32768 blocks of 4 KiB) is not worth a resize2fs; a partition
	// whose size is not a whole number of groups always keeps a little.
	dataGrowMin = 128 << 20
	// dataGrowTimeout: online resize writes the new groups' bitmaps and tables; 64 -> 512 GB is about 3600 groups.
	dataGrowTimeout = 3 * time.Minute
)

var dataDevRe = regexp.MustCompile(`^/dev/block/[A-Za-z0-9._-]+$`)

type dataSize struct {
	Dev            string
	Device, FSSize int64 // bytes
	atNextBackup   bool  // exact Next resize-inode geometry, not by itself a reason to skip
	// FreeBytes, TotalBytes: /data's statfs (available to apps, total); both 0 when it could not be read
	FreeBytes, TotalBytes int64
}

// parseDataSize reads dataSizeScript's output; ok only when the device and file system sizes are there and the device
// looks like a block device path (it goes into the resize2fs command line). The statfs line is optional.
func parseDataSize(out string) (dataSize, bool) {
	l := parseStatusLines(out)
	device, err1 := strconv.ParseInt(l["device"], 10, 64)
	count, err2 := strconv.ParseInt(l["Block count"], 10, 64)
	bs, err3 := strconv.ParseInt(l["Block size"], 10, 64)
	if err1 != nil || err2 != nil || err3 != nil || device <= 0 || count <= 0 || bs <= 0 || count > device/bs || !dataDevRe.MatchString(l["dev"]) {
		return dataSize{}, false
	}
	s := dataSize{Dev: l["dev"], Device: device, FSSize: count * bs}
	s.atNextBackup = nextBackupLayout(l, s.FSSize)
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

func gib(b int64) string { return fmt.Sprintf("%.1f GB", float64(b)/(1<<30)) }

// growData grows /data's file system to its device when the device is at least dataGrowMin larger (after the data
// partition was raised). Only warnings; nothing to do on almost every boot. Returns the last reading (ok false when
// there is none) and whether the file system is still behind its device afterwards.
func (m *Manager) growData(ctx context.Context, i int) (dataSize, bool, bool) {
	in, err := avd.Get(m.Root, i)
	if err != nil {
		return dataSize{}, false, false
	}
	if m.skipDiskStep(in, func(d engine.DiskOps) bool { return d.Grow }, "数据盘扩容") {
		return dataSize{}, false, false
	}
	probe := dataSizeScript
	next := in.Engine == engine.Next
	if next {
		if !in.NextPlay() {
			return dataSize{}, false, false
		}
		probe = nextDataMount + nextDataSizeRead
	}
	res := m.su(ctx, i, probe, 0)
	before, ok := parseDataSize(res.Out)
	if !ok || (next && res.Code != 0) {
		m.Log.Warnf("实例 %d 读不到数据盘大小，没检查要不要扩: %s", i, orText(tail(res.Out, 200), fmt.Sprintf("退出码 %d", res.Code)))
		return dataSize{}, false, false
	}
	var previous *DataGrowth
	var actual int64
	var target int
	if next {
		gb, configured := in.DataPartitionGB()
		if hdr, ok := nextDiskHeader(in); ok && configured && gb >= avd.MinDataPartitionGB && gb <= avd.MaxDataPartitionGB {
			actual, target = hdr.VirtualSize, gb
			// If the host deferred the requested growth, leave the original
			// guest filesystem alone too. The statfs reading is still useful.
			if actual < int64(target)<<30 {
				return before, true, false
			}
			previous = nextGrowthStatus(in, m.Root.InstanceMeta(i), false, actual)
			if before.Device > actual || before.Device < actual-dataSizeSlack {
				// The encrypted mapping has not caught up. A full filesystem
				// on the old device does not confirm the new virtual size.
				m.recordNextGrowth(i, target, actual, guestPending, "")
				return before, true, false
			}
			if previous.skipGuestResize(before) {
				m.Log.Infof("实例 %d 数据盘停在 %.3f GiB（已知的旧盘在线扩容上限），跳过这次在线扩容",
					i, float64(before.FSSize)/(1<<30))
				return before, true, true
			}
		}
	}
	record := func(state string, size dataSize) {
		if actual > 0 && (previous != nil || state != "") {
			m.saveNextGrowth(i, target, actual, state, "", size)
		}
	}
	if before.Device-before.FSSize < dataGrowMin {
		record("", before)
		return before, true, false
	}
	m.Log.Infof("实例 %d 数据盘: 磁盘 %s，文件系统 %s，在线扩大", i, gib(before.Device), gib(before.FSSize))
	started := time.Now()
	cmd := "resize2fs " + before.Dev + " 2>&1"
	if next {
		cmd = nextDataMount + `[ "$d" = "` + before.Dev + `" ] && ` + cmd
	}
	grow := m.su(ctx, i, cmd, dataGrowTimeout)
	took := time.Since(started).Seconds()
	check := m.su(ctx, i, probe, 0)
	after, ok := parseDataSize(check.Out)
	if !ok || (next && (check.Code != 0 || after.Dev != before.Dev || after.Device != before.Device || after.FSSize < before.FSSize)) {
		record(guestPending, dataSize{})
		m.Log.Warnf("实例 %d 扩完读不到数据盘大小（resize2fs 退出码 %d）: %s", i, grow.Code, tail(grow.Out, 300))
		return dataSize{}, false, false
	}
	if next {
		record(nextGuestResult(before, after, grow.Code, grow.Out), after)
	}
	if after.Device-after.FSSize < dataGrowMin {
		m.Log.Infof("实例 %d 数据盘已扩到 %s（%.1f 秒）", i, gib(after.FSSize), took)
		return after, true, false
	}
	// The old resize inode layout (see the header): the kernel names the misplaced block. It stays that way, so every
	// later boot tries again, gets nowhere and says the same.
	if !next && dataOldLayout(m.su(ctx, i, "dmesg | grep -m 1 reserve_backup_gdb", 0).Out) {
		m.Log.Warnf("实例 %d 数据盘只能扩到 %s（磁盘 %s）：这台实例的数据盘是 0.36 之前按 16 GB 及以下建的，"+
			"当时的建盘工具留下的结构让在线扩容过不去，可用空间就到这里。要更大只能新建一台实例再搬游戏", i,
			gib(after.FSSize), gib(after.Device))
		return after, true, true
	}
	m.Log.Warnf("实例 %d 数据盘没扩满（磁盘 %s，文件系统 %s，原来 %s；resize2fs 退出码 %d）: %s", i, gib(after.Device),
		gib(after.FSSize), gib(before.FSSize), grow.Code, tail(grow.Out, 300))
	return after, true, true
}

// dataOldLayout: the kernel log line of an online resize that hit the misplaced reserved GDT block
// ("reserve_backup_gdb:1052: reserved block 1024 not at offset 1023").
func dataOldLayout(dmesg string) bool {
	return strings.Contains(dmesg, "reserve_backup_gdb") && strings.Contains(dmesg, "not at offset")
}
