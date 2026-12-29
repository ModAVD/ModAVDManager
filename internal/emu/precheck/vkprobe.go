package precheck

// The Vulkan check: which GPUs Vulkan can use on this host. Port of AUTO-MAS app/utils/windows/vulkan_probe.py (the
// probe) and precheck.py probe_vulkan / vulkan_item_from_probe (the judgement).
//
// The probe runs in a child process (`modavd __vkprobe`): vulkan-1.dll loads the GPU drivers' ICDs into the process,
// and a broken driver may crash or hang it. Read only: vkCreateInstance / vkEnumeratePhysicalDevices /
// vkGetPhysicalDeviceProperties / vkDestroyInstance, nothing is installed or changed.

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"modavd/internal/emu/contract"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"

	"modavd/internal/host"
)

// VulkanProbeArg is the hidden subcommand the CLI routes to RunVulkanProbe.
const VulkanProbeArg = "__vkprobe"

const (
	vkStructureTypeApplicationInfo    = 0
	vkStructureTypeInstanceCreateInfo = 1
	vkAPIVersion10                    = 1 << 22 // VK_API_VERSION_1_0: every loader accepts it
	vkAPIVersion11                    = vkAPIVersion10 | 1<<12
	// VkPhysicalDeviceProperties is ~824 bytes with its limits; a generous buffer, only the head is read.
	vkPropertiesBufferBytes = 4096
	vkMemoryPropertiesBytes = 520 // VkPhysicalDeviceMemoryProperties
	vkDeviceTypeOffset      = 16
	vkDeviceNameOffset      = 20
	vkDeviceNameSize        = 256
	// VkPhysicalDeviceType: 4 = CPU (a software implementation such as SwiftShader / lavapipe); the others
	// (integrated, discrete, virtual GPU, other) count as hardware.
	vkDeviceTypeCPU = 4
	// Selecting a host GPU only offers real integrated / discrete adapters.
	vkDeviceTypeIntegrated = 1
	vkDeviceTypeDiscrete   = 2
)

var vkDeviceTypeNames = map[int]string{0: "其他", 1: "集成显卡", 2: "独立显卡", 3: "虚拟显卡", 4: "CPU"}

// vkProbeOutput is the JSON line of the probe (same fields as vulkan_probe.py).
type vkProbeOutput struct {
	Loaded  bool       `json:"loaded"`
	Result  int32      `json:"result"`
	Devices []vkDevice `json:"devices"`
	Error   string     `json:"error"`
}

type vkDevice struct {
	Name       string `json:"name"`
	Type       int32  `json:"type"`
	APIVersion string `json:"apiVersion"`
	VendorID   uint32 `json:"vendorId"`
	DeviceID   uint32 `json:"deviceId"`
	DeviceUUID string `json:"deviceUUID,omitempty"`
	// Index is the ordinal in Vulkan's complete physical-device array, including devices filtered out of the picker.
	Index int `json:"index"`
	// DriverVersion is raw: each vendor packs it differently.
	DriverVersion uint32 `json:"driverVersion"`
	// Heaps is nil when the driver gave none.
	Heaps         []VulkanHeap `json:"heaps,omitempty"`
	apiVersionRaw uint32
}

// VulkanHeap is a VkMemoryHeap: what the driver lets one program allocate from it at most, not what is free.
type VulkanHeap struct {
	Size        uint64 `json:"size"`
	DeviceLocal bool   `json:"deviceLocal"`
}

// VkApplicationInfo / VkInstanceCreateInfo with C layout (Go aligns these fields the same way on amd64 and 386).
type vkApplicationInfo struct {
	sType              uint32
	pNext              uintptr
	pApplicationName   *byte
	applicationVersion uint32
	pEngineName        *byte
	engineVersion      uint32
	apiVersion         uint32
}

type vkInstanceCreateInfo struct {
	sType                   uint32
	pNext                   uintptr
	flags                   uint32
	pApplicationInfo        *vkApplicationInfo
	enabledLayerCount       uint32
	ppEnabledLayerNames     uintptr
	enabledExtensionCount   uint32
	ppEnabledExtensionNames uintptr
}

// RunVulkanProbe is the hidden subcommand `modavd __vkprobe`: load vulkan-1.dll, enumerate physical devices, print
// one JSON line {"loaded":bool,"error":str,"result":int,"devices":[{"name","type","apiVersion"}]} and return the
// exit code. Run in a child process so a crashing / hanging driver cannot take modavd down.
//
// Devices also carry "vendorId" like vulkan_probe.py. The exit code is 0 whenever the line was written (the JSON says
// what was found), 1 when it could not be written.
func RunVulkanProbe(w io.Writer) int {
	var line bytes.Buffer
	enc := json.NewEncoder(&line)
	enc.SetEscapeHTML(false) // device names as written (json.dumps(ensure_ascii=False))
	if err := enc.Encode(probeVulkanDevices()); err != nil {
		return 1
	}
	if _, err := w.Write(line.Bytes()); err != nil {
		return 1
	}
	return 0
}

func vkVersionText(raw uint32) string {
	return fmt.Sprintf("%d.%d.%d", (raw>>22)&0x7F, (raw>>12)&0x3FF, raw&0xFFF)
}

// vkParseProperties reads the head of VkPhysicalDeviceProperties.
func vkParseProperties(b []byte) vkDevice {
	name := b[vkDeviceNameOffset : vkDeviceNameOffset+vkDeviceNameSize]
	if n := bytes.IndexByte(name, 0); n >= 0 {
		name = name[:n]
	}
	return vkDevice{
		Name:       strings.ToValidUTF8(string(name), "\uFFFD"),
		Type:       int32(binary.LittleEndian.Uint32(b[vkDeviceTypeOffset:])),
		APIVersion: vkVersionText(binary.LittleEndian.Uint32(b[0:])),
		VendorID:   binary.LittleEndian.Uint32(b[8:]),
		DeviceID:   binary.LittleEndian.Uint32(b[12:]),

		DriverVersion: binary.LittleEndian.Uint32(b[4:]),
		apiVersionRaw: binary.LittleEndian.Uint32(b[0:]),
	}
}

// vkDeviceUUIDText returns the lowercase UUID, or empty when the driver gave none.
func vkDeviceUUIDText(uuid []byte) string {
	if len(uuid) != 16 {
		return ""
	}
	for _, b := range uuid {
		if b != 0 {
			return hex.EncodeToString(uuid)
		}
	}
	return ""
}

// vkParseHeaps reads the heaps of VkPhysicalDeviceMemoryProperties (vkMemoryPropertiesBytes long).
func vkParseHeaps(b []byte) []VulkanHeap {
	const (
		countOffset = 4 + 32*8 // after memoryTypeCount and memoryTypes[VK_MAX_MEMORY_TYPES]
		heapsOffset = countOffset + 4
		heapBytes   = 16
		maxHeaps    = 16
	)
	var heaps []VulkanHeap
	for i := range min(binary.LittleEndian.Uint32(b[countOffset:]), maxHeaps) {
		h := b[heapsOffset+i*heapBytes:]
		heaps = append(heaps, VulkanHeap{Size: binary.LittleEndian.Uint64(h), DeviceLocal: h[8]&1 != 0})
	}
	return heaps
}

// VulkanDevice is a graphics card as Vulkan programs see it.
type VulkanDevice struct {
	Name  string
	Heaps []VulkanHeap
}

// VulkanMemory runs the probe and returns the hardware graphics cards with their memory heaps.
func VulkanMemory(ctx context.Context) ([]VulkanDevice, error) {
	res := runVulkanProbeChild(ctx)
	if res.ProbeError != "" {
		return nil, errors.New(res.ProbeError)
	}
	var out []VulkanDevice
	for _, d := range res.Devices {
		if d.Type == nil || *d.Type != vkDeviceTypeCPU {
			out = append(out, VulkanDevice{Name: d.Name, Heaps: d.Heaps})
		}
	}
	return out, nil
}

// vkProbe is a probe result as judged by vulkanItemFromProbe. ProbeError set = the probe could not run or gave no
// result (AUTO-MAS {"probeError": ...}).
type vkProbe struct {
	ProbeError string
	TimedOut   bool
	Loaded     bool
	Error      string
	Result     *int64
	Devices    []vkProbeDevice
}

type vkProbeDevice struct {
	Name       string
	Type       *int
	APIVersion string
	VendorID   uint32
	DeviceID   uint32
	DeviceUUID string
	Index      int
	Heaps      []VulkanHeap

	DriverVersion uint32 // 0: not reported
}

// parseProbeOutput reads the last non-empty stdout line of the child.
func parseProbeOutput(stdout []byte, exitCode int, stderr []byte) vkProbe {
	var last string
	for _, line := range strings.Split(strings.ToValidUTF8(string(stdout), "\uFFFD"), "\n") {
		if t := strings.TrimRight(line, "\r"); t != "" {
			last = t
		}
	}
	var raw struct {
		Loaded  bool   `json:"loaded"`
		Error   string `json:"error"`
		Result  *int64 `json:"result"`
		Devices []struct {
			Name       string       `json:"name"`
			Type       *int         `json:"type"`
			APIVersion string       `json:"apiVersion"`
			VendorID   uint32       `json:"vendorId"`
			DeviceID   uint32       `json:"deviceId"`
			DeviceUUID string       `json:"deviceUUID"`
			Index      int          `json:"index"`
			Heaps      []VulkanHeap `json:"heaps"`

			DriverVersion uint32 `json:"driverVersion"`
		} `json:"devices"`
	}
	if last == "" || json.Unmarshal([]byte(last), &raw) != nil {
		msg := fmt.Sprintf("探测进程退出码 %d，没有结果", exitCode)
		if t := contract.Tail(strings.ToValidUTF8(string(stderr), "\uFFFD"), 300); t != "" {
			msg += "：" + t
		}
		return vkProbe{ProbeError: msg}
	}
	p := vkProbe{Loaded: raw.Loaded, Error: raw.Error, Result: raw.Result}
	for _, d := range raw.Devices {
		p.Devices = append(p.Devices, vkProbeDevice{Name: d.Name, Type: d.Type, APIVersion: d.APIVersion, VendorID: d.VendorID, Heaps: d.Heaps,
			DeviceID: d.DeviceID, DeviceUUID: d.DeviceUUID, Index: d.Index,
			DriverVersion: d.DriverVersion})
	}
	return p
}

var vulkanCache struct {
	sync.Mutex
	until time.Time
	res   vkProbe
}

// CachedGPUVendorID is the PCI vendor ID of the GPU the last probe of this process found, a discrete one before any
// other; 0 when there was no probe or it found only software. It never starts a probe.
func CachedGPUVendorID() uint32 {
	vulkanCache.Lock()
	defer vulkanCache.Unlock()
	return gpuVendorID(vulkanCache.res.Devices)
}

func gpuVendorID(devices []vkProbeDevice) uint32 {
	const discrete = 2 // VkPhysicalDeviceType
	var id uint32
	for _, d := range devices {
		switch {
		case d.Type != nil && *d.Type == discrete:
			return d.VendorID
		case id == 0 && (d.Type == nil || *d.Type != vkDeviceTypeCPU):
			id = d.VendorID
		}
	}
	return id
}

// probeVulkan runs `<this exe> __vkprobe` (30 s, no console window). Cached like AUTO-MAS _remember_vulkan: a usable
// result for 10 minutes, a timeout for 1 minute (a hanging driver should not cost every check and boot 30 s);
// "no Vulkan" clears the cache, so a freshly installed driver shows up at once. A probe that could not run or gave
// no result leaves the cache as it was (probe_vulkan returns before _remember_vulkan then).
func (c *Checker) probeVulkan(ctx context.Context, useCache bool) vkProbe {
	if useCache {
		vulkanCache.Lock()
		cached, until := vulkanCache.res, vulkanCache.until
		vulkanCache.Unlock()
		if time.Now().Before(until) {
			return cached
		}
	}
	res := runVulkanProbeChild(ctx)
	if ctx.Err() != nil {
		return res
	}
	if ttl, remember := vulkanCacheTTL(res); remember {
		vulkanCache.Lock()
		vulkanCache.res, vulkanCache.until = res, time.Now().Add(ttl)
		vulkanCache.Unlock()
	}
	return res
}

// vulkanCacheTTL: how long res is cached (0 = clear the cache); remember=false leaves the cache untouched.
func vulkanCacheTTL(res vkProbe) (ttl time.Duration, remember bool) {
	switch {
	case res.TimedOut:
		return vulkanTimeoutCacheFor, true
	case res.ProbeError != "":
		return 0, false
	}
	if ok := vulkanItemFromProbe(res).OK; ok != nil && *ok {
		return vulkanCacheFor, true
	}
	return 0, true
}

// vulkanProbeArgv is the probe's command line: this executable with VulkanProbeArg (tests point it at the test
// binary).
var vulkanProbeArgv = func() ([]string, error) {
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	return []string{exe, VulkanProbeArg}, nil
}

// SetVulkanProbeArgvForTest overrides the child command used for Vulkan probing and returns a restore function.
func SetVulkanProbeArgvForTest(fn func() ([]string, error)) func() {
	saved := vulkanProbeArgv
	vulkanProbeArgv = fn
	return func() { vulkanProbeArgv = saved }
}

func runVulkanProbeChild(ctx context.Context) vkProbe {
	argv, err := vulkanProbeArgv()
	if err != nil {
		return vkProbe{ProbeError: err.Error()}
	}
	cctx, cancel := context.WithTimeout(ctx, vulkanProbeTimeout)
	defer cancel()
	cmd := exec.CommandContext(cctx, argv[0], argv[1:]...)
	host.HideConsoleCmd(cmd)
	cmd.WaitDelay = 2 * time.Second
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err = cmd.Run()
	if ctx.Err() == nil && cctx.Err() != nil {
		return vkProbe{ProbeError: fmt.Sprintf("探测超时（%.0f 秒）", vulkanProbeTimeout.Seconds()), TimedOut: true}
	}
	var exitErr *exec.ExitError
	if err != nil && !errors.As(err, &exitErr) {
		return vkProbe{ProbeError: err.Error()}
	}
	code := 0
	if cmd.ProcessState != nil {
		code = cmd.ProcessState.ExitCode()
	}
	return parseProbeOutput(stdout.Bytes(), code, stderr.Bytes())
}

// vulkanItemFromProbe judges a probe result (AUTO-MAS vulkan_item_from_probe). Never blocking.
func vulkanItemFromProbe(r vkProbe) CheckItem {
	const title = "显卡 Vulkan"
	if r.ProbeError != "" {
		reason := "未能检查显卡的 Vulkan 支持，没能识别原因"
		if r.TimedOut {
			reason = fmt.Sprintf("等待 %.0f 秒后显卡检查仍未完成", vulkanProbeTimeout.Seconds())
		}
		return CheckItem{ID: "vulkan", Title: title, OK: nil, Reason: reason}
	}
	if !r.Loaded {
		return CheckItem{
			ID: "vulkan", Title: title, OK: checkOK(false),
			Reason: "这台电脑无法加载 Vulkan 图形组件",
			Advice: vulkanAdvice,
		}
	}
	if r.Result != nil && *r.Result != 0 && len(r.Devices) == 0 {
		return CheckItem{
			ID: "vulkan", Title: title, OK: checkOK(false),
			Reason: "显卡检查失败，未能确认是否支持 Vulkan",
			Advice: vulkanAdvice,
		}
	}
	hardware := 0
	listed := make([]string, len(r.Devices))
	for k, d := range r.Devices {
		typeName := "未知"
		if d.Type != nil {
			if n, ok := vkDeviceTypeNames[*d.Type]; ok {
				typeName = n
			}
		}
		if d.Type == nil || *d.Type != vkDeviceTypeCPU {
			hardware++
		}
		listed[k] = fmt.Sprintf("%s（%s，Vulkan %s）", d.Name, typeName, d.APIVersion)
	}
	all := strings.Join(listed, "、")
	if hardware > 0 {
		if old, refused := driverTooOld(r.Devices); refused {
			return CheckItem{ID: "vulkan", Title: title, OK: checkOK(false), Reason: old.Message(), Advice: old.Advice()}
		}
		return CheckItem{ID: "vulkan", Title: title, OK: checkOK(true), Reason: "可用显卡：" + all}
	}
	reason := "未检测到支持 Vulkan 的显卡"
	if len(r.Devices) > 0 {
		reason = fmt.Sprintf("Vulkan 只有软件实现（%s），没有可用的显卡", all)
	}
	return CheckItem{ID: "vulkan", Title: title, OK: checkOK(false), Reason: reason, Advice: vulkanAdvice}
}
