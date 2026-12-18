//go:build !darwin

package precheck

import "context"

func (c *Checker) platformCheckItems() []CheckItem { return nil }

func (c *Checker) graphicsItem(ctx context.Context, useCache bool) CheckItem {
	return vulkanItemFromProbe(c.probeVulkan(ctx, useCache))
}
