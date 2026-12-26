package report

import (
	"errors"
	"fmt"

	"modavd/internal/emu"
	"modavd/internal/host"
)

// sectionGPUMemory: a game that runs out of graphics memory just closes. On an integrated GPU the dedicated part is
// often only 512 MB, which Win32_VideoController does not say (ModAVD/ModAVD#904).
const sectionGPUMemory = "显存"

// hostGPUMemories and hostVulkanMemory read it (variables so tests can give their own; the second starts this program
// again, which must not happen in a test).
var (
	hostGPUMemories  = host.GPUMemories
	hostVulkanMemory = emu.VulkanMemory
)

func (c *collector) gpuMemory() error {
	c.section(sectionGPUMemory)
	list, err := hostGPUMemories()
	if errors.Is(err, errors.ErrUnsupported) {
		c.L("只有 Windows 有")
		return nil
	}
	if err != nil {
		return err
	}
	if len(list) == 0 {
		c.L("没有找到硬件显卡")
		return nil
	}
	for _, m := range list {
		c.L(fmt.Sprintf("%s：专用 %s，已用 %s；共享（从内存里借）最多 %s，已用 %s", m.Name,
			formatSize(float64(m.Dedicated)), usedSize(m.DedicatedUsed), formatSize(float64(m.Shared)), usedSize(m.SharedUsed)))
	}
	c.L("已用是整台电脑所有程序的合计，生成问题包时读的")
	cards, err := hostVulkanMemory(c.ctx)
	if err != nil {
		c.L("Vulkan 内存堆：没读到（" + errText(err) + "）")
		return nil
	}
	for _, card := range cards {
		var local, system uint64
		for _, h := range card.Heaps {
			if h.DeviceLocal {
				local += h.Size
			} else {
				system += h.Size
			}
		}
		c.L(fmt.Sprintf("Vulkan 内存堆（%s）：显存类 %s，普通内存类 %s", card.Name, formatSize(float64(local)), formatSize(float64(system))))
	}
	return nil
}

func usedSize(n *uint64) string {
	if n == nil {
		return "没读到"
	}
	return formatSize(float64(*n))
}
