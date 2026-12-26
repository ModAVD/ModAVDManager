package hostlaunch

import (
	"strings"
	"testing"

	"modavd/internal/emu/contract"
)

func TestDigitalisBootArgument(t *testing.T) {
	digest := strings.Repeat("a", 64)
	for _, tc := range []struct {
		digest, ramdisk string
		play, want      bool
	}{
		{digest, "ksu.img", true, true},
		{digest, "", true, false},
		{digest, "ksu.img", false, false},
		{"wrong arg", "ksu.img", true, false},
		{"", "ksu.img", true, false},
	} {
		args, err := NextArgs("mas_0", 23010, 4096, ArgsOptions{
			GPUMode: "host", NextPlay: tc.play, NextRamdisk: tc.ramdisk, NextDigitalis: tc.digest,
		})
		if err != nil || strings.Contains(strings.Join(args, " "), contract.NextDigitalisBootArg) != tc.want {
			t.Fatalf("args = %v, err = %v", args, err)
		}
	}
}
