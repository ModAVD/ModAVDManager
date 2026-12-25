package win

import (
	"testing"
	"unsafe"
)

func TestDropMirrors(t *testing.T) {
	n := func(v uint64) *uint64 { return &v }
	real := GPUMemory{Name: "A", Dedicated: 4, Shared: 8, DedicatedUsed: n(3), SharedUsed: n(1)}
	mirror := GPUMemory{Name: "A", Dedicated: 4, Shared: 8}
	idle := GPUMemory{Name: "B", Dedicated: 4, Shared: 8, DedicatedUsed: n(0), SharedUsed: n(0)}
	got := dropMirrors([]GPUMemory{mirror, real, idle, real, idle})
	if len(got) != 3 || got[0].DedicatedUsed == nil || got[1].Name != "B" || got[2].Name != "A" {
		t.Fatalf("got %+v", got)
	}
}

func TestSumGPUMemoryLeavesOutTheSoftwareRenderer(t *testing.T) {
	n := func(v uint64) *uint64 { return &v }
	dedicated, shared := sumGPUMemory(map[string][2]*uint64{"gpu": {n(5), n(2)}, "igpu": {n(1), n(1)}, "software": {n(0), n(100)}})
	if dedicated == nil || shared == nil || *dedicated != 6 || *shared != 3 {
		t.Fatalf("dedicated %v, shared %v", dedicated, shared)
	}
	if dedicated, shared = sumGPUMemory(nil); dedicated != nil || shared != nil {
		t.Fatal("no reading must stay nil")
	}
}

func TestGPUMemories(t *testing.T) {
	// DXGI_ADAPTER_DESC1 is 312 bytes on 64-bit Windows; GetDesc1 writes that much.
	if got := unsafe.Sizeof(dxgiDesc{}); unsafe.Sizeof(uintptr(0)) == 8 && got != 312 {
		t.Fatalf("dxgiDesc is %d bytes", got)
	}
	list, err := GPUMemories()
	if err != nil {
		t.Skipf("no DXGI here: %v", err)
	}
	for _, m := range list {
		if m.Name == "" || m.Dedicated == 0 && m.Shared == 0 {
			t.Errorf("adapter without a name or memory: %+v", m)
		}
		show := func(p *uint64) any {
			if p == nil {
				return "unread"
			}
			return *p >> 20
		}
		t.Logf("%s: dedicated %d MB, used %v; shared %d MB, used %v", m.Name, m.Dedicated>>20, show(m.DedicatedUsed), m.Shared>>20, show(m.SharedUsed))
	}
}
