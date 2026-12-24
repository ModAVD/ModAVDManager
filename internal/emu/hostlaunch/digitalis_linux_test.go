package hostlaunch

import (
	"strings"
	"testing"

	"modavd/internal/emu/contract"
	"modavd/internal/emu/ksu"
)

func TestDigitalisBootArgument(t *testing.T) {
	for _, tc := range []struct {
		digest, ramdisk string
		play, want      bool
	}{
		{ksu.DigitalisDigest, "ksu.img", true, true},
		{ksu.DigitalisDigest, "", true, false},
		{ksu.DigitalisDigest, "ksu.img", false, false},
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
