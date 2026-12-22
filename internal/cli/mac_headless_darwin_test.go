//go:build darwin && arm64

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
		{"components", "--engine next", []string{"classic|next", "只支持 Windows", "1.5 GB"}},
		{"create", "--engine next", []string{"宿主输入法", "--data-encryption", "--no-bridge"}},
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
				if strings.Contains(o.Flag+o.Help, bad) {
					t.Errorf("%s advertises %s", tc.cmd, o.Flag)
				}
			}
		}
	}
}
