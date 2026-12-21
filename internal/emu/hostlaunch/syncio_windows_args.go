package hostlaunch

import (
	"path/filepath"

	"modavd/internal/avd"
	"modavd/internal/logx"
	"modavd/internal/root"
)

// Synchronous disk I/O under WHPX (ModAVD/ModAVD#35). A guest fsync on ext4 is three write requests in a row (data,
// journal, commit), each one a round trip to QEMU that the guest waits for. Two QEMU arguments make that round trip
// cheaper without changing what "written" means (a request still completes only once the data is in the host file):
//
//   - -global virtio-blk-pci.ioeventfd=off: WHPX has no in-kernel eventfd, QEMU emulates it in user mode, which costs
//     a request three main-loop passes and three thread hand-offs. Off, the vCPU thread handles the request itself.
//   - -acpitable <SSDT with a _CST per CPU>: the guest has no cpuidle driver and halts whenever it has nothing to run,
//     and Hyper-V needs 20-24 us to wake a halted vCPU for every completion. The table declares one C1 entered by
//     HLT with an exit latency of CSTLatencyUS. The guest's own acpi_idle driver and menu governor then busy-wait
//     for up to 2 x CSTLatencyUS when a task on that CPU waits for I/O (or the CPU is about to be needed again
//     anyway) and halt otherwise.
//
// Measured 11-10 on a 6-core test instance (two writers, 7 KB + fsync each, the Arknights download pattern):
// 15-16 MB/s without, 19 with the first, 19-22 with the second, 33-36 with both; single-threaded 4 KiB + fsync
// 584-638 us -> 319 us. An idle guest spent 0.1 s of 240 CPU-seconds busy-waiting. The Arknights resource download
// itself, three alternating 150 s windows each: 6.9-7.8 -> 10.4-11.8 MiB/s. With the table the busy loops of
// mas-idlepoll.sh are not started any more (setupIdlepoll).
//
// Windows only: the other hosts use another accelerator and were not measured.
const (
	// SyncIOEnv set to "0" starts the emulator without the two arguments (A/B runs, and the way back), as does
	// sync_io = false in the instance's modavd.toml (instsettings); the variable wins over the file.
	SyncIOEnv = "MODAVD_SYNC_IO"
)

// SyncIOArgs is what goes after -qemu for the two changes above, none when settings has them off. The table is
// optional: when it cannot be written or named on the command line, the instance starts without it.
func SyncIOArgs(r *root.Root, log *logx.Logger, inst *avd.Instance, enabled bool) []string {
	if !root.CurrentPlatform().Windows() || !enabled {
		return nil
	}
	args := []string{"-global", "virtio-blk-pci.ioeventfd=off"}
	cpus, ok := inst.CPU()
	if !ok || cpus < 1 || cpus > CSTMaxCPUs {
		log.Warnf("实例 %d 读不出 CPU 核数（hw.cpu.ncore），这次开机不带空闲状态表", inst.Index)
		return args
	}
	rel, err := WriteCSTTable(filepath.Dir(r.EmulatorExe()), inst.Dir, cpus)
	if err != nil {
		log.Warnf("实例 %d 这次开机不带空闲状态表: %v", inst.Index, err)
		return args
	}
	return append(args, "-acpitable", "file="+rel)
}
