package guest

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"modavd/internal/testutil"
)

func TestNetProbeDaemonFastExit(t *testing.T) {
	testutil.SkipGuestShellOnWindows(t)
	for _, tool := range []string{"sh", "flock", "nohup", "setsid"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip("no " + tool)
		}
	}
	b, err := Script(NetProbe)
	if err != nil {
		t.Fatal(err)
	}
	// Run the real daemon block with a temporary lock and a child script ($0)
	// that exits before the handshake, independently of machine load.
	body := strings.Replace(string(b), "lock=/data/local/tmp/modavd-netprobe.lock", `lock="$0.lock"`, 1)
	body = `sleep() { while kill -0 "$worker" 2>/dev/null; do command sleep 0.01; done; }
` + body
	for _, want := range []int{0, 23} {
		t.Run(fmt.Sprint(want), func(t *testing.T) {
			child := filepath.Join(t.TempDir(), "check")
			if err := os.WriteFile(child, []byte(fmt.Sprintf("exit %d\n", want)), 0600); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			err := exec.CommandContext(ctx, "sh", "-c", body, child, "daemon", "https://test.invalid").Run()
			got := 0
			var e *exec.ExitError
			if errors.As(err, &e) {
				got = e.ExitCode()
			} else if err != nil {
				t.Fatal(err)
			}
			if got != want {
				t.Fatalf("daemon exit = %d, want child exit %d", got, want)
			}
		})
	}
}
