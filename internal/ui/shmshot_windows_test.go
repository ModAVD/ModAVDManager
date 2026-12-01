//go:build windows

package ui

import (
	"bytes"
	"context"
	"errors"
	"io"
	"sync/atomic"
	"testing"
	"time"

	"modavd/internal/adb"
	"modavd/internal/avd"
	"modavd/internal/emu"
)

func TestScreenshotSharedMemory(t *testing.T) {
	h := newHarness(t, nil)
	h.f.put(3, emu.StatusOnline)
	frame := sharedFrame{pixels: []byte{12, 34, 56, 0}, width: 1, height: 1, stride: 4}
	shm, err := frame.png(rotation0)
	if err != nil {
		t.Fatal(err)
	}
	adbPNG := append(append([]byte{}, pngSignature...), []byte("from adb")...)
	h.f.mu.Lock()
	h.f.shot = adb.Result{Code: 0, Stdout: adbPNG}
	h.f.mu.Unlock()

	var calls atomic.Int32
	var serial, dir atomic.Value
	fail := atomic.Bool{}
	h.s.readDisplayRotation = func(ctx context.Context, _ int, _ string, publish func(displayRotation)) {
		publish(rotation0)
		<-ctx.Done()
	}
	h.s.frame = func(rootDir, ser string) (sharedFrame, error) {
		calls.Add(1)
		dir.Store(rootDir)
		serial.Store(ser)
		if fail.Load() {
			return sharedFrame{}, errors.New("sharing is off")
		}
		return frame, nil
	}
	get := func() (string, string) {
		t.Helper()
		resp := h.do("GET", "/api/instances/3/screenshot", nil)
		defer resp.Body.Close()
		if resp.StatusCode != 200 {
			t.Fatalf("status %d", resp.StatusCode)
		}
		b, _ := io.ReadAll(resp.Body)
		return string(b), resp.Header.Get("X-Shot-Source")
	}

	if body, src := get(); body != string(shm) || src != "shm" {
		t.Fatalf("shared memory capture: %q from %q", body, src)
	}
	if n := h.f.adbCalls.Load(); n != 0 {
		t.Fatalf("%d adb calls for a shared-memory frame", n)
	}
	if serial.Load() != "emulator-21030" || dir.Load() != h.s.root.Dir {
		t.Fatalf("asked for %v in %v", serial.Load(), dir.Load())
	}

	// shared memory fails: adb answers, and the next capture does not even try shared memory
	fail.Store(true)
	time.Sleep(shotReuse + 50*time.Millisecond)
	if body, src := get(); body != string(adbPNG) || src != "adb" {
		t.Fatalf("fallback: %q from %q", body, src)
	}
	tried := calls.Load()
	time.Sleep(shotReuse + 50*time.Millisecond)
	if _, src := get(); src != "adb" || calls.Load() != tried {
		t.Fatalf("shared memory retried inside the hold-back (%d -> %d calls)", tried, calls.Load())
	}

	h.s.frame = func(string, string) (sharedFrame, error) { return sharedFrame{}, nil }
	h.s.shots.forget(3)
	if body, src := get(); body != string(adbPNG) || src != "adb" {
		t.Fatalf("invalid frame: %q from %q", body, src)
	}

	// no library function at all: adb only
	h.s.frame = nil
	h.s.shots.forget(3)
	if _, src := get(); src != "adb" {
		t.Fatalf("source %q without frame function", src)
	}
}

// An instance without a shared frame (no extras library, sharing off) stays on adb screencap and gets no rotation
// watcher: that is an adb shell in the guest, and a shell for nothing.
func TestScreenshotWithoutSharedFrameStartsNoRotationWatcher(t *testing.T) {
	h := newHarness(t, nil)
	h.f.put(3, emu.StatusOnline)
	adbPNG := append(append([]byte{}, pngSignature...), []byte("from adb")...)
	h.f.mu.Lock()
	h.f.shot = adb.Result{Code: 0, Stdout: adbPNG}
	h.f.mu.Unlock()
	var watchers atomic.Int32
	h.s.readDisplayRotation = func(context.Context, int, string, func(displayRotation)) { watchers.Add(1) }
	h.s.frame = func(string, string) (sharedFrame, error) { return sharedFrame{}, errors.New("sharing is off") }

	if _, src, err := h.s.screenshot(t.Context(), 3); err != nil || src != shotSourceAdb {
		t.Fatalf("screenshot from %q: %v", src, err)
	}
	h.s.shots.mu.Lock()
	e := h.s.shots.entry(3)
	started := e.rotation != nil || !e.rotationRetry.IsZero()
	h.s.shots.mu.Unlock()
	if time.Sleep(50 * time.Millisecond); started || watchers.Load() != 0 {
		t.Fatalf("a rotation watcher started without a shared frame (%d calls)", watchers.Load())
	}
}

// TestShmFrameWithoutLibrary: a root without extras\modavd_extras.dll just answers an error.
func TestShmFrameWithoutLibrary(t *testing.T) {
	if _, err := shmFrame(t.TempDir(), "emulator-21030"); err == nil {
		t.Fatal("no error without the library")
	}
}

func TestScreenshotReusesFirstFrameAndRetriesAfterRotation(t *testing.T) {
	h := newHarness(t, nil)
	h.f.put(3, emu.StatusOnline)
	before := sharedFrame{pixels: []byte{1, 2, 3, 0, 4, 5, 6, 0}, width: 2, height: 1, stride: 8}
	after := sharedFrame{pixels: []byte{7, 8, 9, 0, 10, 11, 12, 0}, width: 2, height: 1, stride: 8}
	var publishAngle atomic.Value
	allow := make(chan struct{})
	h.s.readDisplayRotation = func(ctx context.Context, _ int, _ string, publish func(displayRotation)) {
		publishAngle.Store(publish)
		select {
		case <-allow:
		case <-ctx.Done():
			return
		}
		publish(rotation0)
		<-ctx.Done()
	}
	var readFrames atomic.Int32
	var rotateOnRead, rotated atomic.Bool
	h.s.frame = func(string, string) (sharedFrame, error) {
		readFrames.Add(1)
		if rotateOnRead.CompareAndSwap(true, false) {
			publishAngle.Load().(func(displayRotation))(rotation270)
			rotated.Store(true)
			return before, nil
		}
		if rotated.Load() {
			return after, nil
		}
		return before, nil
	}

	// the watcher has no rotation yet: the first frame does not wait for it
	first, src, err := h.s.screenshot(t.Context(), 3)
	if src != shotSourceShm || err != nil {
		t.Fatalf("initial screenshot from %q: %v", src, err)
	}
	reads := readFrames.Load()
	reused, src, err := h.s.screenshot(t.Context(), 3)
	if src != shotSourceShm || err != nil || !bytes.Equal(first, reused) || readFrames.Load() != reads {
		t.Fatalf("second request from %q, err=%v, read %d more raw frames", src, err, readFrames.Load()-reads)
	}

	close(allow)
	h.s.shots.mu.Lock()
	e := h.s.shots.entry(3)
	h.s.shots.mu.Unlock()
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		if got, ok := h.s.currentShotRotation(e); ok && got.angle == rotation0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the watcher never published its rotation")
		}
	}

	// the rotation changes while a frame is read: that frame is dropped and a fresh one is turned the new way
	h.s.shots.mu.Lock()
	e.at = time.Time{}
	h.s.shots.mu.Unlock()
	rotateOnRead.Store(true)
	got, src, err := h.s.screenshot(t.Context(), 3)
	want, encodeErr := after.png(rotation270)
	if src != shotSourceShm || err != nil || encodeErr != nil || !bytes.Equal(got, want) {
		t.Fatalf("expected a fresh rotated frame, got %q (screenshot error %v, encoding error %v)", src, err, encodeErr)
	}
	if n := h.f.adbCalls.Load(); n != 0 {
		t.Fatalf("%d adb calls", n)
	}
}

// ModAVD/ModAVD#391: while the guest's rotation is unknown (the watcher gets nothing), a frame is still read from
// shared memory and turned by the instance's setting, as before the watcher: a portrait instance on the wide canvas
// clockwise, a landscape one as is. Nothing goes to adb screencap.
func TestScreenshotUnknownRotationUsesInstanceSetting(t *testing.T) {
	h := newHarness(t, nil)
	r := h.s.root
	for i, orientation := range map[int]string{3: avd.OrientationPortrait, 4: avd.OrientationLandscape} {
		if _, err := avd.Create(r, i, avd.CreateOptions{MemoryMB: 3072, CPU: 4, DataPartitionGB: 64, FPS: 60, Orientation: orientation}); err != nil {
			t.Fatal(err)
		}
		h.f.put(i, emu.StatusOnline)
	}
	var watchers atomic.Int32
	h.s.readDisplayRotation = func(ctx context.Context, _ int, _ string, _ func(displayRotation)) {
		watchers.Add(1)
		<-ctx.Done()
	}
	wide := sharedFrame{pixels: []byte{1, 2, 3, 0, 4, 5, 6, 0}, width: 2, height: 1, stride: 8}
	h.s.frame = func(string, string) (sharedFrame, error) { return wide, nil }

	for i, angle := range map[int]displayRotation{3: rotation270, 4: rotation0} {
		started := time.Now()
		got, src, err := h.s.screenshot(t.Context(), i)
		if err != nil || src != shotSourceShm {
			t.Fatalf("instance %d: %q, %v", i, src, err)
		}
		if waited := time.Since(started); waited > time.Second {
			t.Fatalf("instance %d: the frame waited %v for the rotation", i, waited)
		}
		want, err := wide.png(angle)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(got, want) {
			t.Errorf("instance %d: frame not turned by rotation %d", i, angle)
		}
	}
	if n := h.f.adbCalls.Load(); n != 0 {
		t.Fatalf("%d adb calls while the rotation is unknown", n)
	}
	for deadline := time.Now().Add(5 * time.Second); watchers.Load() < 2; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("%d rotation watchers started, want one per instance", watchers.Load())
		}
	}
}
