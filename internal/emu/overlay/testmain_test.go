package overlay

import (
	"errors"
	"os"
	"testing"

	"modavd/internal/host"
	"modavd/internal/testutil"
)

func TestMain(m *testing.M) {
	// No test starts a real boot screen process.
	spawnOverlayOrphan = func(string, []string, host.StartOptions) (host.Process, error) {
		return host.Process{}, errors.New("no boot overlay in tests")
	}
	os.Exit(testutil.RunWithTempUserDirs(m))
}
