package hostlaunch

import (
	"slices"
	"strings"
	"testing"

	"modavd/internal/avd"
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

func TestDeviceNameArgumentsRequirePlayRamdisk(t *testing.T) {
	names := avd.DeviceNamePresets()["oneplus-15"]
	for _, host := range []engine.ProcessModel{engine.LinuxNextProcess, engine.WindowsNextProcess} {
		for _, play := range []bool{false, true} {
			for _, disk := range []string{"", "test.img"} {
				args, err := nextArgsFor(host, "mas_1", 23010, 4096, ArgsOptions{NextPlay: play, NextRamdisk: disk, GPUMode: "host", NextDeviceNames: names})
				if err != nil {
					t.Fatal(err)
				}
				line := strings.Join(args, " ")
				want := play && disk != ""
				if strings.Contains(line, "modavd.gl_renderer=") != want || strings.Contains(line, "Adreno") || strings.Contains(line, "modavd.model=") {
					t.Errorf("unexpected device arguments: %s", line)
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
					NextDeviceNames: avd.DeviceNamePresets()["oneplus-15"],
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
					slices.ContainsFunc(boot, func(arg string) bool { return strings.HasPrefix(arg, "modavd.gl_renderer=") }) != ksu ||
					slices.Contains(boot, "modavd.model=xiaomi-14") != ksu ||
					slices.Contains(boot, contract.NextDigitalisBootArg+digest) != ksu {
					t.Fatalf("play=%v disk=%q enabled=%v args=%q", play, disk, enabled, args)
				}
			}
		}
	}
}

func TestNextInstallerArgs(t *testing.T) {
	a, b := strings.Repeat("a", 64), strings.Repeat("b", 64)
	for _, tc := range []struct {
		host    engine.ProcessModel
		ramdisk string
		ids     []string
		want    int
	}{
		{engine.WindowsNextProcess, "mod.img", nil, 0},
		{engine.WindowsNextProcess, "mod.img", []string{a}, 1},
		{engine.WindowsNextProcess, "mod.img", []string{a, b}, 2},
		{engine.WindowsNextProcess, "mod.img", []string{a + " x=1"}, 0},
		{engine.WindowsNextProcess, "", []string{a}, 0}, // no KernelSU on this boot
		{engine.LinuxNextProcess, "mod.img", []string{a}, 0},
	} {
		args, err := nextArgsFor(tc.host, "mas_1", 23010, 4096, ArgsOptions{
			GPUMode: "host", NextPlay: true, NextRamdisk: tc.ramdisk, NextInstaller: tc.ids,
		})
		line := strings.Join(args, " ")
		if err != nil || strings.Count(line, contract.NextInstallerBootArg) != tc.want {
			t.Fatalf("%+v: %q, %v", tc, line, err)
		}
	}
}

func TestWindowsDigitalisUpgradeArgs(t *testing.T) {
	current, previous := strings.Repeat("a", 64), strings.Repeat("b", 64)
	for _, tc := range []struct {
		host              engine.ProcessModel
		current, previous string
		count             int
	}{
		{engine.WindowsNextProcess, current, previous, 2},
		{engine.WindowsNextProcess, current, current, 1},
		{engine.WindowsNextProcess, current, previous + " x=1", 1},
		{engine.WindowsNextProcess, "", previous, 0},
		{engine.LinuxNextProcess, current, previous, 1},
	} {
		args, err := nextArgsFor(tc.host, "mas_1", 23010, 4096, ArgsOptions{
			GPUMode: "host", NextPlay: true, NextRamdisk: "mod.img",
			NextDigitalis: tc.current, PreviousDigitalis: tc.previous,
		})
		line := strings.Join(args, " ")
		if err != nil || strings.Count(line, contract.NextDigitalisBootArg) != tc.count ||
			strings.Contains(line, contract.NextDigitalisBootArg+previous) != (tc.count == 2) {
			t.Fatalf("%+v: %q, %v", tc, line, err)
		}
	}
}
