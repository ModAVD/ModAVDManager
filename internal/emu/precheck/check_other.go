//go:build !darwin

package precheck

import (
	"context"

	"modavd/internal/host"
	"modavd/internal/root"
)

// platformCheckItems has the clock item only on a computer where something is wrong with it.
func (c *Checker) platformCheckItems(_ bool) []CheckItem {
	if o, err := hostBootOptions(); err == nil && o.PlatformClock() {
		return []CheckItem{clockItem()}
	}
	return nil
}

// clockItem: Windows runs with useplatformclock (ModAVD/ModAVD#888). Instances start all the same, only slower.
func clockItem() CheckItem {
	return CheckItem{ID: "clock", Title: "系统时钟", OK: checkOK(false),
		Reason: "Windows 启动选项 useplatformclock 已打开，实例可能变慢，CPU 占用也会变高",
		Advice: "用管理员身份打开终端，运行 " + host.PlatformClockFix + "，然后重启电脑"}
}

func (c *Checker) graphicsItem(ctx context.Context, useCache bool) CheckItem {
	// Only Windows implements the child probe. A missing Linux probe
	// says nothing about the host driver or the emulator's renderer.
	if root.CurrentPlatform().Linux() {
		return CheckItem{ID: "vulkan", Title: "显卡 Vulkan", Reason: "当前平台暂不支持 Vulkan 探测"}
	}
	r := c.probeVulkan(ctx, useCache)
	if r.ProbeError != "" || r.Error != "" || (r.Result != nil && *r.Result != 0) {
		c.log().Infof("Vulkan check: %s %s", r.ProbeError, r.Error)
		if r.Result != nil {
			c.log().Infof("Vulkan result: %d", *r.Result)
		}
	}
	return vulkanItemFromProbe(r)
}
