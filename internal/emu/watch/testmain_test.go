package watch

import (
	"context"
	"errors"
	"os"
	"testing"

	"modavd/internal/host"
	"modavd/internal/testutil"
)

func TestMain(m *testing.M) {
	// No test reaches the machine's default adb server (5037) or spawns a real
	// detached boot watch process.
	ShareDefaultAdbServer = func(context.Context, int) (bool, error) { return false, nil }
	Argv = func(string, int, host.Process) ([]string, error) {
		return nil, errors.New("no boot watch process in tests")
	}
	os.Exit(testutil.RunWithTempUserDirs(m))
}
