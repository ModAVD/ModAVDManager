package precheck

import (
	"errors"
	"os"
	"testing"

	"modavd/internal/testutil"
)

func TestMain(m *testing.M) {
	// No test spawns the test binary as a real Vulkan probe child unless it
	// explicitly overrides vulkanProbeArgv.
	vulkanProbeArgv = func() ([]string, error) {
		return nil, errors.New("no vulkan probe child in tests")
	}
	os.Exit(testutil.RunWithTempUserDirs(m))
}
