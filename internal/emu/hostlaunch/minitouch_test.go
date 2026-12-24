package hostlaunch

import (
	"slices"
	"strings"
	"testing"

	"modavd/internal/emu/contract"
	"modavd/internal/engine"
	"modavd/internal/errs"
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
			for _, p := range []engine.ProcessModel{engine.WindowsNextProcess, engine.LinuxNextProcess, engine.DarwinNextProcess} {
				args, err := nextArgsFor(p, "mas_7", 20070, 4096, tc.o)
				if p == engine.DarwinNextProcess && tc.o.NextRamdisk != "" {
					if errs.CodeOf(err) != errs.Unsupported || len(args) != 0 {
						t.Fatalf("Mac accepted a custom ramdisk: %q, %v", args, err)
					}
					continue
				}
				if err != nil {
					t.Fatalf("process %v: %v", p, err)
				}
				got := strings.Contains(" "+appendVal(args)+" ", " "+contract.NextMinitouchBootArg+" ")
				if got != tc.want {
					t.Fatalf("process %v: NextMinitouch arg present=%t, want %t (args=%q)", p, got, tc.want, args)
				}
			}
		})
	}
}
