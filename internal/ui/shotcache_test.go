package ui

import (
	"context"
	"testing"
	"testing/synctest"
	"time"
)

func TestIdleScreenshotCache(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		s := &server{ctx: ctx, hub: newHub(), pollEvery: pollInterval}
		now := time.Now()
		old := now.Add(-shotRotationIdle)
		// The grid still uses the thumbnail after saving a full-size screenshot.
		e := s.shots.entry(0)
		png := []byte("full")
		e.full = shotImage{data: png, at: old}
		thumb := e.image(512)
		thumb.data, thumb.at = []byte("thumb"), now
		other := s.shots.entry(1)
		idle := other.image(256)
		idle.data, idle.at = []byte("idle"), old
		flight := &shotCall{}
		other.full = shotImage{data: []byte("pending"), at: old, flight: flight}

		// No event clients: the tray is still running but never lists instances.
		done := make(chan struct{})
		go func() {
			defer close(done)
			s.pollLoop()
		}()
		time.Sleep(2 * pollInterval)
		cancel()
		<-done
		if e.full.data != nil || idle.data != nil {
			t.Fatal("idle screenshot or thumbnail retained")
		}
		if string(png) != "full" || string(thumb.data) != "thumb" {
			t.Fatal("changed an outstanding response or a recent thumbnail")
		}
		if other.full.flight != flight || string(other.full.data) != "pending" {
			t.Fatal("disturbed an in-flight capture")
		}
	})
}
