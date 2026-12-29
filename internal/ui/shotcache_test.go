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
		e := s.shots.entry(0)
		png := []byte("full")
		e.full = shotImage{data: png, at: time.Now()}
		thumb := e.image(512)
		thumb.data, thumb.at = []byte("thumb"), time.Now()
		other := s.shots.entry(1)
		pending := other.image(256)
		pending.data, pending.at, pending.flight = []byte("pending"), time.Now(), &shotCall{}
		// No event clients: the tray is still running but never lists instances.
		go s.pollLoop()
		synctest.Wait()
		time.Sleep(pollInterval)
		synctest.Wait()
		if e.full.data == nil || thumb.data == nil {
			t.Fatal("recent captures discarded")
		}
		// Refresh only the thumbnail, as when returning to the grid after saving a screenshot.
		time.Sleep(shotRotationIdle - 2*pollInterval)
		synctest.Wait()
		thumb.at = time.Now()
		time.Sleep(2 * pollInterval)
		synctest.Wait()
		if e.full.data != nil || thumb.data == nil || pending.data == nil || pending.flight == nil || string(png) != "full" {
			t.Fatal("expected only the idle full-size PNG to be released")
		}
		pending.flight = nil
		time.Sleep(shotRotationIdle + pollInterval)
		synctest.Wait()
		if thumb.data != nil || pending.data != nil {
			t.Fatal("idle thumbnails retained")
		}
	})
}
