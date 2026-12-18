//go:build !windows

package emu

import (
	"context"
	"errors"
	"os"
	"testing"

	"modavd/internal/emu/precheck"
	"modavd/internal/host"
	"modavd/internal/testutil"
)

func TestMain(m *testing.M) {
	// No test starts a real boot screen process, reaches the machine's default
	// adb server (5037), or spawns a real Vulkan probe child.
	spawnBootOverlay = func(*Manager, int, string) (host.Process, error) {
		return host.Process{}, errors.New("no boot overlay in tests")
	}
	shareDefaultAdbServer = func(context.Context, int) (bool, error) { return false, nil }
	precheck.SetVulkanProbeArgvForTest(func() ([]string, error) {
		return nil, errors.New("no vulkan probe child in tests")
	})
	os.Exit(testutil.RunWithTempUserDirs(m))
}
