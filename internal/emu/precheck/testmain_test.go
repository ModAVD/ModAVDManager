package precheck

import (
	"errors"
	"os"
	"testing"

	"modavd/internal/host"
	"modavd/internal/testutil"
)

func TestMain(m *testing.M) {
	// No test spawns the test binary as a real Vulkan probe child unless it
	// explicitly overrides vulkanProbeArgv.
	vulkanProbeArgv = func() ([]string, error) {
		return nil, errors.New("no vulkan probe child in tests")
	}
	// Nor does the computer the tests run on add a check item.
	hostBootOptions = func() (host.BootOptions, error) { return nil, nil }
	os.Exit(testutil.RunWithTempUserDirs(m))
}
