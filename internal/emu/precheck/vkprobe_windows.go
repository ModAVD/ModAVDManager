//go:build windows

package precheck

import (
	"encoding/binary"
	"errors"
	"fmt"
	"runtime"
	"syscall"
	"unsafe"
)

// winErrorText is Python's str(OSError): "[WinError 126] The specified module could not be found."
func winErrorText(err error) string {
	var errno syscall.Errno
	if errors.As(err, &errno) {
		return fmt.Sprintf("[WinError %d] %s", uint32(errno), errno.Error())
	}
	return err.Error()
}

const loadLibrarySearchSystem32 = 0x00000800

// HostGPUDevices is available on Windows, where the probe loads Vulkan directly.
const hostGPUProbeAvailable = true

const (
	vkStructureTypePhysicalDeviceProperties2  = 1000059001
	vkStructureTypePhysicalDeviceIDProperties = 1000071004
	vkPhysicalDeviceIDDeviceUUIDOffset        = 16
)

func probeVulkanDevices() vkProbeOutput {
	out := vkProbeOutput{Devices: []vkDevice{}}
	name, err := syscall.UTF16PtrFromString("vulkan-1.dll")
	if err != nil {
		out.Error = err.Error()
		return out
	}
	h, _, callErr := syscall.NewLazyDLL("kernel32.dll").NewProc("LoadLibraryExW").Call(
		uintptr(unsafe.Pointer(name)), 0, loadLibrarySearchSystem32)
	if h == 0 {
		out.Error = winErrorText(callErr)
		return out
	}
	// Never unloaded (like vulkan_probe.py): some ICDs crash on unload, and the probe process exits right after.
	lib := syscall.Handle(h)

	procs := map[string]uintptr{}
	for _, fn := range []string{"vkCreateInstance", "vkEnumeratePhysicalDevices", "vkGetPhysicalDeviceProperties", "vkDestroyInstance"} {
		addr, err := syscall.GetProcAddress(lib, fn)
		if err != nil {
			// A vulkan-1.dll without the core entry points is no usable loader: reported as not loaded (vulkan_probe.py
			// dies with an AttributeError here, which only shows up as "no result").
			out.Error = "缺少 " + fn + "（" + winErrorText(err) + "）"
			return out
		}
		procs[fn] = addr
	}
	out.Loaded = true

	appName := []byte("modavd\x00")
	app := &vkApplicationInfo{
		sType:              vkStructureTypeApplicationInfo,
		pApplicationName:   &appName[0],
		applicationVersion: 1,
		pEngineName:        &appName[0],
		engineVersion:      1,
	}
	info := &vkInstanceCreateInfo{sType: vkStructureTypeInstanceCreateInfo, pApplicationInfo: app}
	var instance uintptr
	create := func(version uint32) int32 {
		app.apiVersion = version
		instance = 0
		r, _, _ := syscall.SyscallN(procs["vkCreateInstance"],
			uintptr(unsafe.Pointer(info)), 0, uintptr(unsafe.Pointer(&instance)))
		runtime.KeepAlive(info)
		runtime.KeepAlive(app)
		runtime.KeepAlive(appName)
		return int32(uint32(r))
	}
	// Device UUID needs a 1.1 instance. An older loader still gets the existing 1.0 probe.
	withIdentity := create(vkAPIVersion11) == 0
	if !withIdentity {
		if res := create(vkAPIVersion10); res != 0 {
			out.Result = res
			out.Error = "vkCreateInstance"
			return out
		}
	}
	defer syscall.SyscallN(procs["vkDestroyInstance"], instance, 0)

	var count uint32
	r, _, _ := syscall.SyscallN(procs["vkEnumeratePhysicalDevices"], instance, uintptr(unsafe.Pointer(&count)), 0)
	out.Result = int32(uint32(r))
	if out.Result != 0 || count == 0 {
		return out
	}
	handles := make([]uintptr, count)
	r, _, _ = syscall.SyscallN(procs["vkEnumeratePhysicalDevices"], instance,
		uintptr(unsafe.Pointer(&count)), uintptr(unsafe.Pointer(&handles[0])))
	out.Result = int32(uint32(r))
	// uint64 words keep the buffer 8-aligned for the struct's 64-bit fields.
	buf := make([]uint64, vkPropertiesBufferBytes/8)
	raw := unsafe.Slice((*byte)(unsafe.Pointer(&buf[0])), vkPropertiesBufferBytes)
	var properties2 uintptr
	if withIdentity {
		if gipa, err := syscall.GetProcAddress(lib, "vkGetInstanceProcAddr"); err == nil {
			fn := []byte("vkGetPhysicalDeviceProperties2\x00")
			properties2, _, _ = syscall.SyscallN(gipa, instance, uintptr(unsafe.Pointer(&fn[0])))
			runtime.KeepAlive(fn)
		}
	}
	// VkPhysicalDeviceProperties2 is 840 bytes and VkPhysicalDeviceIDProperties
	// is 64 bytes on Windows x64. The buffers are deliberately larger than both
	// structures: the driver receives raw pointers through pNext, so its writes
	// cannot be bounds-checked by Go. runtime.Pinner keeps both backing arrays in
	// place for the duration of the calls.
	p2Buf := make([]byte, 2048)
	idBuf := make([]byte, 256)
	var pinner runtime.Pinner
	if properties2 != 0 {
		pinner.Pin(&p2Buf[0])
		pinner.Pin(&idBuf[0])
		defer pinner.Unpin()
	}
	for index, dev := range handles[:min(int(count), len(handles))] {
		var deviceUUID string
		if properties2 != 0 {
			clear(p2Buf)
			clear(idBuf)
			binary.LittleEndian.PutUint32(p2Buf[0:4], vkStructureTypePhysicalDeviceProperties2)
			binary.LittleEndian.PutUint64(p2Buf[8:16], uint64(uintptr(unsafe.Pointer(&idBuf[0]))))
			binary.LittleEndian.PutUint32(idBuf[0:4], vkStructureTypePhysicalDeviceIDProperties)
			syscall.SyscallN(properties2, dev, uintptr(unsafe.Pointer(&p2Buf[0])))
			deviceUUID = vkDeviceUUIDText(idBuf[vkPhysicalDeviceIDDeviceUUIDOffset : vkPhysicalDeviceIDDeviceUUIDOffset+16])
		}
		// Read the base properties with the long-standing core call. The UUID path
		// above is independent of the core property buffer.
		clear(buf)
		syscall.SyscallN(procs["vkGetPhysicalDeviceProperties"], dev, uintptr(unsafe.Pointer(&buf[0])))
		d := vkParseProperties(raw)
		if d.apiVersionRaw >= vkAPIVersion11 {
			d.DeviceUUID = deviceUUID
		}
		d.Index = index
		if memory, err := syscall.GetProcAddress(lib, "vkGetPhysicalDeviceMemoryProperties"); err == nil {
			clear(buf)
			syscall.SyscallN(memory, dev, uintptr(unsafe.Pointer(&buf[0])))
			d.Heaps = vkParseHeaps(raw[:vkMemoryPropertiesBytes])
		}
		out.Devices = append(out.Devices, d)
	}
	runtime.KeepAlive(buf)
	return out
}
