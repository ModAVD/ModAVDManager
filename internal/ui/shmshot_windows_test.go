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
	h.s.readDisplayRotation = func(ctx context.Context, _ int, _ string, publish func(displayRotation)) {
		publishAngle.Store(publish)
		publish(rotation0)
		<-ctx.Done()
	}
	var readFrames atomic.Int32
	h.s.frame = func(string, string) (sharedFrame, error) {
		n := readFrames.Add(1)
		if n == 3 {
			publishAngle.Load().(func(displayRotation))(rotation270)
		}
		if n <= 3 {
			return before, nil
		}
		return after, nil
	}

	first, src, err := h.s.screenshot(t.Context(), 3)
	if src != shotSourceShm || err != nil {
		t.Fatalf("initial screenshot from %q: %v", src, err)
	}
	reads := readFrames.Load()
	reused, src, err := h.s.screenshot(t.Context(), 3)
	if src != shotSourceShm || err != nil || !bytes.Equal(first, reused) || readFrames.Load() != reads {
		t.Fatalf("second request from %q, err=%v, read %d more raw frames", src, err, readFrames.Load()-reads)
	}

	h.s.shots.mu.Lock()
	h.s.shots.by[3].at = time.Time{}
	h.s.shots.mu.Unlock()
	got, src, err := h.s.screenshot(t.Context(), 3)
	want, encodeErr := after.png(rotation270)
	if src != shotSourceShm || err != nil || encodeErr != nil || !bytes.Equal(got, want) {
		t.Fatalf("expected a fresh rotated frame, got %q (screenshot error %v, encoding error %v)", src, err, encodeErr)
	}
}
