package cli

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"modavd/internal/buildinfo"
	"modavd/internal/logx"
)

func TestVersionUIBackendABIIsOptIn(t *testing.T) {
	for _, tc := range []struct {
		args []string
		abi  int
	}{
		{[]string{"--json", "version"}, 0},
		{[]string{"--json", "version", "--ui-backend"}, buildinfo.UIBackendABI},
	} {
		var stdout, stderr bytes.Buffer
		d := defaultDeps()
		d.newManager = func(string, *logx.Logger) (manager, error) {
			t.Fatal("version unexpectedly opened a manager root")
			return nil, nil
		}
		if code := run(t.Context(), tc.args, strings.NewReader(""), &stdout, &stderr, d); code != 0 {
			t.Fatalf("%v: exit %d, stderr %s", tc.args, code, stderr.String())
		}
		var out struct {
			OK   bool          `json:"ok"`
			Data VersionResult `json:"data"`
		}
		if err := json.Unmarshal(stdout.Bytes(), &out); err != nil ||
			!out.OK || out.Data.Version != buildinfo.Version || out.Data.UIBackendABI != tc.abi {
			t.Fatalf("%v: unexpected response %s (%v)", tc.args, stdout.String(), err)
		}
		if strings.Contains(stdout.String(), `"ui_backend_abi"`) != (tc.abi != 0) {
			t.Fatalf("%v: ABI marker presence mismatch: %s", tc.args, stdout.String())
		}
	}
}
