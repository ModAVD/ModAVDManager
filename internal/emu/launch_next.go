package emu

import (
	"fmt"
	"strconv"
	"strings"

	"modavd/internal/adb"
	"modavd/internal/engine"
	"modavd/internal/errs"
	"modavd/internal/host"
	"modavd/internal/root"
)

// nextRendererFeatures is the new engine's -renderer-features value. It is one
// argument: the features are separated by ';' inside it.
const nextRendererFeatures = "VulkanAllocateUncachedHostVisibleAsCached:enabled;" +
	"VulkanAstcEmulation:enabled;VulkanEtc2Emulation:enabled"

// nextLaunchArgs is the new engine's emulator.exe argument list: the set
// verified on a real boot that could boot and run games. Only these are passed;
// the classic engine's own switches (snapshot, screenshot shared memory, its
// -qemu passthrough) mean nothing to it.
//
// The engine never gets a window of its own: -no-window is always there, and
// the manager starts its window program separately (ENGINE-DESIGN §7.7, B6).
// o.headless and o.savePath are classic choices and are not used here.
//
// This WIP deliberately disables the launcher's EncryptUserData feature. It
// stops the qemu.encrypt boot property from being injected, but it does not
// remove encryptionkey.img from the system image or rewrite an existing
// encrypted userdata image. Those guest-image and migration changes must land
// separately before this can be considered a complete plaintext-data mode.
//
// qemuExtra is the new engine's -qemu passthrough: the first version passes
// nothing through (qemuPassthroughArgs returns none for it), so it is ignored.
func nextLaunchArgs(avdName string, console, memoryMB int, o launchOptions, qemuExtra ...string) ([]string, error) {
	gpu, err := nextGPU(o.gpuMode)
	if err != nil {
		return nil, err
	}
	args := []string{
		"-avd", avdName,
		"-no-snapshot",
		"-gpu", gpu,
		"-ports", fmt.Sprintf("%d,%d", console, console+1),
		"-grpc", strconv.Itoa(console + 2),
		"-grpc-use-token",
	}
	if o.nextPlay {
		args = append(args, "-append", fmt.Sprintf("sysctl.vm.dirty_expire_centisecs=%d sysctl.vm.dirty_writeback_centisecs=%d", guestDirtyExpireCs, guestDirtyWritebackCs))
		if o.nextRamdisk != "" {
			if isSHA256Hex(o.nextServiceID) {
				args[len(args)-1] += " " + nextServiceArg + o.nextServiceID
			}
			args = append(args, "-ramdisk", o.nextRamdisk)
		}
	}
	if !o.sound {
		// -no-audio, not -audio none: the new launcher still turns the mixer on
		// with -audio none.
		args = append(args, "-no-audio")
	}
	args = append(args, "-memory", strconv.Itoa(memoryMB))
	if spec, _ := engine.For(engine.Next); memoryMB < spec.LowRAMBelow {
		args = append(args, "-lowram")
	}
	return append(args,
		"-no-boot-anim",
		"-no-metrics",
		"-no-netsim",
		"-no-window",
		// The guest kernel console goes to the engine's stdout, which is the instance's emulator log. A guest that
		// dies before adb (WHPX "Unexpected VP exit code 4" a few seconds into boot on a user's machine) leaves
		// nothing else: the kernel logs the problem report and stop_record save are read through adb.
		"-show-kernel",
		// The screenshot shared memory: the new engine's console has no
		// "screenrecord webrtc start", so the bundled capture library cannot ask
		// for it on demand as it does on the classic engine. Always on; measured
		// cost is within noise (ModAVD/ModAVD#576 A8).
		"-share-vid",
		"-feature", "-EncryptUserData",
		"-feature", "-QuickbootFileBacked",
		"-feature", "VulkanBatchedDescriptorSetUpdate",
		"-feature", "-WiFiPacketStream",
		"-feature", "-BluetoothEmulation",
		"-feature", "-Uwb",
		"-renderer-features", nextRendererFeatures,
	), nil
}

// nextGPU maps config.ini's hw.gpu.mode to the new engine's -gpu value: hardware
// rendering is "host", software rendering is "software". auto is refused: it
// may pick a renderer that has not been verified, so every other setting is
// refused instead of guessed. swiftshader and swiftshader_indirect are refused
// too: nothing in the manager writes them, so they are not known-good input.
func nextGPU(mode string) (string, error) {
	m := strings.ToLower(strings.TrimSpace(mode))
	switch {
	case m == "host":
		return "host", nil
	case m == "software":
		return "software", nil
	case m == "":
		return "", errs.New(errs.Unsupported, "新引擎只支持硬件渲染（host）和软件渲染（software），这个实例没有设置 hw.gpu.mode").
			WithAdvice("关闭实例后，把实例目录里 config.ini 的 hw.gpu.mode 改成 host 或 software，再开机")
	default:
		return "", errs.Newf(errs.Unsupported, "新引擎只支持硬件渲染（host）和软件渲染（software），这个实例的渲染设置是 %q", mode).
			WithAdvice("关闭实例后，把实例目录里 config.ini 的 hw.gpu.mode 改成 host 或 software，再开机")
	}
}

// nextOps is the new engine on the emu side: its launch arguments (B4). Process
// claiming is B5 and is not implemented here.
type nextOps struct{}

func (nextOps) Spec() engine.Spec {
	s, _ := engine.For(engine.Next)
	return s
}

func (nextOps) LaunchArgs(avdName string, console, memoryMB int, o launchOptions, qemuExtra ...string) ([]string, error) {
	return nextLaunchArgs(avdName, console, memoryMB, o, qemuExtra...)
}

func (nextOps) ClaimProcess(r *root.Root, p host.Process, i int) bool {
	// Only the runtime file in the root's own discovery directory: no run lock,
	// no executable, no command line (ENGINE-DESIGN §7.5).
	return adb.QemuBelongsToNext(r, p, i)
}
