package hostlaunch

import (
	"slices"
	"strings"
	"testing"

	"modavd/internal/emu/contract"
)

func TestNextMinitouchBootArgs(t *testing.T) {
	appendVal := func(args []string) string {
		i := slices.Index(args, "-append")
		if i < 0 || i+1 >= len(args) {
			return ""
		}
		return args[i+1]
	}

	for _, tc := range []struct {
		name string
		o    ArgsOptions
		want bool
	}{
		{"play with ramdisk and minitouch on", ArgsOptions{GPUMode: "host", NextPlay: true, NextRamdisk: "ksu.img", NextMinitouch: true}, true},
		{"play with ramdisk and minitouch off", ArgsOptions{GPUMode: "host", NextPlay: true, NextRamdisk: "ksu.img", NextMinitouch: false}, false},
		{"play without ramdisk", ArgsOptions{GPUMode: "host", NextPlay: true, NextRamdisk: "", NextMinitouch: true}, false},
		{"non-play", ArgsOptions{GPUMode: "host", NextPlay: false, NextRamdisk: "ksu.img", NextMinitouch: true}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			args, err := NextArgs("mas_7", 20070, 4096, tc.o)
			if err != nil {
				t.Fatal(err)
			}
			got := strings.Contains(" "+appendVal(args)+" ", " "+contract.NextMinitouchBootArg+" ")
			if got != tc.want {
				t.Fatalf("NextMinitouch arg present=%t, want %t (args=%q)", got, tc.want, args)
			}
		})
	}
}
