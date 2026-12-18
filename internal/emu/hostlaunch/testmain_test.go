package hostlaunch

import (
	"os"
	"testing"

	"modavd/internal/testutil"
)

func TestMain(m *testing.M) {
	os.Exit(testutil.RunWithTempUserDirs(m))
}
