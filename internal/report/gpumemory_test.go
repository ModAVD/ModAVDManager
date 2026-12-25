package report

import (
	"context"
	"errors"
	"strings"
	"testing"

	"modavd/internal/emu/precheck"
	"modavd/internal/host"
)

// The real one starts this program again, here the test binary.
func init() {
	hostVulkanMemory = func(context.Context) ([]precheck.VulkanDevice, error) { return nil, nil }
}

func TestGPUMemorySection(t *testing.T) {
	saved, savedVulkan := hostGPUMemories, hostVulkanMemory
	t.Cleanup(func() { hostGPUMemories, hostVulkanMemory = saved, savedVulkan })
	hostVulkanMemory = func(context.Context) ([]precheck.VulkanDevice, error) {
		return []precheck.VulkanDevice{{Name: "Integrated", Heaps: []precheck.VulkanHeap{
			{Size: 2 << 30}, {Size: 5 << 30, DeviceLocal: true}, {Size: 256 << 20, DeviceLocal: true}}}}, nil
	}
	used := func(mb uint64) *uint64 { mb <<= 20; return &mb }
	for name, tc := range map[string]struct {
		list []host.GPUMemory
		err  error
		want string
	}{
		"integrated and unread": {
			list: []host.GPUMemory{
				{Name: "Integrated", Dedicated: 512 << 20, Shared: 8 << 30, DedicatedUsed: used(463), SharedUsed: used(1536)},
				{Name: "Discrete", Dedicated: 12 << 30, Shared: 16 << 30},
			},
			want: "Integrated：专用 512.0 MB，已用 463.0 MB；共享（从内存里借）最多 8.00 GB，已用 1.50 GB\n" +
				"Discrete：专用 12.00 GB，已用 没读到；共享（从内存里借）最多 16.00 GB，已用 没读到\n" +
				"已用是整台电脑所有程序的合计，生成问题包时读的\n" +
				"Vulkan 内存堆（Integrated）：显存类 5.25 GB，普通内存类 2.00 GB",
		},
		"none":        {want: "没有找到硬件显卡"},
		"unsupported": {err: errors.ErrUnsupported, want: "只有 Windows 有"},
	} {
		t.Run(name, func(t *testing.T) {
			hostGPUMemories = func() ([]host.GPUMemory, error) { return tc.list, tc.err }
			c := &collector{ctx: context.Background()}
			if err := c.gpuMemory(); err != nil {
				t.Fatal(err)
			}
			if got := strings.Join(c.lines[2:], "\n"); got != tc.want {
				t.Fatalf("got:\n%s\nwant:\n%s", got, tc.want)
			}
		})
	}
	hostGPUMemories = func() ([]host.GPUMemory, error) { return nil, errors.New("driver") }
	if err := (&collector{ctx: context.Background()}).gpuMemory(); err == nil {
		t.Fatal("a driver error was not reported")
	}
	hostGPUMemories = func() ([]host.GPUMemory, error) { return []host.GPUMemory{{Name: "A"}}, nil }
	hostVulkanMemory = func(context.Context) ([]precheck.VulkanDevice, error) { return nil, errors.New("probe") }
	c := &collector{ctx: context.Background()}
	if err := c.gpuMemory(); err != nil || !strings.HasSuffix(strings.Join(c.lines, "\n"), "Vulkan 内存堆：没读到（probe）") {
		t.Fatalf("err %v, lines %q", err, c.lines)
	}
}
