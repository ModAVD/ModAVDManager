package cli

import (
	"strings"
	"testing"
)

func TestMacHeadlessHelp(t *testing.T) {
	for _, tc := range []struct {
		cmd, must string
		hidden    []string
	}{
		{"start", "--headless", []string{"--window", "--no-bridge"}},
		{"stop", "--all", []string{"--force"}},
		{"create", "--engine next", []string{"--data-encryption", "--no-bridge"}},
	} {
		e := entryOf(findCommand(tc.cmd))
		if !strings.Contains(e.Usage, tc.must) {
			t.Errorf("missing %s in %q", tc.must, e.Usage)
		}
		for _, bad := range tc.hidden {
			if strings.Contains(e.Usage+e.Details, bad) {
				t.Errorf("%s advertises %s", tc.cmd, bad)
			}
			for _, o := range e.Options {
				if strings.HasPrefix(o.Flag, bad) {
					t.Errorf("%s advertises %s", tc.cmd, o.Flag)
				}
			}
		}
	}
}
