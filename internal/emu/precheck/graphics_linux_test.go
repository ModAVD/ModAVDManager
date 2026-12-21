// Copyright 2026 3265204

//go:build linux && amd64

package precheck

import "testing"

func TestLinuxGraphicsCheckDoesNotLaunchWindowsProbe(t *testing.T) {
	original := vulkanProbeArgv
	t.Cleanup(func() { vulkanProbeArgv = original })
	vulkanProbeArgv = func() ([]string, error) {
		t.Fatal("Linux attempted the Windows Vulkan probe")
		return nil, nil
	}
	item := (&Checker{}).graphicsItem(t.Context(), false)
	if item.ID != "vulkan" || item.Blocking || item.OK != nil || item.Reason == "" || item.Advice != "" {
		t.Fatalf("expected a non-blocking unknown result: %+v", item)
	}
}
