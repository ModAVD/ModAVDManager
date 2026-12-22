//go:build !darwin

package precheck

import (
	"context"

	"modavd/internal/root"
)

func (c *Checker) platformCheckItems(_ bool) []CheckItem { return nil }

func (c *Checker) graphicsItem(ctx context.Context, useCache bool) CheckItem {
	// Only Windows implements the child probe. A missing Linux probe
	// says nothing about the host driver or the emulator's renderer.
	if root.CurrentPlatform().Linux() {
		return CheckItem{ID: "vulkan", Title: "显卡 Vulkan", Reason: "当前平台暂不支持 Vulkan 探测"}
	}
	return vulkanItemFromProbe(c.probeVulkan(ctx, useCache))
}
