package hostlaunch

import (
	"slices"
	"strings"
	"testing"

	"modavd/internal/emu/contract"
	"modavd/internal/engine"
)

func TestNextDeviceProfileBootArgs(t *testing.T) {
	for _, profile := range []string{"pixel-11-pro", "galaxy-a08", "default", "pixel-8 extra"} {
		for _, disk := range []string{"", "mod.img"} {
			for _, play := range []bool{true, false} {
				args, err := nextArgsFor(engine.LinuxNextProcess, "mas_1", 23010, 4096, ArgsOptions{NextPlay: play, NextRamdisk: disk, NextDeviceProfile: profile, GPUMode: "host"})
				if err != nil {
					t.Fatal(err)
				}
				want := play && disk != "" && (profile == "pixel-11-pro" || profile == "galaxy-a08")
				if strings.Contains(strings.Join(args, " "), "modavd.model=") != want {
					t.Errorf("profile %q, ramdisk %q, play %t: %v", profile, disk, play, args)
				}
			}
		}
	}
}

func TestNextLinkerBootArgs(t *testing.T) {
	digest := strings.Repeat("a", 64)
	for _, enabled := range []bool{false, true} {
		for _, disk := range []string{"", "mod.img"} {
			for _, play := range []bool{true, false} {
				args, err := nextArgsFor(engine.LinuxNextProcess, "mas_1", 23010, 4096, ArgsOptions{
					GPUMode: "host", NextPlay: play, NextRamdisk: disk,
					NextLinkerAlias: enabled, NextDeviceProfile: "xiaomi-14", NextDigitalis: digest,
				})
				if err != nil {
					t.Fatal(err)
				}
				var boot []string
				if i := slices.Index(args, "-append"); i >= 0 {
					if i+1 >= len(args) || slices.Contains(args[i+1:], "-append") {
						t.Fatalf("expected a single -append value: %q", args)
					}
					boot = strings.Fields(args[i+1])
				}
				ksu := play && disk != ""
				if !slices.Contains(args, "-grpc-use-token") ||
					slices.Contains(boot, contract.NextLinkerBootArg) != (ksu && enabled) ||
					slices.Contains(boot, "modavd.model=xiaomi-14") != ksu ||
					slices.Contains(boot, contract.NextDigitalisBootArg+digest) != ksu {
					t.Fatalf("play=%v disk=%q enabled=%v args=%q", play, disk, enabled, args)
				}
			}
		}
	}
}
