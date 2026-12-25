package host

import (
	"errors"
	"time"

	"modavd/internal/win"
)

// gpuMemoryTimeout: a stuck graphics driver must not hang the caller.
const gpuMemoryTimeout = 10 * time.Second

// GPUMemories lists the hardware graphics adapters' memory.
func GPUMemories() ([]GPUMemory, error) {
	type result struct {
		list []win.GPUMemory
		err  error
	}
	done := make(chan result, 1)
	go func() {
		list, err := win.GPUMemories()
		done <- result{list, err}
	}()
	select {
	case r := <-done:
		var out []GPUMemory
		for _, m := range r.list {
			out = append(out, GPUMemory(m))
		}
		return out, r.err
	case <-time.After(gpuMemoryTimeout):
		return nil, errors.New("显卡驱动没有回应")
	}
}
