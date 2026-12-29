package host

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"
)

func resetGPUCacheForTest() {
	gpuDevicesCache.Lock()
	gpuDevicesCache.devices = nil
	gpuDevicesCache.err = nil
	gpuDevicesCache.until = time.Time{}
	gpuDevicesCache.loading = nil
	gpuDevicesCache.Unlock()
}

func TestCachedGPUDevicesCachesAndReturnsCopies(t *testing.T) {
	resetGPUCacheForTest()
	t.Cleanup(resetGPUCacheForTest)
	var calls atomic.Int32
	probe := func(context.Context) ([]GPUDevice, error) {
		calls.Add(1)
		return []GPUDevice{{Key: "vk:10de:28e0:test", Name: "Discrete", Index: 7}}, nil
	}
	first, err := CachedGPUDevices(context.Background(), probe)
	if err != nil || len(first) != 1 || first[0].Index != 7 {
		t.Fatalf("first = %+v, %v", first, err)
	}
	first[0].Name = "changed"
	second, err := CachedGPUDevices(context.Background(), probe)
	if err != nil || len(second) != 1 || second[0].Name != "Discrete" {
		t.Fatalf("second = %+v, %v", second, err)
	}
	if calls.Load() != 1 {
		t.Fatalf("probe called %d times", calls.Load())
	}
}

func TestCachedGPUDevicesCachesFailure(t *testing.T) {
	resetGPUCacheForTest()
	t.Cleanup(resetGPUCacheForTest)
	var calls atomic.Int32
	boom := errors.New("probe failed")
	probe := func(context.Context) ([]GPUDevice, error) { calls.Add(1); return nil, boom }
	for range 2 {
		if _, err := CachedGPUDevices(context.Background(), probe); !errors.Is(err, boom) {
			t.Fatalf("err = %v", err)
		}
	}
	if calls.Load() != 1 {
		t.Fatalf("probe called %d times", calls.Load())
	}
}

func TestCachedGPUDevicesSharesInFlightProbe(t *testing.T) {
	resetGPUCacheForTest()
	t.Cleanup(resetGPUCacheForTest)
	started, release := make(chan struct{}), make(chan struct{})
	var calls atomic.Int32
	probe := func(context.Context) ([]GPUDevice, error) {
		if calls.Add(1) == 1 {
			close(started)
		}
		<-release
		return []GPUDevice{{Key: "k", Name: "n"}}, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	first := make(chan error, 1)
	go func() { _, err := CachedGPUDevices(ctx, probe); first <- err }()
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal("probe did not start")
	}
	go func() { time.Sleep(20 * time.Millisecond); close(release) }()
	if devices, err := CachedGPUDevices(ctx, probe); err != nil || len(devices) != 1 {
		t.Fatalf("second = %+v, %v", devices, err)
	}
	if err := <-first; err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 1 {
		t.Fatalf("probe called %d times", calls.Load())
	}
}
