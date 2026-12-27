package report

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"modavd/internal/testutil"
)

const (
	vkGuestOOM          = "ERROR   | Vulkan OOM: source=guest result=-2 requestBytes=18874368 memoryType=2"
	vkHostOOM           = "Vulkan OOM: source=external result=-1 requestBytes=4096 memoryType=0"
	vkAllocationFailure = "vkAllocateMemory failed: VK_ERROR_OUT_OF_DEVICE_MEMORY (-2), guestSize=4294967313, guestMemoryTypeIndex=2, hostSize=4294971392, hostMemoryTypeIndex=3, hostPropertyFlags=0xe, hostHeapIndex=1, hostHeapSize=17069447168"
	vkExternalOOM       = "allocExternalMemory: failed in vkAllocateMemory: VK_ERROR_OUT_OF_DEVICE_MEMORY (-2), allocationSize=4294967296, memoryTypeIndex=3"
	vkStagingOOM        = "create: failed in vkAllocateMemory: VK_ERROR_OUT_OF_HOST_MEMORY [-1]"
	vkReadbackOOM       = "readColorBufferPixelsScaledGpu: vkAllocateMemory failed with VK_ERROR_OUT_OF_DEVICE_MEMORY"
	vkLost              = "ERROR   | Encountered device lost."
	vkSubmitLost        = "WARNING | dispatchVkQueueSubmit failed: VK_ERROR_DEVICE_LOST [-4]"
)

func TestVulkanLogErrors(t *testing.T) {
	for _, tc := range []struct{ log, want string }{
		{vkAllocationFailure, "VK_ERROR_OUT_OF_DEVICE_MEMORY"},
		{"ERROR | " + strings.Replace(vkAllocationFailure, "DEVICE_MEMORY (-2)", "HOST_MEMORY (-1)", 1), "VK_ERROR_OUT_OF_HOST_MEMORY"},
		{vkGuestOOM, "VK_ERROR_OUT_OF_DEVICE_MEMORY"},
		{vkHostOOM, "VK_ERROR_OUT_OF_HOST_MEMORY"},
		{vkExternalOOM, vkDeviceMemory},
		{"ERROR | " + vkStagingOOM, vkHostMemory},
		{vkStagingOOM, vkHostMemory},
		{"ERROR | create: failed in vkAllocateMemory: VK_ERROR_OUT_OF_DEVICE_MEMORY [-2]", vkDeviceMemory},
		{"[    1.234567][   T12] messageERROR   | " + vkReadbackOOM, vkDeviceMemory},
		{vkReadbackOOM, vkDeviceMemory},
		{"[    1.234567] binder: 123" + vkSubmitLost, "VK_ERROR_DEVICE_LOST"},
		{"<6>[  23.056789] kernel messageERROR | " + vkExternalOOM, vkDeviceMemory},
		{strings.Replace(vkExternalOOM, "(-2)", "(-1)", 1), ""},
		{strings.Replace(vkExternalOOM, "vkAllocateMemory", "vkMapMemory", 1), ""},
		{strings.TrimSuffix(vkExternalOOM, ", memoryTypeIndex=3"), ""},
		{strings.Replace(vkStagingOOM, "[-1]", "[-2]", 1), ""},
		{"INFO | " + vkReadbackOOM, ""},
		{"unrelated text " + vkSubmitLost, ""},
		{"[    1.234567] ERROR | ignoring " + vkLost, ""},
		{vkReadbackOOM + " example only", ""},
		{vkSubmitLost, "VK_ERROR_DEVICE_LOST"},
		{vkLost, "VK_ERROR_DEVICE_LOST"},
		{strings.Join([]string{vkSubmitLost, vkAllocationFailure, vkGuestOOM, vkHostOOM, vkLost}, "\r\n"),
			"VK_ERROR_OUT_OF_HOST_MEMORY VK_ERROR_OUT_OF_DEVICE_MEMORY VK_ERROR_DEVICE_LOST"},
		{strings.Replace(vkAllocationFailure, "(-2)", "(-1)", 1), ""},
		{strings.Replace(vkGuestOOM, "result=-2", "result=-20", 1), ""},
		{strings.Replace(vkGuestOOM, "guest", "unknown", 1), ""},
		{strings.TrimSuffix(vkGuestOOM, " memoryType=2"), ""},
		{strings.Replace(vkSubmitLost, "[-4]", "[-2]", 1), ""},
		{"INFO | " + vkAllocationFailure, ""},
		{"ERROR | ignoring " + vkLost, ""},
		{vkLost + " example only", ""},
		{"*** SIGABRT received ***\nW Unity : Vulkan - Suboptimal memory type used for buffer because of low memory\nE Unity : Vulkan - Out of memory!\nW MESA: on_vkAllocateMemory:4183: Allocation failure -2", ""},
	} {
		if got := vulkanLogErrors([]byte(tc.log)); got != tc.want {
			t.Errorf("log %q: got %q, want %q", tc.log, got, tc.want)
		}
	}
}

// Keep WHPX matches even on long or cut lines. Don't treat an incomplete
// Vulkan message as a complete one just because the copy ended there.
func TestEmulatorLogErrorsTruncated(t *testing.T) {
	path := filepath.Join(testutil.TempDir(t), "fixture.log")
	const denied = "WHPX: Failed to setup partition, hr=80070005"
	putDiagnosticFile(t, path, strings.Repeat("x", 1<<20)+denied+"\n"+vkHostOOM+"\n"+vkLost)
	if refused, codes := emulatorLogErrors(path, true); !refused || codes != "VK_ERROR_OUT_OF_HOST_MEMORY" {
		t.Errorf("long and cut: %v %q", refused, codes)
	}
	putDiagnosticFile(t, path, denied)
	if refused, codes := emulatorLogErrors(path, true); !refused || codes != "" {
		t.Errorf("cut WHPX: %v %q", refused, codes)
	}
}

func TestCollectVulkanLogErrors(t *testing.T) {
	r := testutil.TempDir(t)
	logDir := filepath.Join(r, "logs")
	const boot = "mas_1-20261226-053509.log"
	const lostOnly = "mas_1-20261226-053029.log"
	const old = "mas_1-20261226-050000.log"
	for name, content := range map[string]string{
		boot:                        vkAllocationFailure + "\n" + vkExternalOOM + "\n" + vkGuestOOM + "\n" + vkLost + "\n",
		lostOnly:                    vkLost,
		old:                         vkHostOOM + strings.Repeat("\n", 2048),
		"mas_2-20261226-053509.log": vkHostOOM,
	} {
		putDiagnosticFile(t, filepath.Join(logDir, name), content)
	}
	saved := logCapBytes
	t.Cleanup(func() { logCapBytes = saved })
	logCapBytes = 1024
	c := &collector{root: r, stage: testutil.TempDir(t), opt: CollectOptions{Instances: []int{1}}}
	if err := c.emulatorLogs(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(c.stage, "logs", old)); !os.IsNotExist(err) {
		t.Fatalf("budget did not exclude old log: %v", err)
	}
	got := strings.Join(c.lines, "\n")
	if !strings.Contains(got, "  "+boot+"  VK_ERROR_OUT_OF_DEVICE_MEMORY VK_ERROR_DEVICE_LOST\n") ||
		!strings.Contains(got, "  "+lostOnly+"  VK_ERROR_DEVICE_LOST\n") ||
		strings.Count(got, "VK_ERROR_OUT_OF_DEVICE_MEMORY") != 1 || strings.Count(got, "VK_ERROR_DEVICE_LOST") != 2 ||
		strings.Contains(got, "VK_ERROR_OUT_OF_HOST_MEMORY") || strings.Contains(got, "guestSize=") ||
		strings.Contains(got, "allocationSize=") ||
		strings.Contains(got, "requestBytes=") || strings.Contains(got, "Encountered device lost.") {
		t.Errorf("unexpected summary:\n%s", got)
	}
}

func TestCollectVulkanIgnoresOtherLogs(t *testing.T) {
	c := &collector{root: testutil.TempDir(t), stage: testutil.TempDir(t)}
	files := []string{
		"logcat-mas_1-20261226-053509.txt",
		"modavd-bridge-1-20261226-053509.log",
		"other-20261226-053509.log",
	}
	for _, name := range files {
		putDiagnosticFile(t, filepath.Join(c.root, "logs", name), vkHostOOM)
	}
	if err := c.emulatorLogs(); err != nil {
		t.Fatal(err)
	}
	for _, name := range files {
		if _, err := os.Stat(filepath.Join(c.stage, "logs", name)); err != nil {
			t.Fatal(err)
		}
	}
	if got := strings.Join(c.lines, "\n"); strings.Contains(got, "Vulkan") || strings.Contains(got, "VK_ERROR_") {
		t.Errorf("unexpected Vulkan summary:\n%s", got)
	}
}
