// Copyright 2026 Ji Mao Cai
// SPDX-License-Identifier: AGPL-3.0-or-later

package win

import (
	"fmt"
	"strings"
	"syscall"
	"unsafe"
)

// GPUMemory is one hardware graphics adapter's memory, in bytes. Dedicated is
// memory only the adapter uses: on an integrated GPU, the part of system memory
// the firmware set aside. Shared is the most it may borrow from system memory.
type GPUMemory struct {
	Name          string
	Dedicated     uint64
	Shared        uint64
	DedicatedUsed *uint64 // by all programs together; nil when Windows has no reading
	SharedUsed    *uint64
}

type dxgiObject struct{ methods *[13]uintptr }

const (
	dxgiGetDesc1        = 10 // IDXGIAdapter1
	dxgiEnumAdapters1   = 12 // IDXGIFactory1
	dxgiAdapterSoftware = 2
)

// dxgiDesc is DXGI_ADAPTER_DESC1.
type dxgiDesc struct {
	description       [128]uint16
	_                 [4]uint32 // vendor, device, subsystem, revision
	dedicatedVideo    uintptr
	_                 uintptr // DedicatedSystemMemory
	sharedSystem      uintptr
	luidLow, luidHigh uint32
	flags             uint32
}

var (
	createDXGIFactory1 = syscall.NewLazyDLL(systemDir() + `\dxgi.dll`).NewProc("CreateDXGIFactory1")
	iidDXGIFactory1    = syscall.GUID{Data1: 0x770aae78, Data2: 0xf26f, Data3: 0x4dba,
		Data4: [8]byte{0xa8, 0x29, 0x25, 0x3c, 0x83, 0xd1, 0xb3, 0x87}}
)

// Keep the output pointers stable until SyscallN returns, just as in call.
//
//go:uintptrescapes
func (o *dxgiObject) call(method int, args ...uintptr) int32 {
	hr, _, _ := syscall.SyscallN(o.methods[method], append([]uintptr{uintptr(unsafe.Pointer(o))}, args...)...)
	return int32(hr)
}

// GPUMemories lists the hardware adapters. It asks the graphics drivers, which may block.
func GPUMemories() ([]GPUMemory, error) {
	if err := createDXGIFactory1.Find(); err != nil {
		return nil, err
	}
	var factory *dxgiObject
	hr, _, _ := createDXGIFactory1.Call(uintptr(unsafe.Pointer(&iidDXGIFactory1)), uintptr(unsafe.Pointer(&factory)))
	if int32(hr) < 0 || factory == nil {
		return nil, fmt.Errorf("CreateDXGIFactory1: 0x%08x", uint32(hr))
	}
	defer factory.call(comRelease)
	used := gpuMemoryUsage()
	var all []GPUMemory
	for i := uintptr(0); ; i++ {
		var adapter *dxgiObject
		if factory.call(dxgiEnumAdapters1, i, uintptr(unsafe.Pointer(&adapter))) < 0 || adapter == nil {
			return dropMirrors(all), nil // DXGI_ERROR_NOT_FOUND ends the list
		}
		var d dxgiDesc
		hr := adapter.call(dxgiGetDesc1, uintptr(unsafe.Pointer(&d)))
		adapter.call(comRelease)
		if hr < 0 || d.flags&dxgiAdapterSoftware != 0 {
			continue
		}
		m := GPUMemory{Name: strings.TrimSpace(syscall.UTF16ToString(d.description[:])),
			Dedicated: uint64(d.dedicatedVideo), Shared: uint64(d.sharedSystem)}
		if u, ok := used[fmt.Sprintf("luid_0x%08x_0x%08x", d.luidHigh, d.luidLow)]; ok {
			m.DedicatedUsed, m.SharedUsed = u[0], u[1]
		}
		all = append(all, m)
	}
}

// dropMirrors leaves out the second entry a virtual display driver makes of a real adapter: the same name and sizes,
// and nothing in use.
func dropMirrors(all []GPUMemory) []GPUMemory {
	idle := func(m GPUMemory) bool {
		return (m.DedicatedUsed == nil || *m.DedicatedUsed == 0) && (m.SharedUsed == nil || *m.SharedUsed == 0)
	}
	var out []GPUMemory
	for i, m := range all {
		mirror := false
		for k, o := range all {
			if k != i && o.Name == m.Name && o.Dedicated == m.Dedicated && o.Shared == m.Shared && idle(m) && (!idle(o) || k < i) {
				mirror = true
			}
		}
		if !mirror {
			out = append(out, m)
		}
	}
	return out
}

// gpuMemoryUsage reads dedicated and shared usage by adapter, keyed by the LUID part of the counter's instance name.
func gpuMemoryUsage() map[string][2]*uint64 {
	q := new(GPUQuery)
	defer q.Close()
	if !q.open() {
		return nil
	}
	if rc, _, _ := procPdhCollectQueryData.Call(q.query); rc != 0 {
		return nil
	}
	return q.memoryByAdapter()
}

func (q *GPUQuery) memoryByAdapter() map[string][2]*uint64 {
	out := map[string][2]*uint64{}
	for i, h := range []uintptr{q.dedicated, q.shared} {
		walkGPUCounter(h, func(name string, v float64) {
			luid, _, _ := strings.Cut(strings.ToLower(name), "_phys_")
			u := out[luid]
			if u[i] == nil {
				u[i] = new(uint64)
			}
			*u[i] += uint64(v)
			out[luid] = u
		})
	}
	return out
}
