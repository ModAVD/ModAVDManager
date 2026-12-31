package hostlaunch

import (
	"fmt"
	"slices"
	"strconv"

	"modavd/internal/engine"
	"modavd/internal/errs"
)

// N11 on Apple silicon needs HVF and its own authenticated gRPC endpoint.
// Use the cold-boot flags verified with P37. No module,
// Windows renderer or extra QEMU arguments are forwarded.
func macNextArgs(avd string, console, memory int, gpu string, o ArgsOptions) ([]string, error) {
	if gpu == "software" && !slices.Contains(engine.RenderModes(engine.DarwinNextProcess), engine.RenderSoftware) {
		return nil, errs.New(errs.Unsupported, "macOS 上的新引擎仅支持硬件渲染，请将此实例的图形渲染方式设为硬件")
	}
	if o.NextRamdisk != "" || o.NextServiceID != "" || o.NextBalloon || o.NextHostComposerOff || o.NextLinkerAlias {
		return nil, errs.New(errs.Unsupported, "macOS Next 仅支持原版 Android 17 Google Play 镜像和默认设备参数")
	}
	args := []string{
		"-avd", avd, "-no-snapshot", "-no-window",
		"-memory", strconv.Itoa(memory),
		"-ports", fmt.Sprintf("%d,%d", console, console+1),
		"-grpc", strconv.Itoa(console + 2), "-grpc-use-token",
		"-accel", "on", "-gpu", "host", "-no-netsim", "-no-metrics",
	}
	if o.DarwinSharedVideo {
		// Heavy Unity titles otherwise allocate Vulkan descriptor sets
		// synchronously, serializing the guest render threads on the host.
		args = append(args, "-share-vid", "-feature", "VulkanBatchedDescriptorSetUpdate")
	}
	if !o.Sound {
		args = append(args, "-no-audio")
	}
	return args, nil
}
