package hostlaunch

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"modavd/internal/avd"
	emubridge "modavd/internal/emu/bridge"
	"modavd/internal/emu/contract"
	"modavd/internal/emu/guesttune"
	"modavd/internal/engine"
	"modavd/internal/errs"
	"modavd/internal/guestctl"
	"modavd/internal/root"
)

// InsertLauncherArgs keeps emulator flags ahead of the QEMU argument boundary.
func InsertLauncherArgs(args []string, extra ...string) []string {
	if at := slices.Index(args, "-qemu"); at >= 0 {
		return slices.Insert(args, at, extra...)
	}
	return append(args, extra...)
}

const balloonDevice = "virtio-balloon-pci,free-page-reporting=on"

// SDKArgs is the emulator.exe argument list: AUTO-MAS build_launch_args item for item, then no netsim (each
// switch was verified on real instances; the long reasons for AUTO-MAS's switches are in its docstring):
//   - cold boot (-no-snapshot), like MAS does with LDPlayer / MuMu every round;
//   - no boot animation (-no-boot-anim) without a window, and on Windows with one too: there the manager's boot
//     cover hides the window until the boot is done (overlay.go), so nobody sees it, and without it the boot
//     completes 1–2.5 s sooner (12-11, a windowed 4-core instance: 27.3–28.7 -> 26.2 s until start returns). The
//     cover is Windows only (overlay_other.go), so a window elsewhere keeps the animation as its only sign of
//     progress (skipBootAnim);
//   - -audio none and -feature -VirtioSndCard: no host sound and no guest sound card (the image's virtio-snd ignores
//     hw.audio*); qemu CPU on the 1999 main screen 147% -> 104%. Both are left out only for a boot that gets sound
//     (o.Sound): the instance's sound mode (avd.SoundModeMeta; ModAVD/ModAVD#226, #373) is "always", or "window"
//     and this boot has the window; the emulator shows its volume button exactly when it was not started with
//     -audio none;
//   - -save-path: the folder the emulator's screenshot button saves to (o.SavePath, hostlaunch.ScreenshotSavePath;
//     ModAVD/ModAVD#231); left out when empty, and the emulator keeps its own default;
//   - -memory: the instance's own setting (avd.MemoryFor), hw.ramSize is left alone;
//   - the Windows balloon (free page reporting) is on; QuickbootFileBacked has to be off for it, or the guest RAM is
//     a file mapping whose pages qemu cannot drop;
//   - VulkanBatchedDescriptorSetUpdate: without it Endfield's render thread spent 67.5% in synchronous
//     vkAllocateDescriptorSets round trips;
//   - disk write-through: the guest sends no flushes, yet a hard kill keeps what was written (nobarrier broke 3/3
//     AVDs, this 6/6 survived). Everything after -qemu belongs to QEMU, so it comes last;
//   - no netsim (-WiFiPacketStream, -BluetoothEmulation, -Uwb): all emulators of a Windows user share one netsimd
//     (found in TMPDIR, else %LOCALAPPDATA%\Temp), and once it wedges no instance on the machine boots (ModAVDManager
//     #32). Wi-Fi then comes from the emulator's own hostapd and slirp, where it falls back when netsim is unreachable;
//     no Bluetooth, which the first boot turns off anyway. Uwb is on in the SDK defaults, only the image keeps it off.
//
// qemuExtra comes last, still inside the -qemu part: the manager's own QEMU arguments (hostlaunch.SyncIOArgs).
//
// On Windows the guest kernel also gets tsc=nowatchdog (tscNoWatchdogArgs).
//
// The window is not an instance option: it is decided at boot by whoever starts it.
func SDKArgs(avdName string, console, memoryMB int, o ArgsOptions, qemuExtra ...string) []string {
	args := []string{
		"-avd", avdName,
		"-no-snapshot",
		"-gpu", "host",
		"-ports", fmt.Sprintf("%d,%d", console, console+1),
		"-grpc", strconv.Itoa(console + 2),
		"-grpc-use-token",
	}
	if !o.Sound {
		args = append(args, "-audio", "none")
	}
	args = append(args, "-memory", strconv.Itoa(memoryMB))
	if o.SavePath != "" {
		args = append(args, "-save-path", o.SavePath)
	}
	if o.Headless {
		args = append(args, "-no-window")
	}
	if skipBootAnim(o.Headless, root.CurrentPlatform().Windows()) {
		args = append(args, "-no-boot-anim")
	}
	if p := root.CurrentPlatform(); p.MirrorOS == "macos" && p.GuestABI == "arm64-v8a" {
		// API35 uses guest ANGLE over Vulkan/MoltenVK for GLES3.1 on Apple
		// Silicon. -gpu host alone selects the older host GLES translation path.
		args = append(args, "-feature", "GuestAngle,Vulkan")
	}
	args = append(args, "-feature", "-QuickbootFileBacked")
	if !o.Sound {
		args = append(args, "-feature", "-VirtioSndCard")
	}
	args = append(args,
		"-feature", "VulkanBatchedDescriptorSetUpdate",
		"-feature", "-WiFiPacketStream",
		"-feature", "-BluetoothEmulation",
		"-feature", "-Uwb",
		"-qemu",
		"-global", "virtio-blk-device.write-cache=off",
		"-global", "virtio-blk-device.config-wce=off",
	)
	// Google's stock QEMU does not implement ModAVD's custom balloon property.
	if root.CurrentPlatform().Windows() {
		args = append(args, "-device", balloonDevice)
	}
	if root.CurrentPlatform().MirrorOS == "win" {
		args = append(args, tscNoWatchdogArgs...)
	}
	return append(args, qemuExtra...)
}

// skipBootAnim: the boot animation is left out without a window, and with one where the boot cover hides it (Windows).
func skipBootAnim(headless, bootCover bool) bool { return headless || bootCover }

// ArgsOptions are the per-boot choices of SDKArgs. The zero value is a windowed boot without sound or
// screenshot folder.
type ArgsOptions struct {
	NextPlay            bool
	NextRamdisk         string
	NextServiceID       string
	NextDeviceNames     avd.DeviceNames
	NextDeviceProfile   string
	NextGraphics        string // the graphics backend chosen for the instance, "" to leave the engine's default alone
	NextLinkerAlias     bool
	NextDigitalis       string
	PreviousDigitalis   string
	NextDigitalisTry    string   // lets the guest try Digitalis again after an unfinished boot (guestctl.DigitalisTry), "" to leave that to its marker
	NextInstaller       []string // IDs of the package installer modules this Next boot may use
	NextHostComposerOff bool     // opt out of gfxstream composition on this Next boot
	NextBalloon         bool     // enable free page reporting on this Next boot
	NextMinitouch       bool     // allow adb shell to write only the primary touchscreen on this Next boot
	NextSystemGPUMemory bool     // let the guest allocate graphics memory from every heap, not only the device-local ones
	NextWiFi            bool     // give this Next boot a second NIC that the guest module turns into Wi-Fi
	NextControl         string   // file name of the control socket in the launcher's folder (guestctl); "" for none
	NextWork            string   // what the guest program does by itself after the boot (guestctl.WorkPlan.Arg), "" for nothing
	Headless            bool     // no window
	Sound               bool     // this boot gets host sound and a guest sound card (avd.SoundMode.Card)
	SavePath            string   // -save-path; "" leaves it out
	GPUMode             string   // avd.Instance.GPUMode; only the new engine reads it (NextGPU)
}

// tscNoWatchdogArgs keeps the guest on the TSC clocksource for the whole run (ModAVD/ModAVD#110). WHPX gives the
// guest no kvm-clock, so when the kernel's clocksource watchdog drops the TSC the only clock left is the HPET, which
// QEMU emulates: every clock read exits to the host. The watchdog compares the TSC against that HPET and gives up on
// the TSC when an HPET read is slow three times in a row ("hpet read-back delay ..., attempt 3, marking unstable"),
// which a busy host eventually causes. On a production instance it happened after 13.8 hours; from then on
// Arknights' render thread spent 72% of its time in read_hpet and the game fell to about 5 fps until the next cold
// boot. tsc=nowatchdog only takes the TSC out of the watchdog; the boot-time TSC synchronization check still runs, so
// vCPUs whose TSCs really differ are still caught (unlike tsc=reliable, which skips that check too). "-append" after
// -qemu is merged into the kernel command line by the emulator, not passed on to QEMU as a replacement.
//
// The new engine's guest runs under the same WHPX with the same emulated HPET, and its launcher adds tsc=reliable for
// KVM only, so its kernel command line gets the parameter too (nextArgsFor, ModAVD/ModAVD#821).
const tscNoWatchdog = "tsc=nowatchdog"

var tscNoWatchdogArgs = []string{"-append", tscNoWatchdog}

// nextRendererFeatures is the new engine's -renderer-features value. It is one
// argument: the features are separated by ';' inside it.
const nextRendererFeatures = "VulkanAllocateUncachedHostVisibleAsCached:enabled;" +
	"VulkanAstcEmulation:enabled;VulkanEtc2Emulation:enabled"

// NextArgs is the new engine's emulator.exe argument list: the set
// verified on a real boot that could boot and run games. Only these are passed;
// the classic engine's own switches (snapshot, screenshot shared memory, its
// -qemu passthrough) mean nothing to it.
//
// The engine never gets a window of its own: -no-window is always there, and
// the manager starts its window program separately (ENGINE-DESIGN §7.7, B6).
// o.Headless and o.SavePath are classic choices and are not used here.
//
// Ignore arbitrary qemuExtra. Only the verified Win32 balloon goes after
// -qemu, and only on a boot that carries the guest module loader.
func NextArgs(avdName string, console, memoryMB int, o ArgsOptions, qemuExtra ...string) ([]string, error) {
	return nextArgsFor(engine.Next.Runtime().Process, avdName, console, memoryMB, o)
}

func nextArgsFor(process engine.ProcessModel, avdName string, console, memoryMB int, o ArgsOptions) ([]string, error) {
	gpu, err := NextGPU(o.GPUMode)
	if err != nil {
		return nil, err
	}
	if process == engine.DarwinNextProcess {
		return macNextArgs(avdName, console, memoryMB, gpu, o)
	}
	args := []string{
		"-avd", avdName,
		"-no-snapshot",
		"-gpu", gpu,
		"-ports", fmt.Sprintf("%d,%d", console, console+1),
		"-grpc", strconv.Itoa(console + 2),
		"-grpc-use-token",
	}
	// The launcher puts each -append value on the guest kernel command line as it is (launch_qemu/kernel_device.cc);
	// one value holds all of ours.
	var boot []string
	rendererFeatures := nextRendererFeatures
	if o.NextPlay {
		boot = append(boot, fmt.Sprintf("sysctl.vm.dirty_expire_centisecs=%d sysctl.vm.dirty_writeback_centisecs=%d", guesttune.DirtyExpireCs, guesttune.DirtyWritebackCs))
		if o.NextRamdisk != "" {
			if o.NextGraphics == engine.GraphicsOpenGL {
				// The API 37 image needs GuestAngle with Minigbm, so the feature stays on. This one gives the guest the
				// host's OpenGL as well, for the driver that the boot argument selects.
				rendererFeatures += ";GuestVulkanOnly:disabled"
				boot = append(boot, avd.OpenGLBootArg)
			}
			if avd.DeviceNamesSupported(process) {
				boot = append(boot, strings.Fields(o.NextDeviceNames.BootArgs())...)
			}
			if profile, ok := avd.LookupDeviceProfile(o.NextDeviceProfile); ok {
				boot = append(boot, avd.DeviceProfileBootArg+profile.ID)
			}
			if o.NextLinkerAlias && process == engine.LinuxNextProcess {
				boot = append(boot, contract.NextLinkerBootArg)
			}
			if emubridge.IsDigest(o.NextServiceID) {
				boot = append(boot, contract.NextServiceBootArg+o.NextServiceID)
			}
			if emubridge.IsDigest(o.NextDigitalis) {
				boot = append(boot, contract.NextDigitalisBootArg+o.NextDigitalis)
				if process == engine.WindowsNextProcess && o.PreviousDigitalis != o.NextDigitalis && emubridge.IsDigest(o.PreviousDigitalis) {
					boot = append(boot, contract.NextDigitalisBootArg+o.PreviousDigitalis)
				}
				if process == engine.WindowsNextProcess && o.NextDigitalisTry != "" {
					boot = append(boot, o.NextDigitalisTry)
				}
			}
			if process == engine.WindowsNextProcess {
				for _, id := range o.NextInstaller {
					if emubridge.IsDigest(id) {
						boot = append(boot, contract.NextInstallerBootArg+id)
					}
				}
			}
			if o.NextMinitouch {
				boot = append(boot, contract.NextMinitouchBootArg)
			}
			if o.NextWork != "" && o.NextControl != "" && process == engine.WindowsNextProcess {
				boot = append(boot, o.NextWork)
			}
		}
	}
	if process == engine.WindowsNextProcess {
		boot = append(boot, tscNoWatchdog)
	}
	if len(boot) > 0 {
		args = append(args, "-append", strings.Join(boot, " "))
	}
	if o.NextPlay && o.NextRamdisk != "" {
		args = append(args, "-ramdisk", o.NextRamdisk)
	}
	if o.NextGraphics == engine.GraphicsVulkan {
		args = append(args, "-feature", "GuestAngle,Vulkan")
	}
	if !o.Sound {
		// -no-audio, not -audio none: the new launcher still turns the mixer on
		// with -audio none.
		args = append(args, "-no-audio")
	}
	args = append(args, "-memory", strconv.Itoa(memoryMB))
	if spec, _ := engine.For(engine.Next); memoryMB < spec.LowRAMBelow {
		args = append(args, "-lowram")
	}
	args = append(args,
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
		"-feature", "-QuickbootFileBacked",
		"-feature", "VulkanBatchedDescriptorSetUpdate",
		"-feature", "-WiFiPacketStream",
		"-feature", "-BluetoothEmulation",
		"-feature", "-Uwb",
		"-renderer-features", rendererFeatures,
	)
	if o.NextSystemGPUMemory {
		// The launcher turns this on for AMD GPUs. KVM needs it, WHPX does not. It hides the memory types that are not
		// device local, so a game that has used up the others runs out of memory (ModAVD/ModAVD#904).
		args = append(args, "-feature", "-VulkanAllocateDeviceMemoryOnly")
	}
	wifi := o.NextWiFi && o.NextPlay && o.NextRamdisk != "" && process == engine.WindowsNextProcess
	if wifi {
		// Without netsim there is no access point behind the image's own wlan0. This keeps the image from creating it.
		args = append(args, "-feature", "-VirtioWifi")
	}
	if process == engine.LinuxNextProcess {
		args = append(args, "-no-qt")
	}
	var qemu []string
	if o.NextBalloon && o.NextPlay && o.NextRamdisk != "" && process == engine.WindowsNextProcess {
		qemu = append(qemu, "-device", balloonDevice+",ioeventfd=off")
	}
	if o.NextHostComposerOff {
		// The launcher creates gpu0 with the composer enabled. -set replaces
		// that device option before QEMU realizes it, without disabling Vulkan.
		qemu = append(qemu, "-set", "device.gpu0.x-gfxstream-composer=off")
	}
	if wifi {
		// The NIC ksu.NextWiFi makes wlan0 from (ModAVD/ModAVD#834). Its address differs from the one of the mobile
		// data next to it. No IPv6: the host may have no route for it, and the guest would try it (ModAVD/ModAVD#717).
		qemu = append(qemu, "-netdev", "user,id=modavdwifi,ipv6=off,dhcpstart=10.0.2.16",
			"-device", "virtio-net-pci,netdev=modavdwifi,addr=0x"+contract.NextWiFiSlot)
	}
	if o.NextControl != "" && o.NextPlay && o.NextRamdisk != "" && process == engine.WindowsNextProcess {
		// The launcher splits -qemu on spaces and a socket path is short, so this one is relative (SpawnPlan.Dir).
		qemu = append(qemu, "-chardev", "socket,id=modavdctl,server=on,wait=off,path="+o.NextControl,
			"-device", "virtserialport,chardev=modavdctl,name="+guestctl.PortName)
	}
	if len(qemu) > 0 {
		// Unlike Classic, the Next launcher consumes one -qemu value and splits it on spaces.
		args = append(args, "-qemu", strings.Join(qemu, " "))
	}
	return args, nil
}

// NextGPU maps avd.Instance.GPUMode to the new engine's -gpu value: hardware
// rendering is "host", software rendering is "software". auto is refused: it
// may pick a renderer that has not been verified, so every other setting is
// refused instead of guessed. swiftshader and swiftshader_indirect are refused
// too: nothing in the manager writes them, so they are not known-good input.
func NextGPU(mode string) (string, error) {
	m := strings.ToLower(strings.TrimSpace(mode))
	switch {
	case m == "host":
		return "host", nil
	case m == "software":
		return "software", nil
	case m == "":
		return "", errs.New(errs.Unsupported, "此实例未设置图形渲染方式").
			WithAdvice("请关闭实例，重新设置渲染方式后再开机，做法见 https://modavd.github.io/guide/faq#gpu-driver")
	default:
		return "", errs.Newf(errs.Unsupported, "新引擎不支持此实例的图形渲染方式 %q", mode).
			WithAdvice("请关闭实例，重新设置渲染方式后再开机，做法见 https://modavd.github.io/guide/faq#gpu-driver")
	}
}
