package guesttune

import (
	"context"
	"fmt"

	"strconv"
	"strings"

	"modavd/internal/emu/contract"

	"modavd/internal/guest"
	"modavd/internal/root"
)

const (
	DirtyExpireCs         = 200
	DirtyWritebackCs      = 100
	BalloonReportingOrder = 9
)

// SetupWriteback sets the guest dirty_expire / dirty_writeback to 200 / 100 cs and reads them back (10-04 hard
// kill tests, deleting then renaming the temp file came back 0 bytes up to 34 s after the write at
// the default 3000 / 500; 200 / 100 shrinks that to about 5 s for ~14% more host writes).
func (m Service) SetupWriteback(ctx context.Context, i int) {
	res := m.Su(ctx, i, fmt.Sprintf("echo %d > /proc/sys/vm/dirty_expire_centisecs; "+
		"echo %d > /proc/sys/vm/dirty_writeback_centisecs; "+
		"cat /proc/sys/vm/dirty_expire_centisecs /proc/sys/vm/dirty_writeback_centisecs",
		DirtyExpireCs, DirtyWritebackCs), 0)
	expire, writeback, ok := parseWriteback(res.Out)
	if ok && expire == DirtyExpireCs && writeback == DirtyWritebackCs {
		m.Log.Infof("实例 %d 客体回写: dirty_expire %d cs、dirty_writeback %d cs", i, expire, writeback)
	} else {
		m.Log.Warnf("实例 %d 客体回写没设上（要 %d/%d）: %s", i, DirtyExpireCs, DirtyWritebackCs, contract.Tail(res.Out, 200))
	}
}

// parseWriteback reads the first two fields as integers (AUTO-MAS _int per field); ok=false when either is not one.
func parseWriteback(out string) (expire, writeback int, ok bool) {
	f := strings.Fields(out)
	if len(f) < 2 {
		return 0, 0, false
	}
	e, err1 := strconv.Atoi(f[0])
	w, err2 := strconv.Atoi(f[1])
	return e, w, err1 == nil && err2 == nil
}

func (m Service) SetupBalloon(ctx context.Context, i int) {
	if root.CurrentPlatform().MirrorOS == "macos" {
		m.Log.Infof("实例 %d 当前 macOS 模拟器未启用空闲页上报气球", i)
		return
	}
	const param = "/sys/module/page_reporting/parameters/page_reporting_order"
	res := m.Su(ctx, i, fmt.Sprintf("ls /sys/bus/virtio/drivers/virtio_balloon | grep -c virtio; echo %d > %s; cat %s",
		BalloonReportingOrder, param, param), 0)
	bound, current, ok := balloonState(res.Out, BalloonReportingOrder)
	if !ok {
		m.Log.Warnf("实例 %d 空闲页上报没就位：气球设备绑定 %s，page_reporting_order %s（要 %d）；模拟器要 sdk-mas19 起的自编 qemu",
			i, bound, current, BalloonReportingOrder)
	} else {
		m.Log.Infof("实例 %d 空闲页上报: 气球设备绑定 %s，page_reporting_order %s", i, bound, current)
	}
}

// balloonState: the bound virtio_balloon device count and the order read back ("?" when missing); ok when a device
// is bound and the order is the wanted one.
func balloonState(out string, order int) (bound, current string, ok bool) {
	parts := strings.Fields(out)
	bound, current = "?", "?"
	if len(parts) > 0 {
		bound = parts[0]
	}
	if len(parts) > 1 {
		current = parts[1]
	}
	ok = bound != "" && bound != "0" && bound != "?" && current == strconv.Itoa(order)
	return bound, current, ok
}

func (m Service) SetupNetwork(ctx context.Context, i int) {
	remote, ok := m.PushGuestScript(ctx, i, guest.WifiFastpath)
	if !ok {
		m.Shell(ctx, i, wifiEnableCommand, 0)
		return
	}
	// Wi-Fi on, fastpath on, its watcher, its status: one guest shell
	_, status := contract.CutGuestStatus(m.Shell(ctx, i, contract.WithGuestStatus(wifiEnableCommand+"; su 0 sh "+remote+" on; su 0 sh "+remote+" daemon",
		remote), 0).Out)
	if warn, msg := fastpathReport(i, status); warn {
		m.Log.Warnf("%s", msg)
	} else {
		m.Log.Infof("%s", msg)
	}
}

const wifiEnableCommand = "su 0 svc wifi enable"

// fastpathReport judges `mas-wifi-fastpath.sh status`: the IPv4 rule is in place, or at least the watcher runs
// (right after boot eth0 often has no routing table yet; the watcher adds the rule within 10 s once it has).
func fastpathReport(i int, status string) (warn bool, msg string) {
	lines := parseStatusLines(status)
	if strings.Contains(lines["rule4"], "lookup eth0") {
		return false, fmt.Sprintf("实例 %d 网络: WiFi 开，fastpath 生效（%s）", i, lines["rule4"])
	}
	if lines["watchers"] != "" {
		return false, fmt.Sprintf("实例 %d 网络: WiFi 开，fastpath 守护已起（pid %s），规则在 eth0 就绪后由守护补上", i, lines["watchers"])
	}
	return true, fmt.Sprintf("实例 %d fastpath 没起来: %s", i, contract.Tail(status, 300))
}

// IdlepollCap is how many busy loops an instance with cores vCPUs may start: one per vCPU, but no more than the logical
// processors left after every qemu's vCPUs, this instance's included (spare, see hostPlan: in its L3 group when
// pinned, on the whole host otherwise), so the host keeps room for qemu's own threads and everything else on it.
// ModAVD#34 A/B on a 7950X3D, 8 KB write + fsync: one 6-vCPU instance does 15 MB/s with 6 loops, 14 with 4, 12.5 with
// 3, 11 with 1 or 2 and with none; four of them with one loop per vCPU whenever the vCPUs fit made each no faster
// while production ran beside them, with the host at 91-94% CPU instead of 67-88%. #34 itself was one loop per vCPU
// on three instances pinned to the same 16 processors, 18 saturated host threads. Fixed at boot: an instance starting
// later sees more load and gets fewer, so the loops of all running instances stay within what was spare.
func IdlepollCap(cores, spare int) int {
	return max(0, min(cores, spare))
}

// guestPollsItself: the guest booted with the _CST table of syncIOQemuArgs and registered acpi_idle (driver is the
// content of /sys/devices/system/cpu/cpuidle/current_driver, "none" without the table). Its menu governor then
// busy-waits on the CPU whose task waits for I/O, for as long as that pays.
func guestPollsItself(driver string) bool {
	return strings.TrimSpace(driver) == "acpi_idle"
}

// SetupIdlepoll starts the watcher with at most limit busy loops per burst, unless the guest busy-waits by itself:
// the loops then add nothing and keep every vCPU busy for the whole burst. 11-10, Arknights resource download on a
// 6-vCPU instance with the table: 10.4-11.8 MiB/s and 6.0 host cores for qemu with the loops, 11.3-12.1 MiB/s and
// 3.8 cores without.
func (m Service) SetupIdlepoll(ctx context.Context, i int, limit int) {
	if guestPollsItself(m.Shell(ctx, i, "cat /sys/devices/system/cpu/cpuidle/current_driver", 0).Out) {
		m.Log.Infof("实例 %d 密集读写加速: 客体等读写时自己忙等（acpi_idle），不起忙等守护", i)
		return
	}
	remote, ok := m.PushGuestScript(ctx, i, guest.IdlePoll)
	if !ok {
		return
	}
	started, status := contract.CutGuestStatus(m.Shell(ctx, i, contract.WithGuestStatus(fmt.Sprintf("su 0 sh %s daemon %d", remote, limit), remote), 0).Out)
	if warn, msg := idlepollReport(i, started, status); warn {
		m.Log.Warnf("%s", msg)
	} else {
		m.Log.Infof("%s", msg)
	}
}

// idlepollReport judges `mas-idlepoll.sh daemon` + `status`: running when a watcher pid is listed.
func idlepollReport(i int, started, status string) (warn bool, msg string) {
	lines := parseStatusLines(status)
	if lines["watchers"] != "" {
		return false, fmt.Sprintf("实例 %d 密集读写加速: 守护已起（pid %s，数据盘 %s，忙等上限 %s）", i, lines["watchers"],
			contract.OrText(lines["disk"], "?"), contract.OrText(lines["max"], "每个 vCPU 一个"))
	}
	return true, fmt.Sprintf("实例 %d 密集读写加速没起来: %s", i, contract.Tail(strings.TrimSpace(started)+" / "+status, 300))
}

// parseStatusLines maps "key: value" lines (key as is, value trimmed; a line without ':' maps to ""), later lines
// winning, like AUTO-MAS's dict over str.partition(":").
func parseStatusLines(out string) map[string]string {
	return contract.ParseGuestStatusLines(out)
}
