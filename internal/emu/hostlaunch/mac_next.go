package hostlaunch

import (
	"fmt"
	"strconv"

	"modavd/internal/errs"
)

// N11 on Apple silicon needs HVF and its own authenticated gRPC endpoint.
// Use the cold-boot flags verified with P37. No module, shared-video,
// Windows renderer or extra QEMU arguments are forwarded.
func macNextArgs(avd string, console, memory int, gpu string, o ArgsOptions) ([]string, error) {
	if gpu != "host" {
		return nil, errs.New(errs.Unsupported, "macOS Next 仅支持硬件渲染，请把 hw.gpu.mode 设为 host")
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
	if !o.Sound {
		args = append(args, "-no-audio")
	}
	return args, nil
}
