package host

import (
	"context"
	"errors"
	"sync"
	"time"
)

// GPUDevice is a physical GPU Vulkan can use. Key is stored by an instance; Name is for display only.
// Index is the device's position in Vulkan's complete enumeration, including filtered devices.
type GPUDevice struct {
	Key   string `json:"key"`
	Name  string `json:"name"`
	Index int    `json:"-"`
}

const (
	gpuDevicesTTL        = 5 * time.Minute
	gpuDevicesFailureTTL = 30 * time.Second
	gpuDevicesTimeout    = 35 * time.Second
)

var gpuDevicesCache struct {
	sync.Mutex
	devices []GPUDevice
	err     error
	until   time.Time
	loading chan struct{}
}

// CachedGPUDevices shares one in-process enumeration between settings-page reads.
// The callback is run in the background with its own deadline so one caller cancelling
// does not lose a completed probe for the others. Callers get a copy and can filter out Index.
func CachedGPUDevices(ctx context.Context, probe func(context.Context) ([]GPUDevice, error)) ([]GPUDevice, error) {
	for {
		gpuDevicesCache.Lock()
		if time.Now().Before(gpuDevicesCache.until) {
			devices, err := append([]GPUDevice(nil), gpuDevicesCache.devices...), gpuDevicesCache.err
			gpuDevicesCache.Unlock()
			return devices, err
		}
		wait := gpuDevicesCache.loading
		if wait == nil {
			if err := ctx.Err(); err != nil {
				gpuDevicesCache.Unlock()
				return nil, err
			}
			wait = make(chan struct{})
			gpuDevicesCache.loading = wait
			gpuDevicesCache.Unlock()
			go loadGPUDevices(probe, wait)
		} else {
			gpuDevicesCache.Unlock()
		}
		select {
		case <-wait:
			continue
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

// FreshGPUDevices skips the cached result and runs probe again now. Its result is
// stored in the cache; a failure replaces any older success. Concurrent callers
// share the probe in flight.
func FreshGPUDevices(ctx context.Context, probe func(context.Context) ([]GPUDevice, error)) ([]GPUDevice, error) {
	gpuDevicesCache.Lock()
	wait := gpuDevicesCache.loading
	if wait == nil {
		if err := ctx.Err(); err != nil {
			gpuDevicesCache.Unlock()
			return nil, err
		}
		wait = make(chan struct{})
		gpuDevicesCache.loading = wait
		gpuDevicesCache.Unlock()
		go loadGPUDevices(probe, wait)
	} else {
		gpuDevicesCache.Unlock()
	}
	select {
	case <-wait:
		gpuDevicesCache.Lock()
		devices, err := append([]GPUDevice(nil), gpuDevicesCache.devices...), gpuDevicesCache.err
		gpuDevicesCache.Unlock()
		return devices, err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func loadGPUDevices(probe func(context.Context) ([]GPUDevice, error), done chan struct{}) {
	devices, err := func() (devices []GPUDevice, err error) {
		defer func() {
			if p := recover(); p != nil {
				err = errors.New("Vulkan 显卡枚举异常")
			}
		}()
		ctx, cancel := context.WithTimeout(context.Background(), gpuDevicesTimeout)
		defer cancel()
		return probe(ctx)
	}()
	// A timeout is a probe failure: retry after the short TTL, not the success TTL.
	ttl := gpuDevicesTTL
	if err != nil {
		ttl = gpuDevicesFailureTTL
		devices = nil
	} else {
		devices = append([]GPUDevice(nil), devices...)
	}
	gpuDevicesCache.Lock()
	gpuDevicesCache.devices, gpuDevicesCache.err = devices, err
	gpuDevicesCache.until = time.Now().Add(ttl)
	gpuDevicesCache.loading = nil
	close(done)
	gpuDevicesCache.Unlock()
}
